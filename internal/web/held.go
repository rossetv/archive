package web

import (
	"net/http"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/seclog"
)

// heldAllow files a held message as the chosen user and adds its sender to the
// allow-list for that user.
func (d *Docs) heldAllow(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Mail == nil {
		docsNotFound(w)
		return
	}
	var req api.AllowHeldRequest
	if !docsDecode(w, r, &req) {
		return
	}
	if req.UserID < 1 {
		Error(w, http.StatusBadRequest, "user_id is required")
		return
	}
	if _, err := d.Mail.AllowHeld(r.Context(), id, req.UserID); err != nil {
		docsFail(w, err)
		return
	}
	d.audit(r, seclog.HeldAccepted, map[string]any{"held": id, "for_user": req.UserID, "allowed_sender": true})
	w.WriteHeader(http.StatusNoContent)
}
