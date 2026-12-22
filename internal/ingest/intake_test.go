package ingest

import (
	"context"
	"testing"
)

func TestADifferentFileUnderAUsedKeyIsKept(t *testing.T) {
	s, d := setup(t)
	p := principal(1, 1)
	put := func(tag string) Result {
		t.Helper()
		in := up("m.pdf", pdf(tag))
		in.IngestKey = "mail:<id@example.com>:0"
		res, err := s.Ingest(context.Background(), p, in)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	first, second := put("first"), put("second")
	if second.Duplicate || second.DocumentID == first.DocumentID {
		t.Fatalf("second = %+v, first = %+v", second, first)
	}
	for tag, want := range map[string]int64{"first": first.DocumentID, "second": second.DocumentID} {
		if again := put(tag); !again.Duplicate || again.DocumentID != want {
			t.Errorf("%s again = %+v, want document %d", tag, again, want)
		}
	}
	if n := count(t, d, `SELECT count(*) FROM documents`); n != 2 {
		t.Fatalf("documents = %d", n)
	}
}

func TestAPDFWithStrayBytesBeforeItsHeaderIsAccepted(t *testing.T) {
	s, d := setup(t)
	res, err := s.Ingest(context.Background(), principal(1, 1), up("a.pdf", append([]byte("\xef\xbb\xbf\r\n"), pdf("x")...)))
	if err != nil {
		t.Fatal(err)
	}
	var mime string
	if err := d.R.QueryRow(`SELECT mime FROM documents WHERE id = ?`, res.DocumentID).Scan(&mime); err != nil || mime != "application/pdf" {
		t.Fatalf("mime = %q, %v", mime, err)
	}
}
