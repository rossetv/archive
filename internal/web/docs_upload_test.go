package web

import (
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestDocsUploadKeepsGoingPastARefusedFile(t *testing.T) {
	e := newDocsEnv(t)
	rec := upload(e, e.Alex,
		[2]string{"first.pdf", pdfBytes + "a"},
		[2]string{"notes.txt", "just words"},
		[2]string{"last.pdf", pdfBytes + "b"})
	if rec.Code != 200 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	res := decodeInto[api.UploadResponse](t, rec).Results
	if len(res) != 3 || res[0].DocumentID == 0 || res[1].Error == "" || res[1].Name != "notes.txt" || res[1].DocumentID != 0 || res[2].DocumentID == 0 {
		t.Fatalf("results: %+v", res)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM documents WHERE filename IN ('first.pdf','last.pdf')`); n != 2 {
		t.Errorf("%d documents stored", n)
	}
}

func TestDocsUploadOverTheFileCapKeepsTheResultsSoFar(t *testing.T) {
	e := newDocsEnv(t)
	files := make([][2]string, docsUploadMaxFiles+2)
	for i := range files {
		files[i] = [2]string{fmt.Sprintf("f%d.pdf", i), pdfBytes + fmt.Sprint(i)}
	}
	rec := upload(e, e.Alex, files...)
	if rec.Code != 200 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	res := decodeInto[api.UploadResponse](t, rec).Results
	if len(res) != len(files) {
		t.Fatalf("%d results for %d files", len(res), len(files))
	}
	for i, r := range res {
		if sent := i < docsUploadMaxFiles; sent != (r.DocumentID != 0) || sent != (r.Error == "") {
			t.Fatalf("result %d: %+v", i, r)
		}
	}
	if res[docsUploadMaxFiles].Error != "Not sent: too many files in one upload" {
		t.Errorf("error = %q", res[docsUploadMaxFiles].Error)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM documents WHERE filename LIKE 'f%.pdf'`); n != docsUploadMaxFiles {
		t.Errorf("%d documents stored", n)
	}
}
