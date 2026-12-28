package ingest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
)

// atEnd calls fn once, when the reader it wraps has given everything.
type atEnd struct {
	r  io.Reader
	fn func()
}

func (a *atEnd) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if err == io.EOF && a.fn != nil {
		a.fn()
		a.fn = nil
	}
	return n, err
}

// long is past the bytes read to recognise a file, so that its end is reached while it is stored.
func long() []byte { return pdf(strings.Repeat("x", 2*sniffLen)) }

func TestAFinishedUploadIsKeptWhenTheConnectionCloses(t *testing.T) {
	s, d := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := up("bill.pdf", nil)
	in.Reader = &atEnd{r: bytes.NewReader(long()), fn: cancel}
	res, err := s.Ingest(ctx, principal(1, 1), in)
	if err != nil || res.DocumentID == 0 || count(t, d, `SELECT count(*) FROM documents`) != 1 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestAStoredFileWithoutADocumentSaysSo(t *testing.T) {
	s, d := setup(t)
	if _, err := d.W.Exec(`CREATE TRIGGER no BEFORE INSERT ON documents BEGIN SELECT RAISE(ABORT, 'refused by the test'); END`); err != nil {
		t.Fatal(err)
	}
	_, err := s.Ingest(context.Background(), principal(1, 1), up("bill.pdf", pdf("a")))
	if !errors.Is(err, ErrNotRecorded) || !strings.Contains(err.Error(), "refused by the test") {
		t.Fatalf("err = %v", err)
	}
	// A refused file was never stored.
	if _, err := s.Ingest(context.Background(), principal(1, 1), up("a.txt", []byte("words"))); errors.Is(err, ErrNotRecorded) {
		t.Fatalf("unsupported file: %v", err)
	}
}

func TestTheSendersRightsAreAskedAgainBeforeTheDocumentIsMade(t *testing.T) {
	gone := errors.New("account is off")
	for name, c := range map[string]struct {
		now  authz.Principal
		err  error
		want error
	}{
		"upload right gone": {now: authz.Principal{UserID: 1, Perms: authz.View, Collections: []int64{2}}, want: ErrForbidden},
		"collection gone":   {now: principal(1, 1), want: ErrForbidden},
		"account gone":      {err: gone, want: gone},
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			stored := false
			in := up("bill.pdf", nil)
			in.Reader = &atEnd{r: bytes.NewReader(long()), fn: func() { stored = true }}
			in.CollectionID = 2
			in.Recheck = func(context.Context) (authz.Principal, error) {
				if !stored {
					t.Error("asked before the file was in")
				}
				return c.now, c.err
			}
			_, err := s.Ingest(context.Background(), principal(1, 2), in)
			if !errors.Is(err, c.want) || !errors.Is(err, ErrNotRecorded) {
				t.Fatalf("err = %v", err)
			}
			if n := count(t, d, `SELECT count(*) FROM documents`); n != 0 {
				t.Fatalf("documents = %d", n)
			}
			if n := count(t, d, `SELECT count(*) FROM cleanable_files`); n != 1 {
				t.Fatalf("files left to the cleaning = %d", n)
			}
		})
	}
}

func TestALongNameIsCutQuickly(t *testing.T) {
	start := time.Now()
	got := cleanName("dir/" + strings.Repeat("é", 1<<17))
	if took := time.Since(start); got != strings.Repeat("é", maxFilename) || took > 2*time.Second {
		t.Fatalf("%d bytes in %v", len(got), took)
	}
}

func TestAStoredNameHasNoInvisibleCharacters(t *testing.T) {
	for in, want := range map[string]string{
		"a\u202eb\u200fc\u061c.pdf":     "abc.pdf",
		"in\u200bvo\u2066ice\ufeff.pdf": "invoice.pdf",
		"two\r\nlines\u2028\u0085.pdf":  "twolines.pdf",
		"Ünï 請求書 فاتورة.pdf":            "Ünï 請求書 فاتورة.pdf",
		"\u200b.\u200b":                 "",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestADownloadNameEndsInTheDocumentsType(t *testing.T) {
	for _, c := range []struct{ name, mime, want string }{
		{"scan.PDF", "application/pdf", "scan.PDF"},
		{"photo.jpeg", "image/jpeg", "photo.jpeg"},
		{"photo.jpg", "image/jpeg", "photo.jpg"},
		{"bill.exe", "application/pdf", "bill.exe.pdf"},
		{"shot.jpg", "image/png", "shot.jpg.png"},
		{"IMG_1", "image/heic", "IMG_1.heic"},
		{"", "application/pdf", "document.pdf"},
		{"old\u202ename.pdf", "application/pdf", "oldname.pdf"},
		{".pdf", "application/pdf", "document.pdf"},
		{" .PDF", "application/pdf", "document.PDF"},
		{"..", "application/pdf", "document.pdf"},
		{"\u200e.pdf", "application/pdf", "document.pdf"},
		{"\u3164.jpg", "image/jpeg", "document.jpg"},
		{".env.pdf", "application/pdf", "env.pdf"},
		{"..notes", "image/png", "notes.png"},
	} {
		if got := DownloadName(c.name, c.mime); got != c.want {
			t.Errorf("DownloadName(%q, %q) = %q, want %q", c.name, c.mime, got, c.want)
		}
	}
}

func TestANameKeepsTheJoinersItIsSpeltWith(t *testing.T) {
	for _, name := range []string{
		"می\u200cخواهم.pdf",
		"क्\u200dष.pdf",
		"👨\u200d👩\u200d👧.pdf",
	} {
		if got := cleanName(name); got != name {
			t.Errorf("cleanName(%q) = %q", name, got)
		}
		if got := DownloadName(name, "application/pdf"); got != name {
			t.Errorf("DownloadName(%q) = %q", name, got)
		}
	}
	// A joiner that joins nothing is not left to start a download's name.
	if got := DownloadName(".\u200d😀", "application/pdf"); got != "😀.pdf" {
		t.Errorf("DownloadName = %q", got)
	}
}
