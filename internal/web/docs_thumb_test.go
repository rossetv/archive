package web

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// onePagePDF is a blank page of w by h points; pdfium needs no cross-reference table.
func onePagePDF(w, h int) []byte {
	return fmt.Appendf(nil, "%%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 %d %d]>>endobj\ntrailer<</Root 1 0 R>>\n%%%%EOF\n", w, h)
}

func (e *docsEnv) addFile(t *testing.T, mime string, data []byte) int64 {
	t.Helper()
	sha, _, err := e.D.Files.Put(context.Background(), bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return e.addDoc(t, e.Alex, e.AlexCol, "Made-up paper", mime, sha)
}

func imageSize(t *testing.T, rec *httptest.ResponseRecorder) (int, int) {
	t.Helper()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("status %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	cfg, _, err := image.DecodeConfig(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}

func TestThumbIsTheTopOfTheFirstPageAndRevalidates(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addFile(t, "application/pdf", onePagePDF(200, 1000))
	rec := e.call(e.Alex, "GET", docPath(id, "/thumb"), nil)
	etag := rec.Header().Get("ETag")
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-cache" || etag == "" {
		t.Errorf("cache %q, etag %q", cc, etag)
	}
	if w, h := imageSize(t, rec); w != 480 || h != 678 {
		t.Errorf("size %dx%d, want 480x678", w, h)
	}
	if again := e.call(e.Alex, "GET", docPath(id, "/thumb"), nil, "If-None-Match", etag); again.Code != http.StatusNotModified {
		t.Errorf("revalidation: %d", again.Code)
	}
	if other := e.call(e.Sam, "GET", docPath(id, "/thumb"), nil, "If-None-Match", etag); other.Code != http.StatusNotFound {
		t.Errorf("another person's document: %d", other.Code)
	}
}

func TestThumbOfAFileWithNoPictureIsEmptyNotMissing(t *testing.T) {
	e := newDocsEnv(t)
	for name, id := range map[string]int64{
		"broken pdf":   e.addFile(t, "application/pdf", []byte("%PDF-1.4\nnot a pdf")),
		"broken photo": e.addFile(t, "image/jpeg", []byte("\xff\xd8\xff\x00cut short")),
		"text":         e.addFile(t, "text/plain", []byte("plain words")),
		"no file":      e.addDoc(t, e.Alex, e.AlexCol, "Gone", "application/pdf", strings.Repeat("cd", 32)),
	} {
		for range 2 {
			if rec := e.call(e.Alex, "GET", docPath(id, "/thumb"), nil); rec.Code != http.StatusNoContent {
				t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestThumbOfATrashedDocumentFollowsItsPages(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addFile(t, "application/pdf", onePagePDF(200, 280))
	e.exec(t, `UPDATE documents SET trashed_at = 1, pages = 1 WHERE id = ?`, id)
	for _, user := range []int64{e.Alex, e.Robin} {
		page := e.call(user, "GET", docPath(id, "/pages/1"), nil).Code
		if thumb := e.call(user, "GET", docPath(id, "/thumb"), nil).Code; thumb != page {
			t.Errorf("user %d: thumb %d, page %d", user, thumb, page)
		}
	}
}

func TestTallPageIsShownByWidthAndLargePagesAreSharper(t *testing.T) {
	e := newDocsEnv(t)
	receipt := e.addFile(t, "application/pdf", onePagePDF(200, 1540))
	if w, h := imageSize(t, e.call(e.Alex, "GET", docPath(receipt, "/pages/1"), nil)); w < 1000 || h < 7*w {
		t.Errorf("receipt %dx%d, want it wide enough to read", w, h)
	}
	sheet := e.addFile(t, "application/pdf", onePagePDF(595, 842))
	plain := e.call(e.Alex, "GET", docPath(sheet, "/pages/1"), nil)
	large := e.call(e.Alex, "GET", docPath(sheet, "/pages/1?size=large"), nil)
	if plain.Header().Get("ETag") == large.Header().Get("ETag") {
		t.Error("both sizes carry one ETag")
	}
	w, h := imageSize(t, plain)
	lw, lh := imageSize(t, large)
	if max(w, h) != 1600 || lw < 2200 || lw*lh > 8_000_000 {
		t.Errorf("plain %dx%d, large %dx%d", w, h, lw, lh)
	}
}
