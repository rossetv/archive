package web

import (
	"errors"
	"net/http"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

func (d *Docs) trash(r *Registry) {
	// The perm is any of trash, restore or empty_trash, which the store checks.
	r.Handle("GET", "/api/trash", 0, d.trashList)
	r.Handle("POST", "/api/trash/empty", authz.EmptyTrash, d.trashEmpty)
}

func (d *Docs) trashList(w http.ResponseWriter, r *http.Request) {
	p := docsPrincipal(r)
	if !p.Has(authz.View) {
		Error(w, http.StatusForbidden, "your groups do not let you view files, so the Trash cannot be shown")
		return
	}
	seen, err := d.Store.TrashMark(r.Context(), p)
	if err != nil {
		docsFail(w, err)
		return
	}
	out, err := d.Store.Trash(r.Context(), p)
	if err != nil {
		docsFail(w, err)
		return
	}
	out.Seen = seen
	JSON(w, http.StatusOK, out)
}

func (d *Docs) trashEmpty(w http.ResponseWriter, r *http.Request) {
	p := docsPrincipal(r)
	if !p.Has(authz.View) {
		Error(w, http.StatusForbidden, "your groups do not let you view files, so the Trash cannot be emptied")
		return
	}
	var req api.EmptyTrashRequest
	if r.ContentLength != 0 && !docsDecode(w, r, &req) {
		return
	}
	if !d.consumeStepUp(w, r, p, passkey.ActionEmptyTrash) {
		return
	}
	n, err := d.Store.EmptyTrash(r.Context(), p, req.Seen, true)
	var changed *store.TrashChangedError
	if errors.As(err, &changed) {
		JSON(w, http.StatusConflict, map[string]any{"error": changed.Error(), "stale": true})
		return
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	d.dropPictures()
	d.audit(r, seclog.TrashEmptied, map[string]any{"count": n})
	JSON(w, http.StatusOK, api.EmptyTrashResponse{Count: n})
}
