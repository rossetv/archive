package web

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pipeline"
	"github.com/rossetv/archive/internal/store"
)

func (d *Docs) bulk(r *Registry) {
	r.Handle("POST", "/api/bulk", 0, d.bulkDo)
	r.Handle("POST", "/api/bulk/{batch}/undo", 0, d.bulkUndo)
}

func (d *Docs) bulkDo(w http.ResponseWriter, r *http.Request) {
	var req api.BulkRequest
	if !docsDecode(w, r, &req) {
		return
	}
	if req.Op == "set_person" {
		Error(w, http.StatusBadRequest, "set_person is no longer accepted: use add_people or remove_people")
		return
	}
	p := docsPrincipal(r)
	var out api.BulkResponse
	var err error
	if req.Op == "rerun" {
		out, err = d.bulkRerun(r, p, req)
	} else {
		out, err = d.Store.Bulk(r.Context(), p, req, limits.WebBulkCap)
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// The page puts "N are" before it.
const whyBusy = "being read already"

// bulkRerun starts each visible, idle, live document over. It has no batch to
// undo, which the response says. Documents p may see but that are busy or in the
// Trash are listed as skipped; the others are passed over without a word.
func (d *Docs) bulkRerun(r *http.Request, p authz.Principal, req api.BulkRequest) (api.BulkResponse, error) {
	if !p.Has(authz.Edit) {
		return api.BulkResponse{}, store.ErrForbidden
	}
	if !docsWhat(req.What) {
		return api.BulkResponse{}, errors.Join(store.ErrInvalid, errors.New(`what must be "text", "classify" or "retry"`))
	}
	if len(req.IDs) == 0 || len(req.IDs) > limits.WebBulkCap {
		return api.BulkResponse{}, errors.Join(store.ErrInvalid, errors.New("bad number of ids"))
	}
	notUndoable := false
	out := api.BulkResponse{Undoable: &notUndoable}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(req.IDs))) {
		doc, err := d.Store.Get(r.Context(), p, id)
		skip := func(why string) { out.Skipped = append(out.Skipped, api.SkippedDocument{ID: id, Why: why}) }
		if err == nil && doc.InTrash {
			skip("in Trash")
			continue
		}
		if err == nil && doc.Status == "processing" {
			skip(whyBusy)
			continue
		}
		if err == nil {
			err = d.Rerun.Rerun(r.Context(), p, id, req.What)
		}
		if errors.Is(err, pipeline.ErrBusy) {
			skip(whyBusy)
			continue
		}
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrInvalid) {
			continue
		}
		if err != nil {
			return out, err
		}
		out.Count++
	}
	return out, nil
}

func (d *Docs) bulkUndo(w http.ResponseWriter, r *http.Request) {
	var except []int64
	for _, v := range r.URL.Query()["except"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			Error(w, http.StatusBadRequest, "bad except")
			return
		}
		except = append(except, id)
	}
	out, left, err := d.Store.UndoBatchSkips(r.Context(), docsPrincipal(r), r.PathValue("batch"), except...)
	if err != nil {
		docsFail(w, err)
		return
	}
	for _, l := range left {
		out.Skipped = append(out.Skipped, api.SkippedDocument{ID: l.ID, Why: l.Why})
	}
	JSON(w, http.StatusOK, out)
}
