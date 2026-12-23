package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// pagesPDF has one blank page per entry, each the body of its page object.
func pagesPDF(boxes ...string) []byte {
	var kids, pages strings.Builder
	for i, b := range boxes {
		fmt.Fprintf(&kids, "%d 0 R ", 3+i)
		fmt.Fprintf(&pages, "%d 0 obj<</Type/Page/Parent 2 0 R%s>>endobj\n", 3+i, b)
	}
	return fmt.Appendf(nil, "%%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[%s]/Count %d>>endobj\n%strailer<</Root 1 0 R>>\n%%%%EOF\n", kids.String(), len(boxes), pages.String())
}

// sidewaysJPEG is 40 by 30 as stored and says it is to be turned a quarter.
func sidewaysJPEG(t *testing.T) []byte {
	t.Helper()
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, image.NewRGBA(image.Rect(0, 0, 40, 30)), nil); err != nil {
		t.Fatal(err)
	}
	exif := []byte("\xff\xe1\x00\x22Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	return slices.Concat(enc.Bytes()[:2], exif, enc.Bytes()[2:])
}

func sizesOf(t *testing.T, rec *httptest.ResponseRecorder) []api.PageSize {
	t.Helper()
	var out api.SizesResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("sizes: %d %s", rec.Code, rec.Body.String())
	}
	return out.Pages
}

func TestSizesGiveEveryPagesShapeAndHowMuchTextItHolds(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addFile(t, "application/pdf", pagesPDF("/MediaBox[0 0 500 1000]", "/MediaBox[0 0 500 1000]/Rotate 90", "/MediaBox[0 0 3 900]"))
	e.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 2, 'Zürich', 'layer')`, id)
	rec := e.call(e.Alex, "GET", docPath(id, "/sizes"), nil)
	// The third page is too thin to be believed.
	want := []api.PageSize{{W: 5000, H: 10000}, {W: 10000, H: 5000, Text: 6}, {}}
	if got := sizesOf(t, rec); !slices.Equal(got, want) {
		t.Errorf("sizes %+v, want %+v", got, want)
	}
}

func TestSizesOfASidewaysPhotoAreThoseOfItsPicture(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addFile(t, "image/jpeg", sidewaysJPEG(t))
	w, h := imageSize(t, e.call(e.Alex, "GET", docPath(id, "/pages/1"), nil))
	want := []api.PageSize{{W: 7500, H: 10000}}
	if got := sizesOf(t, e.call(e.Alex, "GET", docPath(id, "/sizes"), nil)); !slices.Equal(got, want) || w >= h {
		t.Errorf("sizes %+v, want %+v; picture %dx%d", got, want, w, h)
	}
}

func TestSizesAreAskedAgainAndChangeWithTheText(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addFile(t, "application/pdf", onePagePDF(200, 280))
	first := e.call(e.Alex, "GET", docPath(id, "/sizes"), nil)
	etag := first.Header().Get("ETag")
	if cc := first.Header().Get("Cache-Control"); cc != "private, no-cache" || etag == "" {
		t.Fatalf("cache %q, etag %q", cc, etag)
	}
	if again := e.call(e.Alex, "GET", docPath(id, "/sizes"), nil, "If-None-Match", etag); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Errorf("revalidation: %d %s", again.Code, again.Body.String())
	}
	if other := e.call(e.Sam, "GET", docPath(id, "/sizes"), nil, "If-None-Match", etag); other.Code != http.StatusNotFound {
		t.Errorf("another person's document: %d", other.Code)
	}
	e.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, 'read again', 'ai')`, id)
	if after := e.call(e.Alex, "GET", docPath(id, "/sizes"), nil, "If-None-Match", etag); after.Code != http.StatusOK {
		t.Errorf("after the text changed: %d", after.Code)
	}
}

func TestSizesAreRefusedAsThePagesAre(t *testing.T) {
	e := newDocsEnv(t)
	trashed := e.addFile(t, "application/pdf", onePagePDF(200, 280))
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, trashed)
	for name, id := range map[string]int64{
		"trashed":       trashed,
		"broken pdf":    e.addFile(t, "application/pdf", []byte("%PDF-1.4\nnot a pdf")),
		"broken photo":  e.addFile(t, "image/jpeg", []byte("\xff\xd8\xff\x00cut short")),
		"original gone": e.addDoc(t, e.Alex, e.AlexCol, "Gone", "application/pdf", strings.Repeat("cd", 32)),
		"no document":   1 << 40,
	} {
		for _, user := range []int64{e.Alex, e.Robin, e.Sam} {
			page := e.call(user, "GET", docPath(id, "/pages/1"), nil).Code
			if got := e.call(user, "GET", docPath(id, "/sizes"), nil).Code; got != page {
				t.Errorf("%s, user %d: sizes %d, page %d", name, user, got, page)
			}
		}
	}
}

func TestSizesAreKeptAndADamagedKeepIsWorkedOutAgain(t *testing.T) {
	e := newDocsEnv(t)
	data := onePagePDF(500, 1000)
	id := e.addFile(t, "application/pdf", data)
	sha, _, err := e.D.Files.Put(context.Background(), bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	want := []api.PageSize{{W: 5000, H: 10000}}
	get := func() []api.PageSize { return sizesOf(t, e.call(e.Alex, "GET", docPath(id, "/sizes"), nil)) }
	get()
	// With the original unreadable, only the kept sizes can answer.
	path, err := e.D.Files.Path(sha)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("no longer a pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := get(); !slices.Equal(got, want) {
		t.Errorf("kept sizes %+v", got)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, damaged := range []string{"", "[[1,", "[]", `[[0,7]]`, `[[20000,1]]`, `{"pages":1}`} {
		if err := e.D.Files.PutDerived(sha, docsSizesVariant, []byte(damaged)); err != nil {
			t.Fatal(err)
		}
		if got := get(); !slices.Equal(got, want) {
			t.Errorf("kept %q: sizes %+v", damaged, got)
		}
	}
}
