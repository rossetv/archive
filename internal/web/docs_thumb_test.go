package web

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/pdf"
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

func TestThumbComesSmallForAListRowAndInNoOtherSize(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addFile(t, "application/pdf", onePagePDF(200, 1000))
	big := e.call(e.Alex, "GET", docPath(id, "/thumb"), nil)
	small := e.call(e.Alex, "GET", docPath(id, "/thumb?w=240"), nil)
	etag := small.Header().Get("ETag")
	if etag == big.Header().Get("ETag") {
		t.Errorf("both sizes carry one ETag %q", etag)
	}
	if w, h := imageSize(t, small); w != 240 || h != 339 {
		t.Errorf("size %dx%d, want 240x339", w, h)
	}
	if again := e.call(e.Alex, "GET", docPath(id, "/thumb?w=240"), nil, "If-None-Match", etag); again.Code != http.StatusNotModified {
		t.Errorf("revalidation: %d", again.Code)
	}
	if other := e.call(e.Sam, "GET", docPath(id, "/thumb?w=240"), nil); other.Code != http.StatusNotFound {
		t.Errorf("another person's document: %d", other.Code)
	}
	for _, w := range []string{"", "0", "241", "480", "4800", "x"} {
		if rec := e.call(e.Alex, "GET", docPath(id, "/thumb?w="+w), nil); rec.Code != http.StatusBadRequest {
			t.Errorf("w=%q: %d", w, rec.Code)
		}
	}
	broken := e.addFile(t, "application/pdf", []byte("%PDF-1.4\nnot a pdf"))
	if rec := e.call(e.Alex, "GET", docPath(broken, "/thumb?w=240"), nil); rec.Code != http.StatusNoContent {
		t.Errorf("no picture: %d", rec.Code)
	}
}

func TestAPageComesAtTheWidthAskedForAndInNoOther(t *testing.T) {
	e := newDocsEnv(t)
	sheet := e.addFile(t, "application/pdf", onePagePDF(595, 842))
	receipt := e.addFile(t, "application/pdf", onePagePDF(200, 1540))
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 1000, 600)), nil); err != nil {
		t.Fatal(err)
	}
	picture := e.addFile(t, "image/jpeg", photo.Bytes())
	etags := map[string]bool{}
	for _, c := range []struct {
		id         int64
		ask        int
		wide, high int
	}{
		{sheet, 480, 480, 679}, {sheet, 800, 800, 1132}, {sheet, 1200, 1200, 1698}, {sheet, 1600, 1600, 2264},
		// The most pixels a page is drawn with stops short of 2400.
		{sheet, 2400, 2378, 3365},
		{receipt, 800, 800, 6160},
		{picture, 480, 480, 288}, {picture, 2400, 1000, 600},
	} {
		path := docPath(c.id, fmt.Sprintf("/pages/1?w=%d", c.ask))
		rec := e.call(e.Alex, "GET", path, nil)
		etag := rec.Header().Get("ETag")
		if etags[etag] || rec.Header().Get("Cache-Control") != "private, no-cache" {
			t.Errorf("w=%d: etag %q, cache %q", c.ask, etag, rec.Header().Get("Cache-Control"))
		}
		etags[etag] = true
		if w, h := imageSize(t, rec); w != c.wide || h != c.high {
			t.Errorf("document %d, w=%d: %dx%d, want %dx%d", c.id, c.ask, w, h, c.wide, c.high)
		}
		if again := e.call(e.Alex, "GET", path, nil, "If-None-Match", etag); again.Code != http.StatusNotModified {
			t.Errorf("revalidation of w=%d: %d", c.ask, again.Code)
		}
		if other := e.call(e.Sam, "GET", path, nil); other.Code != http.StatusNotFound {
			t.Errorf("another person's document, w=%d: %d", c.ask, other.Code)
		}
	}
	for _, w := range []string{"", "0", "240", "801", "100000", "-480", "x"} {
		if rec := e.call(e.Alex, "GET", docPath(sheet, "/pages/1?w="+w), nil); rec.Code != http.StatusBadRequest {
			t.Errorf("w=%q: %d", w, rec.Code)
		}
	}
}

func TestAPhotoGivenUpOnHasNoPictureAndIsNotDecoded(t *testing.T) {
	e := newDocsEnv(t)
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 1000, 600)), nil); err != nil {
		t.Fatal(err)
	}
	id := e.addFile(t, "image/jpeg", photo.Bytes())
	var sha string
	if err := e.D.DB.R.QueryRow(`SELECT sha256 FROM documents WHERE id = ?`, id).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Files.PutDerived(sha, pdf.SlowMark, nil); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/thumb", "/thumb?w=240"} {
		if rec := e.call(e.Alex, "GET", docPath(id, path), nil); rec.Code != http.StatusNoContent {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	for _, path := range []string{"/pages/1", "/pages/1?size=large", "/pages/1?w=800"} {
		if rec := e.call(e.Alex, "GET", docPath(id, path), nil); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

func TestASmallThumbDoesNotWaitForTheHeavySlot(t *testing.T) {
	e := newDocsEnv(t)
	e.D.Heavy = imaging.NewHeavy()
	id := e.addFile(t, "application/pdf", onePagePDF(200, 280))
	imageSize(t, e.call(e.Alex, "GET", docPath(id, "/thumb"), nil))
	var sha string
	if err := e.D.DB.R.QueryRow(`SELECT sha256 FROM documents WHERE id = ?`, id).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	// As a document filed before there were two has it.
	if err := e.D.Files.RemoveDerived(sha, pdf.SmallThumbVariant); err != nil {
		t.Fatal(err)
	}
	if !e.D.Heavy.TryAcquire() {
		t.Fatal("slot taken")
	}
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- e.call(e.Alex, "GET", docPath(id, "/thumb?w=240"), nil) }()
	select {
	case rec := <-answered:
		e.D.Heavy.Release()
		if w, _ := imageSize(t, rec); w != 240 {
			t.Errorf("width %d", w)
		}
	case <-time.After(5 * time.Second):
		e.D.Heavy.Release()
		<-answered
		t.Error("it waited for the slot")
	}
}

// Pictures kept from before notes were drawn lack them.
func TestAPagePictureKeptUnderAnEarlierNameIsNotShownAgain(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addFile(t, "application/pdf", onePagePDF(200, 280))
	var sha string
	if err := e.D.DB.R.QueryRow(`SELECT sha256 FROM documents WHERE id = ?`, id).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	old := []byte("an old picture")
	for _, variant := range []string{"", "view", "large", "w800"} {
		if err := e.D.Files.CachePage(sha, 1, variant, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, variant := range []string{"thumb", "thumb240"} {
		if err := e.D.Files.PutDerived(sha, variant, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/pages/1", "/pages/1?size=large", "/pages/1?w=800", "/thumb", "/thumb?w=240"} {
		if rec := e.call(e.Alex, "GET", docPath(id, path), nil); rec.Code != http.StatusOK || bytes.Equal(rec.Body.Bytes(), old) {
			t.Errorf("%s: %d, the old picture: %v", path, rec.Code, bytes.Equal(rec.Body.Bytes(), old))
		}
	}
	data, err := e.D.PageJPEG(context.Background(), authz.Principal{UserID: e.Alex, Perms: authz.View, Collections: []int64{e.AlexCol}}, id, 1)
	if err != nil || bytes.Equal(data, old) {
		t.Errorf("the plain page: %v", err)
	}
}
