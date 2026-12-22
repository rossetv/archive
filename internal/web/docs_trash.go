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

// TrashSeenHeader marks a listing whose page hands the response's seen back
// itself. An older page does not, so for it the cookie carries the mark, which
// every tab shares: once two listings differ it stays unsure, and reloading the
// page, which brings the newer one, is the way on.
const (
	TrashSeenHeader = "X-Archive-Trash-Seen"
	trashSeenCookie = "__Host-archive-trash"
)

func (d *Docs) trash(r *Registry) {
	// The perm is any of trash, restore or empty_trash, which the store checks.
	r.Handle("GET", "/api/trash", 0, d.trashList)
	r.Handle("POST", "/api/trash/empty", authz.EmptyTrash, d.trashEmpty)
}

func (d *Docs) trashList(w http.ResponseWriter, r *http.Request) {
	p := docsPrincipal(r)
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
	if r.Header.Get(TrashSeenHeader) != "" {
		out.Seen = seen
	} else if len(out.Documents) > 0 {
		if c, err := r.Cookie(trashSeenCookie); err == nil && c.Value != seen {
			seen = "unsure"
		}
		http.SetCookie(w, &http.Cookie{Name: trashSeenCookie, Value: seen, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) trashEmpty(w http.ResponseWriter, r *http.Request) {
	p := docsPrincipal(r)
	var req api.EmptyTrashRequest
	if r.ContentLength != 0 && !docsDecode(w, r, &req) {
		return
	}
	if c, err := r.Cookie(trashSeenCookie); req.Seen == "" && err == nil {
		req.Seen = c.Value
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
	d.audit(r, seclog.TrashEmptied, map[string]any{"count": n})
	JSON(w, http.StatusOK, api.EmptyTrashResponse{Count: n})
}
