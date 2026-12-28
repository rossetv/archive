package web

import (
	"net/http"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/search"
)

func (d *Docs) pageMatches(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	// Only for its permission check: the search package does none.
	if _, _, err := d.Store.Blob(r.Context(), docsPrincipal(r), id); err != nil {
		docsFail(w, err)
		return
	}
	pages, err := search.MatchingPages(r.Context(), d.DB.R, id, r.URL.Query().Get("q"))
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.MatchesResponse{Pages: pages})
}
