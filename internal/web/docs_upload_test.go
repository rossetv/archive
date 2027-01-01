package web

import (
	"bytes"
	"fmt"
	"io"
	"strings"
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

func TestAnUploadThatCannotBeStoredIsTheServersFault(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `CREATE TRIGGER full_disk BEFORE INSERT ON documents WHEN NEW.filename LIKE 'lost%' BEGIN SELECT RAISE(ABORT, 'disk is full'); END`)
	rec := upload(e, e.Alex, [2]string{"lost.pdf", pdfBytes + "a"})
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "Archive could not store the file") {
		t.Errorf("alone: %d %s", rec.Code, rec.Body)
	}
	rec = upload(e, e.Alex, [2]string{"kept.pdf", pdfBytes + "b"}, [2]string{"lost.pdf", pdfBytes + "c"}, [2]string{"also.pdf", pdfBytes + "d"})
	res := decodeInto[api.UploadResponse](t, rec).Results
	if rec.Code != 200 || len(res) != 3 || res[0].DocumentID == 0 || res[1].Error != "Archive could not store the file" || res[2].DocumentID == 0 {
		t.Errorf("among others: %d %+v", rec.Code, res)
	}
}

func TestAnUploadCutShortIsTheSendersFault(t *testing.T) {
	e := newDocsEnv(t)
	body, ct := multipartBody([2]string{"cut.pdf", pdfBytes + strings.Repeat("x", 8<<10)})
	whole, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := e.call(e.Alex, "POST", "/api/documents", bytes.NewReader(whole[:len(whole)/2]), "Content-Type", ct)
	if rec.Code != 400 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestDocsUploadSaysThatARefusedFileIsAScanThatWasNotKept(t *testing.T) {
	e := newDocsEnv(t)
	send := func(body string) api.UploadResult {
		t.Helper()
		rec := upload(e, e.Alex, [2]string{"scan.pdf", body})
		if rec.Code != 200 {
			t.Fatalf("upload: %d %s", rec.Code, rec.Body)
		}
		return decodeInto[api.UploadResponse](t, rec).Results[0]
	}
	kept, dropped := send(pdfBytes+"kept").DocumentID, send(pdfBytes+"dropped").DocumentID
	e.exec(t, `INSERT INTO dropped_scans (dropped_id, kept_id, sha256) SELECT id, ?, sha256 FROM documents WHERE id = ?`, kept, dropped)
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, dropped)
	if got := send(pdfBytes + "dropped"); !got.Dropped || !got.Duplicate || got.DocumentID != kept {
		t.Errorf("the dropped file again: %+v", got)
	}
	if got := send(pdfBytes + "kept"); got.Dropped || !got.Duplicate {
		t.Errorf("a file that is there: %+v", got)
	}
}
