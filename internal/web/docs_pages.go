package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/authz"

	"github.com/rossetv/archive/internal/imaging"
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

var docsPhotoKinds = map[string]imaging.Kind{"image/jpeg": imaging.JPEG, "image/png": imaging.PNG, "image/heic": imaging.HEIC}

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
	// A stored copy is checked here every time, so it is never shown to someone who may not see the page.
	etag := `"` + b.sha + "-" + strconv.Itoa(n) + `"`
	h := w.Header()
	if strings.Contains(r.Header.Get("If-None-Match"), etag) {
		h.Set("Cache-Control", docsPageCache)
		h.Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data, err := d.pageData(r.Context(), b, n)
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
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", docsPageCache)
	h.Set("ETag", etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// PageJPEG returns page n of a document p may see, as a JPEG.
func (d *Docs) PageJPEG(ctx context.Context, p authz.Principal, id int64, n int) ([]byte, error) {
	b, err := d.pageBlob(ctx, p, id, n)
	if err != nil {
		return nil, err
	}
	return d.pageData(ctx, b, n)
}

// pageBlob checks that p may see page n of document id and returns its stored file.
func (d *Docs) pageBlob(ctx context.Context, p authz.Principal, id int64, n int) (docsBlob, error) {
	doc, err := d.Store.Get(ctx, p, id)
	if err != nil {
		return docsBlob{}, err
	}
	if n < 1 || n > max(doc.Pages, 1) {
		return docsBlob{}, store.ErrNotFound
	}
	return d.docsBlobOf(ctx, id)
}

// pageData returns page n of the stored file as a JPEG, from the cache or rendered into it.
func (d *Docs) pageData(ctx context.Context, b docsBlob, n int) ([]byte, error) {
	if f, err := d.Files.OpenCachedPage(b.sha, n); err == nil {
		defer func() { _ = f.Close() }()
		return io.ReadAll(f)
	}
	if f, err := d.Files.Open(b.sha); err == nil {
		_ = f.Close()
	} else if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	data, err := d.render(ctx, b, n)
	if err != nil {
		return nil, err
	}
	if err := d.Files.CachePage(b.sha, n, data); err != nil {
		slog.Warn("web: cache page", "err", err)
	}
	return data, nil
}

// render draws page n of the stored file as a JPEG. PDF pages and photos each
// wait for the shared heavy-decode slot.
func (d *Docs) render(ctx context.Context, b docsBlob, n int) ([]byte, error) {
	path, err := d.Files.Path(b.sha)
	if err != nil {
		return nil, err
	}
	return d.renderFile(ctx, path, b.mime, n)
}

func (d *Docs) renderFile(ctx context.Context, path, mime string, n int) ([]byte, error) {
	if mime == "application/pdf" {
		doc, err := d.PDF.Open(ctx, path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = doc.Close(ctx) }()
		data, _, _, err := doc.RenderPage(ctx, n)
		return data, err
	}
	kind, ok := docsPhotoKinds[mime]
	if !ok {
		return nil, errors.Join(pdf.ErrInvalid, errors.New("unrenderable type "+mime))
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
