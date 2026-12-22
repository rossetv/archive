package web

import (
	"net/http"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
)

func (d *Docs) trash(r *Registry) {
	// The perm is any of trash, restore or empty_trash, which the store checks.
	r.Handle("GET", "/api/trash", 0, d.trashList)
	r.Handle("POST", "/api/trash/empty", authz.EmptyTrash, d.trashEmpty)
}

func (d *Docs) trashList(w http.ResponseWriter, r *http.Request) {
	out, err := d.Store.Trash(r.Context(), docsPrincipal(r))
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) trashEmpty(w http.ResponseWriter, r *http.Request) {
	p := docsPrincipal(r)
	if !d.consumeStepUp(w, r, p, passkey.ActionEmptyTrash) {
		return
	}
	n, err := d.Store.EmptyTrash(r.Context(), p, true)
	if err != nil {
		docsFail(w, err)
		return
	}
	d.dropPictures()
	d.audit(r, seclog.TrashEmptied, map[string]any{"count": n})
	JSON(w, http.StatusOK, api.EmptyTrashResponse{Count: n})
}
