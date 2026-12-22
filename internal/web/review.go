package web

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/rossetv/archive/internal/api"
)

// review answers what a person has to settle on a document that needs a look.
func (d *Docs) review(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	out, err := d.Store.Review(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	if err := d.boxes(r.Context(), id, out.Doubts); err != nil {
		slog.Warn("web: find values on the page", "doc", id, "err", err)
	}
	JSON(w, http.StatusOK, out)
}

// boxes marks where on its page each candidate stands. Only a PDF with a text
// layer says where its words are.
func (d *Docs) boxes(ctx context.Context, id int64, doubts []api.Doubt) error {
	var found []*api.Candidate
	for i := range doubts {
		if g := doubts[i].Guess; g != nil && g.Page > 0 {
			found = append(found, g)
		}
		for j := range doubts[i].Others {
			if c := &doubts[i].Others[j]; c.Page > 0 {
				found = append(found, c)
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	b, err := d.docsBlobOf(ctx, id)
	if err != nil || b.mime != "application/pdf" {
		return err
	}
	path, err := d.Files.Path(b.sha)
	if err != nil {
		return err
	}
	doc, err := d.PDF.Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { _ = doc.Close(ctx) }()
	for _, c := range found {
		x, y, w, h, ok, err := doc.Find(ctx, c.Page, c.Printed)
		if err != nil {
			return err
		}
		if ok {
			c.Box = &api.Box{X: x, Y: y, W: w, H: h}
		}
	}
	return nil
}
