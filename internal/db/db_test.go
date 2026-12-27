package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"
)

func open(t *testing.T) *DB {
	t.Helper()
	d, err := Open(context.Background(), filepath.Join(t.TempDir(), "a b?.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func exec(t *testing.T, d *DB, q string, args ...any) {
	t.Helper()
	if _, err := d.W.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// seedDoc inserts a user, a collection and a document, returning the document id.
func seedDoc(t *testing.T, d *DB) int64 {
	t.Helper()
	exec(t, d, `INSERT INTO users (id, email, created_at) VALUES (1, 'a@example.com', 1)`)
	exec(t, d, `INSERT INTO collections (id, name) VALUES (1, 'Home')`)
	exec(t, d, `INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at)
		VALUES (1, 1, 1, ?, 'upload', 1, 1)`, strings.Repeat("a", 64))
	return 1
}

func TestOpenTwiceKeepsMigrationsApplied(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	want := len(entries)
	for range 2 {
		d, err := Open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := d.R.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n != want {
			t.Fatalf("migrations = %d, want %d, %v", n, want, err)
		}
		_ = d.Close()
	}
}

func TestPragmasAndReaderIsReadOnly(t *testing.T) {
	d := open(t)
	var fk, bt, synced int
	var jm string
	_ = d.W.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	_ = d.W.QueryRow(`PRAGMA busy_timeout`).Scan(&bt)
	_ = d.W.QueryRow(`PRAGMA journal_mode`).Scan(&jm)
	if fk != 1 || bt != 5000 || jm != "wal" {
		t.Fatalf("fk=%d busy=%d journal=%s", fk, bt, jm)
	}
	// 2 is FULL: a commit is on disk when it returns.
	if err := d.W.QueryRow(`PRAGMA synchronous`).Scan(&synced); err != nil || synced != 2 {
		t.Fatalf("writer synchronous=%d, %v", synced, err)
	}
	for name, pool := range map[string]*sql.DB{"writer": d.W, "reader": d.R} {
		var cache, walLimit int
		_ = pool.QueryRow(`PRAGMA cache_size`).Scan(&cache)
		_ = pool.QueryRow(`PRAGMA journal_size_limit`).Scan(&walLimit)
		if cache != -pageCacheKiB || walLimit != walKeepBytes {
			t.Fatalf("%s: cache_size=%d journal_size_limit=%d", name, cache, walLimit)
		}
	}
	if _, err := d.R.Exec(`INSERT INTO collections (name) VALUES ('x')`); err == nil {
		t.Fatal("reader accepted a write")
	}
}

func TestFTSHighlightAndSnippet(t *testing.T) {
	d := open(t)
	exec(t, d, `INSERT INTO fts (rowid, title, text) VALUES (100001, 'Gas bill', 'Your gas statement for the café is due')`)
	var hl, sn string
	err := d.R.QueryRow(`SELECT highlight(fts, 4, '[', ']'), snippet(fts, 4, '[', ']', '…', 5)
		FROM fts WHERE fts MATCH 'cafe stat*'`).Scan(&hl, &sn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hl, "[café]") || !strings.Contains(hl, "[statement]") || !strings.Contains(sn, "[") {
		t.Fatalf("highlight=%q snippet=%q", hl, sn)
	}
}

func TestDeletingDocumentCascades(t *testing.T) {
	d := open(t)
	id := seedDoc(t, d)
	exec(t, d, `INSERT INTO tags (id, name) VALUES (1, 'tax')`)
	exec(t, d, `INSERT INTO document_tags VALUES (?, 1)`, id)
	exec(t, d, `INSERT INTO pages VALUES (?, 1, 't', 'layer')`, id)
	exec(t, d, `INSERT INTO embeddings (document_id, chunk, page, model, scale, vec) VALUES (?, 0, 1, 'm', 1.0, x'00')`, id)
	exec(t, d, `INSERT INTO history (document_id, at, field) VALUES (?, 1, 'title')`, id)
	exec(t, d, `INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (?, 'extract', 1, 1)`, id)
	exec(t, d, `INSERT INTO fts (rowid, title) VALUES (?, 'a'), (?, 'b'), (?, 'other doc')`, id*100000, id*100000+99999, 2*100000)
	exec(t, d, `DELETE FROM documents WHERE id = ?`, id)
	var left int
	_ = d.W.QueryRow(`SELECT COUNT(*) FROM fts`).Scan(&left)
	if left != 1 {
		t.Errorf("fts kept %d rows, want only the other document's", left)
	}
	for _, tbl := range []string{"document_tags", "pages", "embeddings", "history", "jobs"} {
		var n int
		_ = d.W.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&n)
		if n != 0 {
			t.Errorf("%s kept %d rows", tbl, n)
		}
	}
	var n int
	_ = d.W.QueryRow(`SELECT COUNT(*) FROM tags`).Scan(&n)
	if n != 1 {
		t.Error("deleting a document removed a tag")
	}
}

func TestForeignKeyRejectsUnknownCollection(t *testing.T) {
	d := open(t)
	exec(t, d, `INSERT INTO users (id, email, created_at) VALUES (1, 'a@example.com', 1)`)
	_, err := d.W.Exec(`INSERT INTO documents (collection_id, owner_id, sha256, source, created_at, updated_at)
		VALUES (99, 1, ?, 'upload', 1, 1)`, strings.Repeat("a", 64))
	if err == nil {
		t.Fatal("document with unknown collection accepted")
	}
}

func TestJobsPartialUniqueIndex(t *testing.T) {
	d := open(t)
	id := seedDoc(t, d)
	ins := `INSERT INTO jobs (document_id, kind, state, created_at, updated_at) VALUES (?, 'ocr', ?, 1, 1)`
	exec(t, d, ins, id, "queued")
	if _, err := d.W.Exec(ins, id, "queued"); err == nil {
		t.Fatal("second queued job accepted")
	}
	if _, err := d.W.Exec(ins, id, "running"); err == nil {
		t.Fatal("running job next to a queued one accepted")
	}
	exec(t, d, `UPDATE jobs SET state = 'done'`)
	exec(t, d, ins, id, "queued")
	exec(t, d, `INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (?, 'classify', 1, 1)`, id)
}

func TestChecksRejectBadValues(t *testing.T) {
	d := open(t)
	seedDoc(t, d)
	if _, err := d.W.Exec(`UPDATE documents SET status = 'weird'`); err == nil {
		t.Error("bad status accepted")
	}
	if _, err := d.W.Exec(`UPDATE documents SET doc_date = '12/01/2020'`); err == nil {
		t.Error("bad date accepted")
	}
}

func TestConcurrentWritersAllCommit(t *testing.T) {
	d := open(t)
	exec(t, d, `CREATE TABLE counter (n INTEGER)`)
	exec(t, d, `INSERT INTO counter VALUES (0)`)
	const writers = 20
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- d.Write(context.Background(), func(tx *sql.Tx) error {
				var n int
				if err := tx.QueryRow(`SELECT n FROM counter`).Scan(&n); err != nil {
					return err
				}
				_, err := tx.Exec(`UPDATE counter SET n = ?`, n+1)
				return err
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var n int
	_ = d.R.QueryRow(`SELECT n FROM counter`).Scan(&n)
	if n != writers {
		t.Fatalf("counter = %d, want %d (lost updates)", n, writers)
	}
}

func TestWriteRollsBackOnError(t *testing.T) {
	d := open(t)
	err := d.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO collections (name) VALUES ('x')`); err != nil {
			return err
		}
		return sql.ErrNoRows
	})
	if err != sql.ErrNoRows {
		t.Fatal(err)
	}
	var n int
	_ = d.R.QueryRow(`SELECT COUNT(*) FROM collections`).Scan(&n)
	if n != 0 {
		t.Fatal("rolled-back write is visible")
	}
}

func TestWriteIsImmediate(t *testing.T) {
	d := open(t)
	// A second connection that tries to write while Write holds its
	// transaction must wait, which proves the lock was taken at BEGIN.
	var file string
	_ = d.W.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file)
	other, err := sql.Open("sqlite", dsn(file, false))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_ = d.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := other.Exec(`PRAGMA busy_timeout(50)`); err != nil {
			return err
		}
		_, err := other.Exec(`INSERT INTO collections (name) VALUES ('z')`)
		if err == nil {
			t.Error("concurrent writer was not blocked by BEGIN IMMEDIATE")
		}
		return nil
	})
}

func TestSnapshotIsConsistentCopy(t *testing.T) {
	d := open(t)
	seedDoc(t, d)
	dest := filepath.Join(t.TempDir(), "backup", "snap.db")
	if err := d.Snapshot(context.Background(), dest); err != nil {
		t.Fatal(err)
	}
	c, err := Open(context.Background(), dest)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var n int
	if err := c.R.QueryRow(`SELECT COUNT(*) FROM documents`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("snapshot documents = %d, %v", n, err)
	}
	if err := d.Snapshot(context.Background(), dest); err != nil {
		t.Fatalf("overwriting a snapshot: %v", err)
	}
}

func TestMigrationMayRebuildReferencedTableWithoutCascading(t *testing.T) {
	d := open(t)
	seedDoc(t, d)
	exec(t, d, `INSERT INTO pages VALUES (1, 1, 't', 'layer')`)
	files := fstest.MapFS{"m/900_rebuild.sql": {Data: []byte(`
		CREATE TABLE documents_new (id INTEGER PRIMARY KEY, collection_id INTEGER, owner_id INTEGER, sha256 TEXT);
		INSERT INTO documents_new SELECT id, collection_id, owner_id, sha256 FROM documents;
		DROP TABLE documents;
		ALTER TABLE documents_new RENAME TO documents;`)}}
	if err := migrate(context.Background(), d.W, files, "m"); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = d.W.QueryRow(`SELECT COUNT(*) FROM pages`).Scan(&n)
	if n != 1 {
		t.Fatalf("rebuilding documents cascaded: %d pages left", n)
	}
	var fk int
	_ = d.W.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	if fk != 1 {
		t.Fatal("foreign keys not restored")
	}
}

func TestMigrationLeavingOrphansFails(t *testing.T) {
	d := open(t)
	files := fstest.MapFS{"m/900_orphan.sql": {Data: []byte(`INSERT INTO pages VALUES (42, 1, 't', 'layer');`)}}
	if err := migrate(context.Background(), d.W, files, "m"); err == nil {
		t.Fatal("migration leaving a dangling reference was accepted")
	}
	var n int
	_ = d.W.QueryRow(`SELECT COUNT(*) FROM pages`).Scan(&n)
	if n != 0 {
		t.Fatal("failed migration was committed")
	}
}

func TestWriteReleasesWriterAfterPanic(t *testing.T) {
	d := open(t)
	func() {
		defer func() { _ = recover() }()
		_ = d.Write(context.Background(), func(*sql.Tx) error { panic("boom") })
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := d.Write(ctx, func(tx *sql.Tx) error { return nil }); err != nil {
		t.Fatalf("writer still held: %v", err)
	}
}

func TestFilesAreOwnerOnly(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	path := filepath.Join(t.TempDir(), "p.db")
	d, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	exec(t, d, `INSERT INTO collections (name) VALUES ('x')`)
	snap := filepath.Join(t.TempDir(), "s.db")
	if err := d.Snapshot(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{path, path + "-wal", path + "-shm", snap} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", filepath.Base(f), st.Mode().Perm())
		}
	}
}

func TestFoldReadsStrokedAndJoinedLettersAsPlainOnes(t *testing.T) {
	if got, want := Fold("Øæ Łódź Straße Đð Œþ Ħı İ ẞ"), "oae lodz strasse dd oeth hi i ss"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
