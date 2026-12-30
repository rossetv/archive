package web

// Two scans of one paper: the answer to which of them to keep.

import (
	"errors"
	"net/http"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/store"
)

// answerCopy answers POST /api/copies/{id}/answer (perm edit and trash). A pair
// the caller may not answer is answered as one that does not exist.
func (d *Docs) answerCopy(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	var req api.CopyAnswerRequest
	if !docsDecode(w, r, &req) {
		return
	}
	out, err := d.Store.AnswerCopy(r.Context(), docsPrincipal(r), id, req.Answer)
	// Of the store's refusals, only those of a question that cannot be answered
	// now come with a sentence; a bad answer comes without.
	var refused interface{ Text() string }
	switch {
	case errors.Is(err, store.ErrInvalid) && errors.As(err, &refused):
		Error(w, http.StatusConflict, refused.Text())
	case errors.Is(err, store.ErrInvalid):
		Error(w, http.StatusBadRequest, `answer must be "new", "old" or "both"`)
	case err != nil:
		docsFail(w, err)
	default:
		JSON(w, http.StatusOK, out)
	}
}
