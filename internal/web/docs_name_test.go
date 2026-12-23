package web

import (
	"mime"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestADownloadIsNamedInPlainLettersAndInFull(t *testing.T) {
	e := newDocsEnv(t)
	rec := upload(e, e.Alex, [2]string{"a.pdf", pdfBytes})
	id := decodeInto[api.UploadResponse](t, rec).Results[0].DocumentID
	// A name stored by an earlier version, uncleaned.
	e.exec(t, `UPDATE documents SET filename = ? WHERE id = ?`, "Re\u202eçu.txt", id)
	cd := e.call(e.Alex, "GET", docPath(id, "/download"), nil).Header().Get("Content-Disposition")
	_, params, err := mime.ParseMediaType(cd)
	if err != nil || params["filename"] != "Reçu.txt.pdf" {
		t.Errorf("name = %q (%v)", params["filename"], err)
	}
	if !strings.Contains(cd, `filename=Re_u.txt.pdf;`) || !strings.Contains(cd, "filename*=utf-8''") {
		t.Errorf("header = %s", cd)
	}
}

func TestAnUploadToAFullDiskSaysSo(t *testing.T) {
	e := newDocsEnv(t)
	e.D.Files.FreeSpace = func(string) (uint64, error) { return 0, nil }
	rec := upload(e, e.Alex, [2]string{"a.pdf", pdfBytes}, [2]string{"b.pdf", pdfBytes + "b"})
	if rec.Code != 507 || !strings.Contains(rec.Body.String(), "Archive's disk is nearly full") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
