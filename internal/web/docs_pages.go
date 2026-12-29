package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/authz"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/store"
)

// docsPageCache makes the browser ask again before showing a page it kept.
const docsPageCache = "private, no-cache"

// blob is where a document's original is stored.
type docsBlob struct{ sha, mime string }

// blobOf reads the stored file of a document the caller was already shown.
func (d *Docs) docsBlobOf(ctx context.Context, id int64) (docsBlob, error) {
	var b docsBlob
	err := d.DB.R.QueryRowContext(ctx, `SELECT sha256, mime FROM documents WHERE id = ?`, id).Scan(&b.sha, &b.mime)
	return b, err
}

// The page cache keeps the plain render, which Claude is given, apart from
// those the screen is shown. A name changes when a page comes to be drawn
// differently: a kept picture, in a browser too, is known by it.
const (
	docsPlainVariant = "plainnotes"
	docsViewVariant  = "viewnotes"
	docsLargeVariant = "largenotes"
	// docsWidthVariant is followed by the width.
	docsWidthVariant = "widenotes"
)

// docsPageWidths are the widths a page is drawn at when asked: a few, so that
// the kept pictures of one page stay few.
var docsPageWidths = []string{"480", "800", "1200", "1600", "2400"}

func (d *Docs) pageImage(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	n, err := strconv.Atoi(r.PathValue("n"))
	if !ok || err != nil {
		docsNotFound(w)
		return
	}
	b, err := d.pageBlob(r.Context(), docsPrincipal(r), id, n)
	if err != nil {
		docsFail(w, err)
		return
	}
	variant := docsViewVariant
	q := r.URL.Query()
	if q.Get("size") == "large" {
		variant = docsLargeVariant
	}
	if q.Has("w") {
		if !slices.Contains(docsPageWidths, q.Get("w")) {
			Error(w, http.StatusBadRequest, "w must be one of "+strings.Join(docsPageWidths, ", "))
			return
		}
		variant = docsWidthVariant + q.Get("w")
	}
	// A stored copy is checked here every time, so it is never shown to someone who may not see the page.
	etag := `"` + b.sha + "-" + strconv.Itoa(n) + "-" + variant + `"`
	if docsNotModified(w, r, etag) {
		return
	}
	data, err := d.pageData(r.Context(), b, n, variant)
	if err != nil {
		if d.fileMissing(w, id, b.sha, err) {
			return
		}
		if r.Context().Err() == nil {
			slog.Error("web: render page", "doc", id, "page", n, "err", err)
			Error(w, http.StatusUnprocessableEntity, "this page cannot be shown")
		}
		return
	}
	docsJPEG(w, r, etag, data)
}

func docsNotModified(w http.ResponseWriter, r *http.Request, etag string) bool {
	if !strings.Contains(r.Header.Get("If-None-Match"), etag) {
		return false
	}
	w.Header().Set("Cache-Control", docsPageCache)
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusNotModified)
	return true
}

func docsJPEG(w http.ResponseWriter, r *http.Request, etag string, data []byte) {
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", docsPageCache)
	h.Set("ETag", etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// thumbImage answers with the 480 px picture of the first page, or with w=240
// the 240 px one, made now for a document filed without it, and with 204 when
// its file cannot give one.
func (d *Docs) thumbImage(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	variant := pdf.ThumbVariant
	if q := r.URL.Query(); q.Has("w") {
		if q.Get("w") != strconv.Itoa(pdf.SmallThumbWidth) {
			Error(w, http.StatusBadRequest, "w must be 240, or left out")
			return
		}
		variant = pdf.SmallThumbVariant
	}
	sha, mime, err := d.Store.Blob(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	etag := `"` + sha + `-` + variant + `"`
	if docsNotModified(w, r, etag) {
		return
	}
	pdf.SaveThumbnail(r.Context(), d.PDF, d.Heavy, d.Files, sha, mime)
	// A document from before there were two has only the larger.
	if variant == pdf.SmallThumbVariant {
		pdf.SaveSmallThumbnail(r.Context(), d.Files, sha)
	}
	var data []byte
	f, err := d.Files.OpenDerived(sha, variant)
	if err == nil {
		data, err = io.ReadAll(f)
		_ = f.Close()
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		docsFail(w, err)
		return
	}
	if len(data) == 0 {
		w.Header().Set("Cache-Control", docsPageCache)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	docsJPEG(w, r, etag, data)
}

// PageJPEG returns page n of a document p may see, as a JPEG.
func (d *Docs) PageJPEG(ctx context.Context, p authz.Principal, id int64, n int) ([]byte, error) {
	b, err := d.pageBlob(ctx, p, id, n)
	if err != nil {
		return nil, err
	}
	return d.pageData(ctx, b, n, docsPlainVariant)
}

// pageBlob checks that p may see page n of document id and returns its stored file.
func (d *Docs) pageBlob(ctx context.Context, p authz.Principal, id int64, n int) (docsBlob, error) {
	// Not Store.Get: its history is too much to read for every picture.
	sha, mime, err := d.Store.Blob(ctx, p, id)
	if err != nil {
		return docsBlob{}, err
	}
	var pages int
	if err := d.DB.R.QueryRowContext(ctx, `SELECT pages FROM documents WHERE id = ?`, id).Scan(&pages); err != nil {
		return docsBlob{}, err
	}
	if n < 1 || n > max(pages, 1) {
		return docsBlob{}, store.ErrNotFound
	}
	return docsBlob{sha, mime}, nil
}

// dropPictures takes the page pictures of what was just deleted for good. The nightly run takes any it misses.
func (d *Docs) dropPictures() {
	if err := d.Files.DropPictures(); err != nil {
		slog.Warn("web: drop page pictures", "err", err)
	}
}

// pageData returns page n of the stored file as a JPEG, from the cache or rendered into it.
func (d *Docs) pageData(ctx context.Context, b docsBlob, n int, variant string) ([]byte, error) {
	if f, err := d.Files.OpenCachedPage(b.sha, n, variant); err == nil {
		defer func() { _ = f.Close() }()
		return io.ReadAll(f)
	}
	if f, err := d.Files.Open(b.sha); err == nil {
		_ = f.Close()
	} else if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	data, err := d.render(ctx, b, n, variant)
	if err != nil {
		return nil, err
	}
	if err := d.Files.CachePage(b.sha, n, variant, data); err != nil {
		slog.Warn("web: cache page", "err", err)
	}
	return data, nil
}

// render draws page n of the stored file as a JPEG. PDF pages and photos each
// wait for the shared heavy-decode slot.
func (d *Docs) render(ctx context.Context, b docsBlob, n int, variant string) ([]byte, error) {
	path, err := d.Files.Path(b.sha)
	if err != nil {
		return nil, err
	}
	if pdf.GivenUp(d.Files, b.sha) {
		return nil, imaging.ErrTooSlow
	}
	return d.renderFile(ctx, path, b.mime, n, variant)
}

func (d *Docs) renderFile(ctx context.Context, path, mime string, n int, variant string) ([]byte, error) {
	if mime == "application/pdf" {
		doc, err := d.PDF.Open(ctx, path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = doc.Close(ctx) }()
		if width, ok := docsWidthOf(variant); ok {
			return doc.ViewPageAt(ctx, n, width)
		}
		if variant != docsPlainVariant {
			return doc.ViewPage(ctx, n, variant == docsLargeVariant)
		}
		data, _, _, err := doc.RenderPage(ctx, n)
		return data, err
	}
	kind, ok := imaging.KindOfMIME(mime)
	if !ok {
		return nil, errors.Join(pdf.ErrInvalid, errors.New("unrenderable type "+mime))
	}
	if width, ok := docsWidthOf(variant); ok {
		return imaging.WidthJPEG(ctx, d.Heavy, path, kind, width)
	}
	if variant != docsPlainVariant {
		return imaging.ViewJPEG(ctx, d.Heavy, path, kind, variant == docsLargeVariant)
	}
	data, _, _, err := imaging.ToJPEG(ctx, d.Heavy, path, kind)
	return data, err
}

// docsWidthOf is the width a variant of the page cache was asked at, if it was.
func docsWidthOf(variant string) (int, bool) {
	asked, ok := strings.CutPrefix(variant, docsWidthVariant)
	width, err := strconv.Atoi(asked)
	return width, ok && err == nil
}

func (d *Docs) download(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	doc, err := d.Store.Get(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	if doc.InTrash {
		docsNotFound(w)
		return
	}
	b, err := d.docsBlobOf(r.Context(), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	f, err := d.Files.Open(b.sha)
	if err != nil {
		if d.fileMissing(w, id, b.sha, err) {
			return
		}
		docsFail(w, err)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Disposition", docsAttachment(ingest.DownloadName(doc.File.Name, b.mime)))
	w.Header().Set("Content-Type", b.mime)
	http.ServeContent(w, r, "", time.Time{}, f)
}

// fileMissing answers 404 and logs when the stored original is gone, and
// reports whether it did.
func (d *Docs) fileMissing(w http.ResponseWriter, id int64, sha string, err error) bool {
	if !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	slog.Error("web: original file is missing; it may be in orphans/ if a newer snapshot was restored", "doc", id, "sha", sha)
	Error(w, http.StatusNotFound, "the file for this document is missing")
	return true
}
