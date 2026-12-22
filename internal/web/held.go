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
	if !mayDecideHeld(w, r) {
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
	allowed, err := d.Mail.AllowHeld(r.Context(), id, req.UserID)
	if err != nil {
		docsFail(w, err)
		return
	}
	for _, held := range allowed.Released {
		d.audit(r, seclog.HeldAccepted, map[string]any{"held": held, "for_user": req.UserID, "allowed_sender": true})
	}
	JSON(w, http.StatusOK, api.AllowHeldResponse{MailsFiled: len(allowed.Released), DocumentsFiled: allowed.Documents, HeldUnverified: allowed.Unverified})
}
