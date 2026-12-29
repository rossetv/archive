package maintenance

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/settings"
)

var noon = time.Date(2026, 6, 15, 12, 0, 0, 0, time.Local)

type env struct {
	*Service
	dir string
}

func newEnv(t *testing.T) env {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(context.Background(), filepath.Join(dir, "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	now := func() time.Time { return noon }
	st := settings.New(d)
	s := &Service{
		DB: d, Files: files.New(filepath.Join(dir, "files")), Settings: st, DataDir: dir, Now: now,
		Auth: &auth.Service{DB: d, Now: now},
		Mail: &mail.Service{DB: d, Now: now},
	}
	s.Files.InUse = s.KeepsPictures
	exec(t, d, `INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 0)`)
	exec(t, d, `INSERT INTO collections (id, name) VALUES (1, 'Household')`)
	return env{s, dir}
}

func exec(t *testing.T, d *db.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.W.ExecContext(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, d *db.DB, q string) int {
	t.Helper()
	var n int
	if err := d.R.QueryRowContext(context.Background(), q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func sha(c byte) string { return strings.Repeat(string(c), 64) }

func addDoc(t *testing.T, e env, id int64, blob string, trashedAt any, viaClaude int) {
	t.Helper()
	exec(t, e.DB, `INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at, trashed_via_claude)
		VALUES (?, 1, 1, ?, 'upload', 0, 0, ?, ?)`, id, blob, trashedAt, viaClaude)
}

// deleted makes sha the file of a document that was since deleted for good.
func deleted(t *testing.T, e env, sha string) {
	t.Helper()
	addDoc(t, e, 999, sha, nil, 0)
	exec(t, e.DB, `DELETE FROM documents WHERE id = 999`)
}

func stepErr(r Result, name string) string {
	for _, s := range r.Steps {
		if s.Name == name {
			return s.Error
		}
	}
	return "missing"
}

func TestSnapshotKeepsNewestThreeAndOpensWithData(t *testing.T) {
	e := newEnv(t)
	addDoc(t, e, 1, sha('a'), nil, 0)
	backup := filepath.Join(e.dir, "backup")
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"archive-20260610.db", "archive-20260611.db", "archive-20260612.db", "archive-20260613.db", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(backup, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got []string
	ents, _ := os.ReadDir(backup)
	for _, en := range ents {
		got = append(got, en.Name())
	}
	want := "archive-20260612.db archive-20260613.db archive-20260615.db notes.txt"
	if strings.Join(got, " ") != want {
		t.Fatalf("backup dir = %v, want %s", got, want)
	}
	snap, err := db.Open(context.Background(), filepath.Join(backup, "archive-20260615.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snap.Close() }()
	if n := count(t, snap, `SELECT count(*) FROM documents`); n != 1 {
		t.Fatalf("snapshot holds %d documents, want 1", n)
	}
}

func TestTrashPurgeOnlyPastRetentionAndNotClaudes(t *testing.T) {
	e := newEnv(t)
	old := noon.Add(-31 * 24 * time.Hour).Unix()
	recent := noon.Add(-29 * 24 * time.Hour).Unix()
	addDoc(t, e, 1, sha('a'), old, 0)    // purged
	addDoc(t, e, 2, sha('b'), recent, 0) // too recent
	addDoc(t, e, 3, sha('c'), old, 1)    // Claude's: waits for a person
	addDoc(t, e, 4, sha('d'), nil, 0)    // live
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	var ids []int
	rows, _ := e.DB.R.Query(`SELECT id FROM documents ORDER BY id`)
	for rows.Next() {
		var id int
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	_ = rows.Close()
	if len(ids) != 3 || ids[0] != 2 || ids[1] != 3 || ids[2] != 4 {
		t.Fatalf("documents left = %v, want [2 3 4]", ids)
	}
}

func TestTrashPurgeRunsInSeveralBatches(t *testing.T) {
	e := newEnv(t)
	old := noon.Add(-40 * 24 * time.Hour).Unix()
	for i := int64(1); i <= purgeBatch+5; i++ {
		addDoc(t, e, i, sha('a'), old, 0)
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM documents`); n != 0 {
		t.Fatalf("%d documents left, want 0", n)
	}
}

// putOld stores a blob and ages it to the given time.
func putOld(t *testing.T, e env, content string, mtime time.Time) (path, sha string) {
	t.Helper()
	h, _, err := e.Files.Put(context.Background(), bytes.NewReader([]byte(content)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := e.Files.Path(h)
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return p, h
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestOrphanSweepMovesOrphansAndKeepsReferencedBlobs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	old := noon.Add(-48 * time.Hour)
	inDoc, docSHA := putOld(t, e, "document", old)
	inHeld, heldSHA := putOld(t, e, "held message", old)
	orphan, orphanSHA := putOld(t, e, "nobody", old)
	young, _ := putOld(t, e, "just arrived", time.Now())
	if err := e.Files.PutDerived(orphanSHA, "ai", []byte("d")); err != nil {
		t.Fatal(err)
	}
	derived := filepath.Join(e.dir, "files", "derived", orphanSHA+".ai.jpg")
	if err := os.Chtimes(derived, old, old); err != nil {
		t.Fatal(err)
	}
	deleted(t, e, orphanSHA)
	addDoc(t, e, 1, docSHA, nil, 0)
	exec(t, e.DB, `INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at) VALUES ('a@example.com', 0, ?, 1, ?)`,
		heldSHA, noon.Add(time.Hour).Unix())
	if _, err := e.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{inDoc: true, inHeld: true, young: true, orphan: false} {
		if exists(p) != want {
			t.Errorf("%s exists=%v, want %v", filepath.Base(p), exists(p), want)
		}
	}
	if !strings.HasSuffix(orphan, filepath.Join("files", "files", orphanSHA[:2], orphanSHA)) {
		t.Fatalf("blob is not where the app keeps it: %s", orphan)
	}
	if exists(derived) {
		t.Error("derived file of an orphan must be deleted by the sweep")
	}
	if len(orphansOf(t, e.dir)) != 1 {
		t.Errorf("orphans holds %v, want only the blob", orphansOf(t, e.dir))
	}
	moved := filepath.Join(e.dir, "orphans", orphanSHA[:2], orphanSHA)
	b, err := os.ReadFile(moved)
	if err != nil || string(b) != "nobody" {
		t.Fatalf("orphan not moved to %s: %v", moved, err)
	}
}

func TestQuarantinedFilesAreDeletedOnlyAfterThirtyDays(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dir := filepath.Join(e.dir, "orphans", "ab")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	stale, recent := filepath.Join(dir, sha('a')), filepath.Join(dir, sha('b'))
	deleted(t, e, sha('a'))
	deleted(t, e, sha('b'))
	for p, age := range map[string]time.Duration{stale: OrphanRetention + time.Hour, recent: OrphanRetention - time.Hour} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := noon.Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(stale) || !exists(recent) {
		t.Errorf("stale exists=%v (want false), recent exists=%v (want true)", exists(stale), exists(recent))
	}
}

func TestNightlyRunDropsPicturesLeftByDeletedDocuments(t *testing.T) {
	e := newEnv(t)
	addDoc(t, e, 1, sha('a'), nil, 0)
	for _, s := range []string{sha('a'), sha('b')} {
		// Written without the check a running server makes, as an earlier version left them.
		old := files.New(filepath.Join(e.dir, "files"))
		if err := old.CachePage(s, 1, "view", []byte("page")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(e.dir, "files", "cache", sha('b'))) {
		t.Error("pictures of a document long gone remain")
	}
	if !exists(filepath.Join(e.dir, "files", "cache", sha('a'), "1-view.jpg")) {
		t.Error("a document's own picture went")
	}
}

func TestMovedOrphanStartsItsThirtyDaysWhenMoved(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// Older than the retention on disk, yet it must survive the run that moves it.
	p, h := putOld(t, e, "old orphan", noon.Add(-OrphanRetention-24*time.Hour))
	deleted(t, e, h)
	if _, err := e.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(p) || !exists(filepath.Join(e.dir, "orphans", h[:2], h)) {
		t.Fatal("old orphan must be moved and kept, not deleted")
	}
}

func TestFailingStepDoesNotStopTheOthers(t *testing.T) {
	e := newEnv(t)
	addDoc(t, e, 1, sha('a'), noon.Add(-40*24*time.Hour).Unix(), 0)
	exec(t, e.DB, `INSERT INTO sessions (token_hash, user_id, created_at, last_seen, expires_at) VALUES (x'01', 1, 0, 0, ?)`, noon.Add(-time.Hour).Unix())
	exec(t, e.DB, `DROP TABLE held_mail`) // the orphan sweep and the held-mail prune now fail
	res, err := e.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || stepErr(res, "prune") == "" {
		t.Fatalf("prune should have failed: %+v", res)
	}
	if stepErr(res, "snapshot") != "" || stepErr(res, "trash") != "" {
		t.Fatalf("earlier steps should be fine: %+v", res)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM documents`); n != 0 {
		t.Fatalf("trash purge did not run: %d documents", n)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM sessions`); n != 0 {
		t.Fatalf("prune steps after the failing one did not run: %d sessions", n)
	}
	last, ok, err := e.Last(context.Background())
	if err != nil || !ok || last.OK || len(last.Steps) != 4 {
		t.Fatalf("last run not recorded: %+v %v %v", last, ok, err)
	}
}

type fakeOAuth struct{ n int }

func (f *fakeOAuth) Prune(context.Context) error { f.n++; return nil }

func TestPruneKeepsUsedAndRecentlyExpiredUploadLinks(t *testing.T) {
	e := newEnv(t)
	link := func(b byte, used any, exp time.Time) {
		exec(t, e.DB, `INSERT INTO upload_links (token_hash, user_id, expires_at, used_at, created_at) VALUES (?, 1, ?, ?, 0)`, []byte{b}, exp.Unix(), used)
	}
	link(1, nil, noon.Add(-48*time.Hour)) // long expired: removed
	link(2, 5, noon.Add(time.Hour))       // used, mid-upload: kept
	link(3, nil, noon.Add(-time.Minute))  // just expired: kept
	link(4, nil, noon.Add(time.Minute))   // live: kept
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM upload_links`); n != 3 {
		t.Fatalf("%d upload links left, want 3", n)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM upload_links WHERE token_hash = x'01'`); n != 0 {
		t.Fatal("long-expired link kept")
	}
}

func TestMaintenanceLeavesHandledMailRecordsAlone(t *testing.T) {
	e := newEnv(t)
	// Only a poll can see whether the message is still in the folder and would be read again.
	exec(t, e.DB, `INSERT INTO mail_seen (uidvalidity, uid, state, outcome, at) VALUES (1, 1, 'done', 'imported 1', ?)`, noon.Add(-limits.MailSeenRetention-time.Hour).Unix())
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM mail_seen`); n != 1 {
		t.Fatal("the record of a handled message was removed")
	}
}

func TestPruneCallsOAuthPrune(t *testing.T) {
	e := newEnv(t)
	o := &fakeOAuth{}
	e.OAuth = o
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if o.n != 1 {
		t.Fatalf("oauth pruned %d times, want 1", o.n)
	}
}

func TestTheNightlyRunClearsAttributesPastTheirUndo(t *testing.T) {
	e := newEnv(t)
	e.Attributes = &attrchange.Service{DB: e.DB, Now: e.Now}
	exec(t, e.DB, `UPDATE attributes SET deleted_at = ? WHERE key = 'due'`, noon.Add(-limits.AttributeUndo-time.Hour).Unix())
	exec(t, e.DB, `UPDATE attributes SET deleted_at = ? WHERE key = 'about'`, noon.Add(-limits.AttributeUndo+time.Hour).Unix())
	r, err := e.RunOnce(context.Background())
	if err != nil || !r.OK {
		t.Fatalf("run: %+v %v", r, err)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM attributes WHERE cleared_at IS NOT NULL AND key = 'due'`); n != 1 {
		t.Error("the attribute deleted over 30 days ago was not cleared")
	}
	if n := count(t, e.DB, `SELECT count(*) FROM attributes WHERE cleared_at IS NOT NULL`); n != 1 {
		t.Errorf("%d attributes cleared, want 1", n)
	}
}

func TestRunOnceDoesNotOverlap(t *testing.T) {
	e := newEnv(t)
	e.mu.Lock()
	_, err := e.RunOnce(context.Background())
	e.mu.Unlock()
	if err != ErrBusy {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
}

func TestNextRun(t *testing.T) {
	before := time.Date(2026, 6, 15, 2, 0, 0, 0, time.Local)
	after := time.Date(2026, 6, 15, 4, 0, 0, 0, time.Local)
	if got := nextRun(before, "03:30"); !got.Equal(time.Date(2026, 6, 15, 3, 30, 0, 0, time.Local)) {
		t.Errorf("before: %v", got)
	}
	if got := nextRun(after, "03:30"); !got.Equal(time.Date(2026, 6, 16, 3, 30, 0, 0, time.Local)) {
		t.Errorf("after: %v", got)
	}
	if got := nextRun(before, "nonsense"); !got.Equal(time.Date(2026, 6, 15, 3, 30, 0, 0, time.Local)) {
		t.Errorf("invalid setting should use the default: %v", got)
	}
}

func orphansOf(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(filepath.Join(dir, "orphans"), func(p string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestSnapshotComesAfterPurgeAndClearsStaleTempFiles(t *testing.T) {
	e := newEnv(t)
	addDoc(t, e, 1, sha('a'), noon.Add(-31*24*time.Hour).Unix(), 0)
	backup := filepath.Join(e.dir, "backup")
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(backup, "archive-20260101.db.tmp")
	if err := os.WriteFile(stale, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp file kept: %v", err)
	}
	snap, err := db.Open(context.Background(), filepath.Join(backup, "archive-20260615.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snap.Close() }()
	if n := count(t, snap, `SELECT count(*) FROM documents`); n != 0 {
		t.Fatalf("snapshot still holds %d purged documents", n)
	}
}

func TestPruneDropsStagedPagesOfAbandonedRereadsOnly(t *testing.T) {
	e := newEnv(t)
	for i, c := range []struct {
		status  string
		started time.Time
	}{
		{"needs_look", noon.Add(-31 * 24 * time.Hour)}, // abandoned: removed
		{"needs_look", noon.Add(-24 * time.Hour)},      // recent: kept for a Retry
		{"processing", noon.Add(-31 * 24 * time.Hour)}, // still being read: kept
	} {
		id := i + 1
		exec(t, e.DB, `INSERT INTO documents (id, collection_id, owner_id, sha256, source, status, created_at, updated_at)
			VALUES (?, 1, 1, ?, 'upload', ?, 0, 0)`, id, fmt.Sprintf("%064d", id), c.status)
		exec(t, e.DB, `INSERT INTO reread (document_id, started_at) VALUES (?, ?)`, id, c.started.Unix())
		exec(t, e.DB, `INSERT INTO reread_pages (document_id, page, text) VALUES (?, 1, 'staged')`, id)
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM reread WHERE document_id = 1`) + count(t, e.DB, `SELECT count(*) FROM reread_pages WHERE document_id = 1`); n != 0 {
		t.Fatalf("%d rows of the abandoned re-read left", n)
	}
	if n := count(t, e.DB, `SELECT count(*) FROM reread WHERE document_id > 1`) + count(t, e.DB, `SELECT count(*) FROM reread_pages WHERE document_id > 1`); n != 4 {
		t.Fatalf("%d rows of the other re-reads left, want 4", n)
	}
}

func TestPicturesStayWhileAFileNeverDeletedHereIsStillOnDisk(t *testing.T) {
	e := newEnv(t)
	// Neither is known, as beside the wrong database: one left in place, one set aside.
	_, inPlace := putOld(t, e, "left in place", noon.Add(-48*time.Hour))
	setAside(t, e, sha('a'))
	// Deleted here, its file still waiting out its days set aside.
	deleted(t, e, sha('b'))
	setAside(t, e, sha('b'))
	old := files.New(filepath.Join(e.dir, "files"))
	for _, s := range []string{inPlace, sha('a'), sha('b')} {
		if err := old.CachePage(s, 1, "view", []byte("page")); err != nil {
			t.Fatal(err)
		}
	}
	// Set aside long ago by the clock of the run, yet not due: the one deleted here must outlive it.
	e.Now = func() time.Time { return noon.Add(-OrphanRetention) }
	run(t, e)
	for s, want := range map[string]bool{inPlace: true, sha('a'): true, sha('b'): false} {
		if got := exists(filepath.Join(e.dir, "files", "cache", s, "1-view.jpg")); got != want {
			t.Errorf("%s: pictures kept=%v, want %v", s[:8], got, want)
		}
	}
}

func TestNightlyRunRemovesTheCopyMadeBeforeTheUpgradeAfterThirtyDays(t *testing.T) {
	e := newEnv(t)
	backup := filepath.Join(e.dir, "backup")
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	// The date in a name says nothing of the age: the file's own time decides.
	ages := map[string]time.Duration{
		"archive-before-attributes-20260515.db":     31 * day,
		"archive-before-attributes-20260101.db":     29 * day,
		"archive-before-attributes-20260101.db.bak": 90 * day,
		"my-archive-before-attributes-20260101.db":  90 * day,
		"notes.txt": 90 * day,
	}
	for name, age := range ages {
		p := filepath.Join(backup, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := noon.Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg := stepErr(res, "prune"); msg != "" {
		t.Fatalf("prune step: %s", msg)
	}
	for name := range ages {
		want := name != "archive-before-attributes-20260515.db"
		if got := exists(filepath.Join(backup, name)); got != want {
			t.Errorf("%s exists=%v, want %v", name, got, want)
		}
	}
}

// days is that many days before noon.
func daysBefore(n int) int64 { return noon.Add(-time.Duration(n) * 24 * time.Hour).Unix() }

func TestTrashPurgeTakesClaudesOnlyAfterAPersonsAgreement(t *testing.T) {
	e := newEnv(t)
	agreed := func(id int64, at int64) {
		t.Helper()
		exec(t, e.DB, `UPDATE documents SET agreed_at = ?, agreed_by = 1 WHERE id = ?`, at, id)
	}
	addDoc(t, e, 1, sha('a'), daysBefore(31), 0)  // a person's: purged
	addDoc(t, e, 2, sha('b'), daysBefore(900), 1) // nobody agreed
	addDoc(t, e, 3, sha('c'), daysBefore(900), 1)
	agreed(3, daysBefore(5))
	addDoc(t, e, 4, sha('d'), daysBefore(40), 1)
	agreed(4, daysBefore(0))
	addDoc(t, e, 5, sha('e'), daysBefore(40), 1)
	agreed(5, daysBefore(31)) // agreed long enough ago: purged
	left := func(when time.Time) []int {
		t.Helper()
		e.Now = func() time.Time { return when }
		if _, err := e.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		rows, err := e.DB.R.Query(`SELECT id FROM documents ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var ids []int
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	for _, c := range []struct {
		after time.Duration
		want  []int
	}{
		{0, []int{2, 3, 4}},
		{29 * 24 * time.Hour, []int{2, 4}},
		{31 * 24 * time.Hour, []int{2}},
		{400 * 24 * time.Hour, []int{2}},
	} {
		if got := left(noon.Add(c.after)); !slices.Equal(got, c.want) {
			t.Fatalf("after %v: documents left = %v, want %v", c.after, got, c.want)
		}
	}
}
