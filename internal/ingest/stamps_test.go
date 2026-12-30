package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/stamps"
)

// download is a one-page PDF as a website would serve it: the date and the ID
// are those of the download, text is what the page says.
func download(n int, text string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	content := "BT (" + text + ") Tj ET"
	var offs []int
	for i, o := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		fmt.Sprintf("<< /CreationDate (D:202401020304%02d) >>", n),
	} {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	at := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R /ID [<%032d> <%032d>] >>\nstartxref\n%d\n%%%%EOF\n",
		len(offs)+1, n, n, at)
	return b.Bytes()
}

func ingest(t *testing.T, s *Service, p authz.Principal, b []byte) Result {
	t.Helper()
	res, err := s.Ingest(context.Background(), p, up("statement.pdf", b))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func exec(t *testing.T, d *db.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.W.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func TestASecondDownloadIsNotAddedAgain(t *testing.T) {
	t.Parallel()
	s, d := setup(t)
	p := principal(1, 1)
	first := ingest(t, s, p, download(1, "Due 1 March"))
	if got := ingest(t, s, p, download(2, "Due 1 March")); got != (Result{DocumentID: first.DocumentID, Duplicate: true}) {
		t.Errorf("second download: %+v", got)
	}
	if got := ingest(t, s, p, download(3, "Due 2 March")); got.Duplicate {
		t.Errorf("another page was refused: %+v", got)
	}
	if n := count(t, d, `SELECT count(*) FROM documents`); n != 2 {
		t.Errorf("documents = %d, want 2", n)
	}
	exec(t, d, `UPDATE documents SET trashed_at = 5`)
	if got := ingest(t, s, p, download(4, "Due 1 March")); got.Duplicate {
		t.Errorf("a paper in Trash counted as a copy: %+v", got)
	}
}

func TestASecondDownloadOfAPaperOutOfSightIsAdded(t *testing.T) {
	t.Parallel()
	blind := principal(1, 1)
	blind.Perms = authz.Upload
	for name, p := range map[string]authz.Principal{"another collection": principal(1, 2), "no view": blind} {
		s, _ := setup(t)
		first := ingest(t, s, principal(2, 1), download(1, "Due 1 March"))
		in := up("statement.pdf", download(2, "Due 1 March"))
		in.CollectionID = p.Collections[0]
		got, err := s.Ingest(context.Background(), p, in)
		if err != nil || got.Duplicate || got.DocumentID == first.DocumentID {
			t.Errorf("%s: %+v err=%v", name, got, err)
		}
		if again := ingest(t, s, p, download(3, "Due 1 March")); again.DocumentID != got.DocumentID {
			t.Errorf("%s: own paper not found: %+v", name, again)
		}
	}
}

func TestPDFsWithoutASecondHashDoNotMatchEachOther(t *testing.T) {
	t.Parallel()
	s, d := setup(t)
	p := principal(1, 1)
	ingest(t, s, p, pdf("one"))
	if got := ingest(t, s, p, pdf("two")); got.Duplicate {
		t.Fatalf("refused: %+v", got)
	}
	if n := count(t, d, `SELECT count(*) FROM documents WHERE stamp_sha = '`+stamps.None+`'`); n != 2 {
		t.Errorf("%d rows marked as without a hash, want 2", n)
	}
	ingest(t, s, p, png)
	if n := count(t, d, `SELECT count(*) FROM documents WHERE stamp_sha IS NULL`); n != 1 {
		t.Errorf("%d rows without the column, want the picture's", n)
	}
}

func TestTheSameBytesAreFoundBeforeTheSameStamps(t *testing.T) {
	t.Parallel()
	s, d := setup(t)
	p := principal(1, 1)
	ingest(t, s, p, download(1, "Due 1 March"))
	exec(t, d, `UPDATE documents SET trashed_at = 5`)
	second := ingest(t, s, p, download(2, "Due 1 March"))
	exec(t, d, `UPDATE documents SET trashed_at = NULL`)
	if got := ingest(t, s, p, download(2, "Due 1 March")); got.DocumentID != second.DocumentID {
		t.Errorf("got %+v, want %d", got, second.DocumentID)
	}
}

// A mail read again brings the refused attachment back under the same key.
func TestAKeyRepeatedWithARefusedDownloadAddsNothing(t *testing.T) {
	t.Parallel()
	s, d := setup(t)
	p := principal(1, 1)
	send := func(n int) Result {
		in := up("statement.pdf", download(n, "Due 1 March"))
		in.Source, in.IngestKey = "email", "mail:<id@example.com>:0"
		res, err := s.Ingest(context.Background(), p, in)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	first := send(1)
	for range 2 {
		if got := send(2); got.DocumentID != first.DocumentID || !got.Duplicate {
			t.Errorf("%+v", got)
		}
	}
	first = ingest(t, s, p, download(3, "Due 2 March"))
	in := up("statement.pdf", download(4, "Due 2 March"))
	in.IngestKey = "mail:<other@example.com>:0"
	for range 2 {
		in.Reader = bytes.NewReader(download(4, "Due 2 March"))
		if got, err := s.Ingest(context.Background(), p, in); err != nil || got.DocumentID != first.DocumentID || !got.Duplicate {
			t.Errorf("%+v %v", got, err)
		}
	}
	if n := count(t, d, `SELECT count(*) FROM documents`); n != 2 {
		t.Errorf("documents = %d, want 2", n)
	}
}

func TestFillStampsGoesOnWhereItStopped(t *testing.T) {
	t.Parallel()
	s, d := setup(t)
	p := principal(1, 1)
	old := ingest(t, s, p, download(1, "Due 1 March")).DocumentID
	outdated := ingest(t, s, p, download(2, "Due 2 March")).DocumentID
	gone := ingest(t, s, p, download(3, "Due 3 March")).DocumentID
	done := ingest(t, s, p, download(4, "Due 4 March")).DocumentID
	picture := ingest(t, s, p, png).DocumentID
	var sha string
	if err := d.R.QueryRow(`SELECT sha256 FROM documents WHERE id = ?`, gone).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	path, err := s.Files.Path(sha)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	exec(t, d, `UPDATE documents SET stamp_sha = NULL WHERE id IN (?, ?)`, old, gone)
	exec(t, d, `UPDATE documents SET stamp_sha = '1:abc' WHERE id = ?`, outdated)
	exec(t, d, `UPDATE documents SET stamp_sha = ? WHERE id = ?`, stamps.None+"done", done)
	// The newest upload is the oldest paper, so that the order is not that of the ids.
	exec(t, d, `UPDATE documents SET created_at = 1 WHERE id = ?`, gone)
	exec(t, d, `CREATE TABLE filled (id INTEGER)`)
	exec(t, d, `CREATE TRIGGER filled AFTER UPDATE OF stamp_sha ON documents BEGIN INSERT INTO filled VALUES (new.id); END`)
	exec(t, d, fmt.Sprintf(`CREATE TRIGGER stop BEFORE UPDATE OF stamp_sha ON documents WHEN new.id = %d BEGIN SELECT RAISE(ABORT, 'no'); END`, outdated))

	s.FillStamps(context.Background())
	exec(t, d, `DROP TRIGGER stop`)
	s.FillStamps(context.Background())

	var order []int64
	rows, err := d.R.Query(`SELECT id FROM filled ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		order = append(order, id)
	}
	if want := []int64{gone, old, outdated}; !slices.Equal(order, want) {
		t.Errorf("filled %v, want %v", order, want)
	}
	for id, want := range map[int64]string{
		old:      hashOf(t, download(1, "Due 1 March")),
		outdated: hashOf(t, download(2, "Due 2 March")),
		gone:     stamps.None,
		done:     stamps.None + "done",
		picture:  "",
	} {
		var got string
		if err := d.R.QueryRow(`SELECT coalesce(stamp_sha, '') FROM documents WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("paper %d: %q, want %q", id, got, want)
		}
	}
}

// The disk with the files may come up after the server does.
func TestAFileThatCannotBeReadIsTriedAgain(t *testing.T) {
	t.Parallel()
	for name, breakIt := range map[string]func(t *testing.T, path string) (mend func() error){
		"not mounted": func(t *testing.T, path string) func() error {
			all := filepath.Dir(filepath.Dir(path))
			if err := os.Rename(all, all+"-away"); err != nil {
				t.Fatal(err)
			}
			return func() error { return os.Rename(all+"-away", all) }
		},
		"not a file one can read": func(t *testing.T, path string) func() error {
			if err := errors.Join(os.Rename(path, path+"-away"), os.Mkdir(path, 0o700)); err != nil {
				t.Fatal(err)
			}
			return func() error { return errors.Join(os.Remove(path), os.Rename(path+"-away", path)) }
		},
	} {
		s, d := setup(t)
		b := download(1, "Due 1 March")
		id := ingest(t, s, principal(1, 1), b).DocumentID
		exec(t, d, `UPDATE documents SET stamp_sha = NULL`)
		sum := sha256.Sum256(b)
		path, err := s.Files.Path(hex.EncodeToString(sum[:]))
		if err != nil {
			t.Fatal(err)
		}
		mend := breakIt(t, path)
		s.FillStamps(context.Background())
		if n := count(t, d, `SELECT count(*) FROM documents WHERE stamp_sha IS NULL`); n != 1 {
			t.Errorf("%s: something was stored", name)
		}
		if err := mend(); err != nil {
			t.Fatal(err)
		}
		s.FillStamps(context.Background())
		var got string
		if err := d.R.QueryRow(`SELECT coalesce(stamp_sha, '') FROM documents WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != hashOf(t, b) {
			t.Errorf("%s: %q once it can be read", name, got)
		}
	}
}

// Not parallel, nor is the next: they hold up every other hash.
func TestASenderThatLeavesWhileOthersAreHashedHasItsPaperFiled(t *testing.T) {
	s, d := setup(t)
	b := download(1, "Due 1 March")
	sum := sha256.Sum256(b)
	path, err := s.Files.Path(hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	hashing <- struct{}{}
	free := sync.OnceFunc(func() { <-hashing })
	defer free()
	filed := make(chan error, 1)
	go func() {
		_, err := s.Ingest(ctx, principal(1, 1), up("statement.pdf", b))
		filed <- err
	}()
	for { // until the file is in: before that, leaving stops the upload
		if _, err := os.Stat(path); err == nil {
			break
		}
		select {
		case err := <-filed:
			t.Fatalf("done before its turn: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
	leave()
	if err := ended(t, filed); err != nil {
		t.Fatal(err)
	}
	if n := count(t, d, `SELECT count(*) FROM documents WHERE stamp_sha IS NULL`); n != 1 {
		t.Error("not filed as a paper whose hash is not known yet")
	}
	free()
	s.FillStamps(context.Background())
	if n := count(t, d, `SELECT count(*) FROM documents WHERE stamp_sha = '`+hashOf(t, b)+`'`); n != 1 {
		t.Error("the hash is not filled in later")
	}
}

func TestFillStampsWaitsItsTurnAndNoLongerThanItsContext(t *testing.T) {
	s, d := setup(t)
	ingest(t, s, principal(1, 1), download(1, "Due 1 March"))
	exec(t, d, `UPDATE documents SET stamp_sha = NULL`)
	hashing <- struct{}{}
	defer func() { <-hashing }()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	filled := make(chan error, 1)
	go func() {
		s.FillStamps(ctx)
		filled <- nil
	}()
	_ = ended(t, filled)
	if n := count(t, d, `SELECT count(*) FROM documents WHERE stamp_sha IS NULL`); n != 1 {
		t.Error("something was stored")
	}
}

// ended waits for what must not wait for its turn any more.
func ended(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("still waiting")
		return nil
	}
}

func hashOf(t *testing.T, b []byte) string {
	t.Helper()
	h, err := stamps.Hash(bytes.NewReader(b), int64(len(b)))
	if err != nil || h == stamps.None {
		t.Fatalf("no hash: %q %v", h, err)
	}
	return h
}
