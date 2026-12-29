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
	if d.Clearer != nil {
		d.Clearer(r.Context(), docsPrincipal(r), out.Doubts)
	}
	JSON(w, http.StatusOK, out)
}

// places answers where on its pages the document's IDs are printed.
func (d *Docs) places(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	found, err := d.Store.Places(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	var wanted []printed
	boxes := make([]*api.Box, len(found))
	for i, p := range found {
		if p.Page > 0 {
			wanted = append(wanted, printed{p.Page, p.Printed, &boxes[i]})
		}
	}
	if err := d.find(r.Context(), id, wanted); err != nil {
		slog.Warn("web: find values on the page", "doc", id, "err", err)
	}
	out := api.PlacesResponse{Places: []api.Place{}}
	for i, p := range found {
		if boxes[i] != nil {
			out.Places = append(out.Places, api.Place{Key: p.Key, Page: p.Page, Box: *boxes[i]})
		}
	}
	JSON(w, http.StatusOK, out)
}

// boxes marks where on its page each candidate stands.
func (d *Docs) boxes(ctx context.Context, id int64, doubts []api.Doubt) error {
	var wanted []printed
	for i := range doubts {
		for _, c := range doubts[i].Candidates() {
			if c.Page > 0 {
				wanted = append(wanted, printed{c.Page, c.Printed, &c.Box})
			}
		}
	}
	err := d.find(ctx, id, wanted)
	for i := range doubts {
		for _, c := range doubts[i].Candidates() {
			// A scan may carry words of its own, which place the value after all.
			if c.Box != nil {
				c.Place = ""
			}
		}
	}
	return err
}

// printed is a text to find on a page; box is set where it stands.
type printed struct {
	page int
	text string
	box  **api.Box
}

// find looks up where each of wanted stands. Only a PDF with a text layer says
// where its words are.
func (d *Docs) find(ctx context.Context, id int64, wanted []printed) error {
	if len(wanted) == 0 {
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
	for _, c := range wanted {
		x, y, w, h, ok, err := doc.Find(ctx, c.page, c.text)
		if err != nil {
			return err
		}
		if ok {
			*c.box = &api.Box{X: x, Y: y, W: w, H: h}
		}
	}
	return nil
}
