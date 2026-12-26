// Package db owns the SQLite database: one writer connection, a pool of
// read-only connections, embedded migrations and atomic snapshots.
//
// Rule: never hold a transaction across a network call. Write holds the only
// writer connection, so a slow call inside it stalls every other write.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

const (
	readerConns = 4
	// connIdle closes a connection unused this long, with its page cache; the
	// last one to close also checkpoints the WAL away.
	connIdle = 5 * time.Minute
	// pageCacheKiB is each connection's page cache: enough for the hot index
	// pages of a household archive, and at most a few MB across the pools.
	pageCacheKiB = 2048
	// walKeepBytes is what is left of the WAL file after a checkpoint.
	walKeepBytes = 4 << 20
	// attributesVersion is the migration that rebuilds the lists of documents' values,
	// before which an archive with documents is copied.
	attributesVersion = 70
)

// DB is the pair of pools over one database file.
type DB struct {
	// W is the single writer connection. Its transactions start with
	// BEGIN IMMEDIATE; use Write rather than W.Begin.
	W *sql.DB
	// R serves reads and cannot write.
	R *sql.DB
}

// dsn builds a modernc DSN. Pragmas run on every new connection.
func dsn(path string, readOnly bool) string {
	esc := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "cache_size("+strconv.Itoa(-pageCacheKiB)+")")
	q.Add("_pragma", "journal_size_limit("+strconv.Itoa(walKeepBytes)+")")
	if readOnly {
		q.Add("_pragma", "synchronous(NORMAL)")
		q.Add("_pragma", "query_only(1)")
	} else {
		// Mail is deleted from where it came on the strength of a commit, so a
		// power cut must not undo one.
		q.Add("_pragma", "synchronous(FULL)")
		q.Set("_txlock", "immediate")
	}
	return "file:" + esc + "?" + q.Encode()
}

// Open opens (creating if needed) the database at path and applies pending
// migrations.
func Open(ctx context.Context, path string) (*DB, error) {
	// Create the file 0600 first so it, and the -wal/-shm files SQLite copies
	// its mode to, never depend on the umask.
	_, statErr := os.Stat(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	_ = f.Close()
	// A file that already existed may belong to another user (a mounted volume);
	// only EPERM on such a file is tolerated.
	if err := os.Chmod(path, 0o600); err != nil && (statErr != nil || !errors.Is(err, syscall.EPERM)) {
		return nil, fmt.Errorf("open database: %w", err)
	}
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetConnMaxIdleTime(connIdle)
	if err := w.PingContext(ctx); err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := migrate(ctx, w, migrationFiles, "migrations"); err != nil {
		_ = w.Close()
		return nil, err
	}
	r, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(readerConns)
	r.SetMaxIdleConns(readerConns)
	r.SetConnMaxIdleTime(connIdle)
	if err := r.PingContext(ctx); err != nil {
		_ = w.Close()
		_ = r.Close()
		return nil, fmt.Errorf("open read pool: %w", err)
	}
	return &DB{W: w, R: r}, nil
}

// Close closes both pools.
func (d *DB) Close() error {
	return errors.Join(d.R.Close(), d.W.Close())
}

// Write runs fn in a BEGIN IMMEDIATE transaction on the writer connection and
// commits if fn returns nil. Writers queue on the single connection.
func (d *DB) Write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			// fn panicked: release the writer, then let the panic go on.
			_ = tx.Rollback()
		}
	}()
	err = fn(tx)
	done = true
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// migrate applies the migrations in dir of files that are not yet recorded. It
// runs on one dedicated connection with foreign keys off, so a migration may
// rebuild a referenced table without cascading, and checks them before commit.
func migrate(ctx context.Context, w *sql.DB, files fs.FS, dir string) (err error) {
	conn, err := w.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	versions := make([]int, len(names))
	for i, name := range names {
		if versions[i], err = strconv.Atoi(strings.SplitN(name, "_", 2)[0]); err != nil {
			return fmt.Errorf("migration %s: name must start with a number", name)
		}
	}
	var applied int
	if err := conn.QueryRowContext(ctx, `SELECT COALESCE(max(version), 0) FROM schema_migrations`).Scan(&applied); err != nil {
		return err
	}
	if len(versions) == 0 || applied > slices.Max(versions) {
		return errors.New("This database was written by a newer Archive. Start that version, or restore an older copy.") //nolint:staticcheck,revive // shown to a person as it stands
	}
	// Before anything is changed, so that the copy is the archive as it was.
	if slices.Contains(versions, attributesVersion) {
		if err := copyBeforeAttributes(ctx, conn); err != nil {
			return fmt.Errorf("copy the database before upgrading it: %w", err)
		}
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() {
		_, e := conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA foreign_keys = ON`)
		err = errors.Join(err, e)
	}()
	for i, name := range names {
		version := versions[i]
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		body, err := fs.ReadFile(files, dir+"/"+name)
		if err != nil {
			return err
		}
		if err := applyMigration(ctx, conn, name, version, string(body)); err != nil {
			return err
		}
	}
	return nil
}

// copyBeforeAttributes writes a whole copy of a database that has documents and
// still lacks the attributes, beside the nightly copies but under a name of its
// own: the nightly run removes it once it is limits.UpgradeCopyRetention old.
func copyBeforeAttributes(ctx context.Context, conn *sql.Conn) error {
	var due bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE name = 'documents')
		AND NOT EXISTS (SELECT 1 FROM schema_migrations WHERE version = ?)`, attributesVersion).Scan(&due); err != nil || !due {
		return err
	}
	var file string
	if err := conn.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'
		AND EXISTS (SELECT 1 FROM documents)`).Scan(&file); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	name := "archive-before-attributes-" + time.Now().Format("20060102") + ".db"
	return snapshot(ctx, conn, filepath.Join(filepath.Dir(file), "backup", name))
}

func applyMigration(ctx context.Context, conn *sql.Conn, name string, version int, body string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, body)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			version, name, time.Now().Unix())
	}
	if err == nil {
		err = foreignKeyCheck(ctx, tx)
	}
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migration %s: %w", name, err)
	}
	return tx.Commit()
}

func foreignKeyCheck(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("foreign key violations after migration")
	}
	return rows.Err()
}

// Snapshot writes a consistent copy of the database to dest. It writes a
// temporary file beside dest and renames it, so dest is never half-written.
func (d *DB) Snapshot(ctx context.Context, dest string) error {
	return snapshot(ctx, d.W, dest)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func snapshot(ctx context.Context, w execer, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// VACUUM cannot run inside a transaction and query_only refuses it, so it
	// runs on the writer connection, which also keeps writers out meanwhile.
	if _, err := w.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("snapshot: %w", err)
	}
	if err := syncFile(tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// syncFile restricts the file to its owner and flushes it to disk.
func syncFile(path string) error {
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	return errors.Join(err, f.Close())
}
