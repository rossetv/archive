package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/search"
)

func setup(t *testing.T) (*Service, *db.DB) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1), (2, 'sam@example.com', 1)`,
		`INSERT INTO collections (id, name, is_default) VALUES (1, 'Household', 1), (2, 'Work', 0)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return &Service{DB: d, Files: files.New(t.TempDir()), Queue: jobs.NewQueue(d), Now: time.Now, IndexMeta: search.IndexMeta}, d
}

func principal(user int64, colls ...int64) authz.Principal {
	return authz.Principal{UserID: user, Perms: authz.Upload | authz.View, Collections: colls}
}

func pdf(tag string) []byte { return []byte("%PDF-1.4\n" + tag + "\n%%EOF") }

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 24)...)

func up(name string, b []byte) Input {
	return Input{Reader: bytes.NewReader(b), Filename: name, Source: "upload"}
}

func count(t *testing.T, d *db.DB, q string) (n int) {
	t.Helper()
	if err := d.R.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestIngestCreatesDocumentFTSAndJob(t *testing.T) {
	s, d := setup(t)
	res, err := s.Ingest(context.Background(), principal(1, 1), up("bill.pdf", pdf("a")))
	if err != nil || res.Duplicate {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	var status, mime, title string
	var coll, owner int64
	if err := d.R.QueryRow(`SELECT status, mime, title, collection_id, owner_id FROM documents WHERE id = ?`, res.DocumentID).
		Scan(&status, &mime, &title, &coll, &owner); err != nil {
		t.Fatal(err)
	}
	if status != "processing" || mime != "application/pdf" || title != "bill.pdf" || coll != 1 || owner != 1 {
		t.Fatalf("got %s %s %s %d %d", status, mime, title, coll, owner)
	}
	if n := count(t, d, `SELECT count(*) FROM fts WHERE fts MATCH 'bill'`); n != 1 {
		t.Fatalf("fts rows = %d", n)
	}
	if n := count(t, d, `SELECT count(*) FROM jobs WHERE kind = 'extract' AND state = 'queued'`); n != 1 {
		t.Fatalf("jobs = %d", n)
	}
}

func TestSniffByContentNotName(t *testing.T) {
	s, _ := setup(t)
	p := principal(1, 1)
	ctx := context.Background()
	// A PNG named .pdf is accepted as a PNG; a PDF named .jpg as a PDF.
	for name, c := range map[string]struct {
		b    []byte
		mime string
	}{
		"photo.pdf": {png, "image/png"},
		"scan.jpg":  {pdf("b"), "application/pdf"},
		"live.heic": {append([]byte("\x00\x00\x00\x18ftypheic"), make([]byte, 20)...), "image/heic"},
		"cam.bin":   {append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 20)...), "image/jpeg"},
	} {
		res, err := s.Ingest(ctx, p, up(name, c.b))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var mime string
		_ = s.DB.R.QueryRow(`SELECT mime FROM documents WHERE id = ?`, res.DocumentID).Scan(&mime)
		if mime != c.mime {
			t.Errorf("%s: mime %s, want %s", name, mime, c.mime)
		}
	}
	for _, b := range [][]byte{[]byte("hello world"), []byte("PK\x03\x04zip"), {}} {
		if _, err := s.Ingest(ctx, p, up("renamed.pdf", b)); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%q: err = %v", b, err)
		}
	}
}

type endless struct{ n int64 }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	e.n += int64(len(p))
	return len(p), nil
}

func TestSizeCapStopsStreaming(t *testing.T) {
	s, d := setup(t)
	src := &endless{}
	r := io.MultiReader(strings.NewReader("%PDF-1.4\n"), src)
	_, err := s.Ingest(context.Background(), principal(1, 1), Input{Reader: r, Filename: "big.pdf", Source: "upload"})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	if src.n > 101<<20+1<<20 {
		t.Fatalf("read %d bytes past the cap", src.n)
	}
	if n := count(t, d, `SELECT count(*) FROM documents`); n != 0 {
		t.Fatalf("documents = %d", n)
	}
}

func TestDuplicateScope(t *testing.T) {
	s, d := setup(t)
	ctx := context.Background()
	first, err := s.Ingest(ctx, principal(1, 1), up("a.pdf", pdf("same")))
	if err != nil {
		t.Fatal(err)
	}
	// Same user, same scope: the existing document comes back.
	again, err := s.Ingest(ctx, principal(1, 1), up("b.pdf", pdf("same")))
	if err != nil || !again.Duplicate || again.Repeat || again.DocumentID != first.DocumentID {
		t.Fatalf("again=%+v err=%v", again, err)
	}
	// Another user who cannot see collection 1 gets a new document on the same blob.
	in := up("c.pdf", pdf("same"))
	in.CollectionID = 2
	other, err := s.Ingest(ctx, principal(2, 2), in)
	if err != nil || other.Duplicate || other.DocumentID == first.DocumentID {
		t.Fatalf("other=%+v err=%v", other, err)
	}
	if n := count(t, d, `SELECT count(DISTINCT sha256) FROM documents`); n != 1 {
		t.Fatalf("distinct blobs = %d", n)
	}
	// A trashed copy is not a duplicate.
	if _, err := d.W.Exec(`UPDATE documents SET trashed_at = 5 WHERE id = ?`, first.DocumentID); err != nil {
		t.Fatal(err)
	}
	third, err := s.Ingest(ctx, principal(1, 1), up("d.pdf", pdf("same")))
	if err != nil || third.Duplicate {
		t.Fatalf("third=%+v err=%v", third, err)
	}
}

func TestIngestKeyIdempotentUnderConcurrency(t *testing.T) {
	s, d := setup(t)
	var wg sync.WaitGroup
	res := make([]Result, 2)
	errs := make([]error, 2)
	for i := range res {
		wg.Add(1)
		go func() {
			defer wg.Done()
			in := up("m.pdf", pdf("mail"))
			in.IngestKey = "mail:<id@example.com>:0"
			res[i], errs[i] = s.Ingest(context.Background(), principal(1, 1), in)
		}()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if res[0].DocumentID != res[1].DocumentID || res[0].Duplicate == res[1].Duplicate {
		t.Fatalf("results %+v", res)
	}
	if n := count(t, d, `SELECT count(*) FROM documents`); n != 1 {
		t.Fatalf("documents = %d", n)
	}
	// A trashed document is no exact copy any more, so only the key makes this a repeat.
	if _, err := d.W.Exec(`UPDATE documents SET trashed_at = 1`); err != nil {
		t.Fatal(err)
	}
	in := up("m.pdf", pdf("mail"))
	in.IngestKey = "mail:<id@example.com>:0"
	again, err := s.Ingest(context.Background(), principal(1, 1), in)
	if err != nil || !again.Duplicate || !again.Repeat || again.DocumentID != res[0].DocumentID {
		t.Fatalf("again=%+v err=%v", again, err)
	}
}

func TestIngestKeyIsPerOwner(t *testing.T) {
	s, d := setup(t)
	ctx := context.Background()
	in1 := up("m.pdf", pdf("mail"))
	in1.IngestKey = "mail:<id@example.com>:0"
	first, err := s.Ingest(ctx, principal(1, 1), in1)
	if err != nil {
		t.Fatal(err)
	}
	in2 := up("m.pdf", pdf("mail"))
	in2.IngestKey = "mail:<id@example.com>:0"
	in2.CollectionID = 2
	second, err := s.Ingest(ctx, principal(2, 2), in2)
	if err != nil || second.Duplicate || second.DocumentID == first.DocumentID {
		t.Fatalf("second=%+v first=%+v err=%v", second, first, err)
	}
	if n := count(t, d, `SELECT count(*) FROM documents WHERE ingest_key IS NOT NULL`); n != 2 {
		t.Fatalf("documents = %d", n)
	}
}

func TestCollectionMustBeVisible(t *testing.T) {
	s, d := setup(t)
	ctx := context.Background()
	in := up("a.pdf", pdf("x"))
	in.CollectionID = 2
	if _, err := s.Ingest(ctx, principal(1, 1), in); !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v", err)
	}
	if n := count(t, d, `SELECT count(*) FROM documents`); n != 0 {
		t.Fatalf("documents = %d", n)
	}
	all := principal(1)
	all.AllCollections = true
	in = up("a.pdf", pdf("x"))
	in.CollectionID = 2
	if _, err := s.Ingest(ctx, all, in); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownCollectionIsForbiddenForAllCollections(t *testing.T) {
	s, d := setup(t)
	all := principal(1)
	all.AllCollections = true
	in := up("a.pdf", pdf("x"))
	in.CollectionID = 99
	if _, err := s.Ingest(context.Background(), all, in); !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v", err)
	}
	if n := count(t, d, `SELECT count(*) FROM documents`); n != 0 {
		t.Fatalf("documents = %d", n)
	}
}

func TestUnknownCollectionIsRefusedBeforeAnyBlobIsWritten(t *testing.T) {
	s, _ := setup(t)
	root := t.TempDir()
	s.Files = files.New(root)
	all := principal(1)
	all.AllCollections = true
	in := up("a.pdf", pdf("x"))
	in.CollectionID = 99
	if _, err := s.Ingest(context.Background(), all, in); !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v", err)
	}
	blobs := 0
	_ = filepath.WalkDir(root, func(_ string, e fs.DirEntry, _ error) error {
		if e != nil && !e.IsDir() {
			blobs++
		}
		return nil
	})
	if blobs != 0 {
		t.Fatalf("%d files written for a refused upload", blobs)
	}
}

func TestNeedsUploadPermission(t *testing.T) {
	s, _ := setup(t)
	_, err := s.Ingest(context.Background(), authz.Principal{UserID: 1, Perms: authz.View}, up("a.pdf", pdf("x")))
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v", err)
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\x\scan 1.pdf`: "scan 1.pdf",
		"../../etc/passwd":      "passwd",
		"a\x00b\n.pdf":          "ab.pdf",
		"":                      "",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestIngestWithoutIndexMetaStillIndexesTheRow(t *testing.T) {
	s, d := setup(t)
	s.IndexMeta = nil
	if _, err := s.Ingest(context.Background(), principal(1, 1), up("gasbill.pdf", pdf("z"))); err != nil {
		t.Fatal(err)
	}
	if n := count(t, d, `SELECT count(*) FROM fts WHERE fts MATCH 'gasbill'`); n != 1 {
		t.Fatalf("fts rows = %d", n)
	}
}

// The clean-up removes only files it knows were its own, so a failure must not leave one it cannot place.
func TestAFileWhoseDocumentCouldNotBeMadeIsKnownToTheCleanUp(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON documents BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(context.Background(), principal(1, 1), up("bill.pdf", pdf("a"))); err == nil {
		t.Fatal("the document was made")
	}
	if n := count(t, d, `SELECT count(*) FROM cleanable_files`); n != 1 {
		t.Errorf("%d files recorded, want 1", n)
	}
}

func TestAnUploaderWhoCannotViewIsToldOnlyOfTheirOwnCopies(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	first, err := s.Ingest(ctx, principal(2, 1), up("a.pdf", pdf("same")))
	if err != nil {
		t.Fatal(err)
	}
	blind := principal(1, 1)
	blind.Perms = authz.Upload
	own, err := s.Ingest(ctx, blind, up("b.pdf", pdf("same")))
	if err != nil || own.Duplicate || own.DocumentID == first.DocumentID {
		t.Fatalf("another's copy: %+v err=%v", own, err)
	}
	again, err := s.Ingest(ctx, blind, up("c.pdf", pdf("same")))
	if err != nil || !again.Duplicate || again.DocumentID != own.DocumentID {
		t.Fatalf("own copy: %+v err=%v", again, err)
	}
}

func TestOnlyThePromisedFileBecomesADocument(t *testing.T) {
	s, d := setup(t)
	want := pdf("promised")
	sum := sha256.Sum256(want)
	promised := func(body []byte) Input {
		in := up("bill.pdf", body)
		in.Size, in.SHA256 = int64(len(want)), hex.EncodeToString(sum[:])
		return in
	}
	if _, err := s.Ingest(context.Background(), principal(1, 1), promised(pdf("somebody"))); !errors.Is(err, ErrOtherFile) {
		t.Fatalf("got %v", err)
	}
	if n := count(t, d, `SELECT (SELECT count(*) FROM documents) + (SELECT count(*) FROM cleanable_files)`); n != 0 {
		t.Fatalf("%d rows for a refused file", n)
	}
	if res, err := s.Ingest(context.Background(), principal(1, 1), promised(want)); err != nil || res.DocumentID == 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestAPromisedFileIsComparedBeforeItsKindIsLookedAt(t *testing.T) {
	s, _ := setup(t)
	// Longer than what the kind is told from, so that the rest is compared too.
	want := bytes.Repeat([]byte("text "), sniffLen)
	sum := sha256.Sum256(want)
	promised := func(body []byte) Input {
		in := up("bill.pdf", body)
		in.Size, in.SHA256 = int64(len(want)), hex.EncodeToString(sum[:])
		return in
	}
	other := append(bytes.Clone(want[:len(want)-1]), '!')
	for _, c := range []struct {
		body []byte
		want error
	}{{other, ErrOtherFile}, {append(bytes.Clone(want), '!'), ErrOtherFile}, {want, ErrUnsupported}} {
		if _, err := s.Ingest(context.Background(), principal(1, 1), promised(c.body)); !errors.Is(err, c.want) {
			t.Errorf("%d bytes: got %v, want %v", len(c.body), err, c.want)
		}
	}
}

// A stop between the file taking its place and its document must not leave a file the clean-up cannot place.
func TestAFileIsKnownToTheCleanUpBeforeItTakesItsPlace(t *testing.T) {
	s, d := setup(t)
	body := pdf("a")
	sum := sha256.Sum256(body)
	dst, err := s.Files.Path(hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	// A file where the blob's folder goes stops the move.
	if err := os.MkdirAll(filepath.Dir(filepath.Dir(dst)), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(dst), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(context.Background(), principal(1, 1), up("bill.pdf", body)); err == nil {
		t.Fatal("stored")
	}
	if n := count(t, d, `SELECT count(*) FROM cleanable_files`); n != 1 {
		t.Errorf("%d files recorded, want 1", n)
	}
}

// unlocked leaves a paper as unlocking its PDF does: another file, and the locked one on record.
func unlocked(t *testing.T, d *db.DB, id int64) {
	t.Helper()
	exec(t, d, `INSERT INTO unlocked_papers (document_id, locked_sha, at) SELECT id, sha256, 1 FROM documents WHERE id = ?`, id)
	exec(t, d, `UPDATE documents SET sha256 = ? WHERE id = ?`, strings.Repeat("f", 64), id)
}

func TestAnUnlockedPaperIsADuplicateOfItsLockedFileOnlyToWhoMaySeeIt(t *testing.T) {
	s, d := setup(t)
	first := ingest(t, s, principal(1, 1), pdf("locked"))
	unlocked(t, d, first.DocumentID)
	if again := ingest(t, s, principal(1, 1), pdf("locked")); !again.Duplicate || again.DocumentID != first.DocumentID {
		t.Errorf("added again by its owner: %+v", again)
	}
	if sams := ingest(t, s, principal(2, 2), pdf("locked")); sams.Duplicate || sams.DocumentID == first.DocumentID {
		t.Errorf("added by someone who may not see it: %+v", sams)
	}
}

func TestALockedFilesPaperIsFoundWithoutReadingEveryPaper(t *testing.T) {
	_, d := setup(t)
	vis, args := authz.Visible(principal(1, 1), "d", authz.Live)
	rows, err := d.R.Query("EXPLAIN QUERY PLAN "+byLockedSHA+" AND "+vis+" ORDER BY d.id LIMIT 1", append([]any{""}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var a, b, c int
		var line string
		if err := rows.Scan(&a, &b, &c, &line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	got := strings.Join(plan, " | ")
	if !strings.Contains(got, "SEARCH d USING INTEGER PRIMARY KEY") {
		t.Errorf("plan: %s", got)
	}
}

func TestIngestKeyOfAnUnlockedPaperStillNamesItsLockedFile(t *testing.T) {
	s, d := setup(t)
	send := func() Result {
		t.Helper()
		in := up("a.pdf", pdf("locked"))
		in.IngestKey = "mail:m1:0"
		res, err := s.Ingest(context.Background(), principal(1, 1), in)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	first := send()
	unlocked(t, d, first.DocumentID)
	// In the Trash it is no copy of anything, so only the key finds it.
	exec(t, d, `UPDATE documents SET trashed_at = 1`)
	if again := send(); !again.Repeat || again.DocumentID != first.DocumentID {
		t.Errorf("the same mail again: %+v", again)
	}
}
