package web

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/pdf"
)

// pageMaxAge lets the browser keep a rendered page for an hour.
const docsPageMaxAge = "private, max-age=3600"

// blob is where a document's original is stored.
type docsBlob struct{ sha, mime string }

// blobOf reads the stored file of a document the caller was already shown.
func (d *Docs) docsBlobOf(r *http.Request, id int64) (docsBlob, error) {
	var b docsBlob
	err := d.DB.R.QueryRowContext(r.Context(), `SELECT sha256, mime FROM documents WHERE id = ?`, id).Scan(&b.sha, &b.mime)
	return b, err
}

var docsPhotoKinds = map[string]imaging.Kind{"image/jpeg": imaging.JPEG, "image/png": imaging.PNG, "image/heic": imaging.HEIC}

func (d *Docs) pageImage(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	n, err := strconv.Atoi(r.PathValue("n"))
	if !ok || err != nil || n < 1 {
		docsNotFound(w)
		return
	}
	doc, err := d.Store.Get(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	if doc.InTrash || n > max(doc.Pages, 1) {
		docsNotFound(w)
		return
	}
	b, err := d.docsBlobOf(r, id)
	if err != nil {
		docsFail(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", docsPageMaxAge)
	h.Set("ETag", `"`+b.sha+"-"+strconv.Itoa(n)+`"`)
	if f, err := d.Files.OpenCachedPage(b.sha, n); err == nil {
		defer func() { _ = f.Close() }()
		http.ServeContent(w, r, "", time.Time{}, f)
		return
	}
	if f, err := d.Files.Open(b.sha); err != nil {
		if d.fileMissing(w, id, b.sha, err) {
			return
		}
	} else {
		_ = f.Close()
	}
	data, err := d.render(r, b, n)
	if err != nil {
		if r.Context().Err() == nil {
			slog.Error("web: render page", "doc", id, "page", n, "err", err)
			Error(w, http.StatusUnprocessableEntity, "this page cannot be shown")
		}
		return
	}
	if err := d.Files.CachePage(b.sha, n, data); err != nil {
		slog.Warn("web: cache page", "err", err)
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// render draws page n of the stored file as a JPEG. PDF pages and photos each
// wait for the shared heavy-decode slot.
func (d *Docs) render(r *http.Request, b docsBlob, n int) ([]byte, error) {
	path, err := d.Files.Path(b.sha)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	if b.mime == "application/pdf" {
		doc, err := d.PDF.Open(ctx, path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = doc.Close(ctx) }()
		data, _, _, err := doc.RenderPage(ctx, n)
		return data, err
	}
	kind, ok := docsPhotoKinds[b.mime]
	if !ok {
		return nil, errors.Join(pdf.ErrInvalid, errors.New("unrenderable type "+b.mime))
	}
	data, _, _, err := imaging.ToJPEG(ctx, d.Heavy, path, kind)
	return data, err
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
	b, err := d.docsBlobOf(r, id)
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
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": doc.File.Name})
	if disp == "" {
		disp = "attachment"
	}
	w.Header().Set("Content-Disposition", disp)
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
