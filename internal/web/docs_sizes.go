package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf"
)

const (
	// docsSizesVariant names the kept shapes among a blob's derived files. Its
	// number goes up when what is kept changes.
	docsSizesVariant = "sizes1"
	// docsSizeSide is what the long side of a page's shape is given as.
	docsSizeSide = 10000
	// docsSizeRatio is the longest a side is believed to be, in short sides.
	docsSizeRatio = 100
)

// docsShape is the width and height of a page, 0 and 0 if they cannot be told.
type docsShape [2]int

func (d *Docs) pageSizes(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	sha, mime, err := d.Store.Blob(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	shapes, err := d.shapes(r.Context(), sha, mime)
	if err != nil {
		if d.fileMissing(w, id, sha, err) {
			return
		}
		if r.Context().Err() == nil {
			slog.Error("web: page sizes", "doc", id, "err", err)
			Error(w, http.StatusUnprocessableEntity, "the pages cannot be shown")
		}
		return
	}
	out := api.SizesResponse{Pages: make([]api.PageSize, len(shapes))}
	for i, s := range shapes {
		out.Pages[i] = api.PageSize{W: s[0], H: s[1]}
	}
	if err := d.countText(r.Context(), id, out.Pages); err != nil {
		docsFail(w, err)
		return
	}
	body, err := json.Marshal(out)
	if err != nil {
		docsFail(w, err)
		return
	}
	// Of the answer, not the file: the text changes when a document is read again.
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	if docsNotModified(w, r, etag) {
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", docsPageCache)
	h.Set("ETag", etag)
	_, _ = w.Write(append(body, '\n'))
}

// countText fills in how much text is held for each of pages.
func (d *Docs) countText(ctx context.Context, id int64, pages []api.PageSize) error {
	rows, err := d.DB.R.QueryContext(ctx, `SELECT page, length(text) FROM pages WHERE document_id = ?`, id)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var page, n int
		if err := rows.Scan(&page, &n); err != nil {
			return err
		}
		if page >= 1 && page <= len(pages) {
			pages[page-1].Text = n
		}
	}
	return rows.Err()
}

// shapes returns the shape of every page of the stored file, kept or worked out
// and then kept.
func (d *Docs) shapes(ctx context.Context, sha, mime string) ([]docsShape, error) {
	if kept, ok := d.keptShapes(sha); ok {
		return kept, nil
	}
	sizes, err := d.fileSizes(ctx, sha, mime)
	if err != nil {
		return nil, err
	}
	shapes := make([]docsShape, len(sizes))
	for i, s := range sizes {
		shapes[i] = docsShapeOf(s)
	}
	data, err := json.Marshal(shapes)
	if err == nil {
		err = d.Files.PutDerived(sha, docsSizesVariant, data)
	}
	if err != nil {
		slog.Warn("web: keep page sizes", "err", err)
	}
	return shapes, nil
}

// keptShapes reads what shapes kept, if it is whole.
func (d *Docs) keptShapes(sha string) ([]docsShape, bool) {
	f, err := d.Files.OpenDerived(sha, docsSizesVariant)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	var shapes []docsShape
	if err != nil || json.Unmarshal(data, &shapes) != nil || len(shapes) < 1 || len(shapes) > limits.MaxPages {
		return nil, false
	}
	for _, s := range shapes {
		if s != (docsShape{}) && (min(s[0], s[1]) < 1 || max(s[0], s[1]) != docsSizeSide) {
			return nil, false
		}
	}
	return shapes, true
}

// fileSizes reads the size of every page from the stored file: a PDF's pages,
// or the one picture of a photo, from its header.
func (d *Docs) fileSizes(ctx context.Context, sha, mime string) ([]pdf.Size, error) {
	path, err := d.Files.Path(sha)
	if err != nil {
		return nil, err
	}
	if mime == "application/pdf" {
		doc, err := d.PDF.Open(ctx, path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = doc.Close(ctx) }()
		return doc.PageSizes(ctx)
	}
	kind, ok := imaging.KindOfMIME(mime)
	if !ok {
		return nil, errors.Join(pdf.ErrInvalid, errors.New("unrenderable type "+mime))
	}
	w, h, err := imaging.Dimensions(ctx, d.Heavy, path, kind)
	if err != nil {
		return nil, err
	}
	return []pdf.Size{{W: float64(w), H: float64(h)}}, nil
}

func docsShapeOf(s pdf.Size) docsShape {
	long, short := max(s.W, s.H), min(s.W, s.H)
	// Written so that a NaN fails it too.
	if !(short > 0 && long <= docsSizeRatio*short) || math.IsInf(long, 0) {
		return docsShape{}
	}
	side := func(v float64) int { return int(math.Round(v / long * docsSizeSide)) }
	return docsShape{side(s.W), side(s.H)}
}
