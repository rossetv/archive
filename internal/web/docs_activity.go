package web

import (
	"net/http"
	"strconv"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/seclog"
)

func (d *Docs) activity(r *Registry) {
	r.Handle("GET", "/api/activity", authz.View, d.activityGet)
	r.Handle("POST", "/api/changes/{batch}/undo", authz.ManageSettings, d.changeUndo)
	r.Handle("POST", "/api/held/{id}/accept", authz.ManageSettings, d.heldAccept)
	r.Handle("POST", "/api/held/{id}/drop", authz.ManageSettings, d.heldDrop)
	r.Handle("POST", "/api/held/{id}/allow", authz.ManageSettings, d.heldAllow)
	r.Handle("POST", "/api/held/{id}/undrop", authz.ManageSettings, d.heldUndrop)
	r.Handle("GET", "/api/held/{id}/text", authz.ManageSettings, d.heldText)
	r.Handle("GET", "/api/held/{id}/files", authz.ManageSettings, d.heldFiles)
	r.Handle("GET", "/api/held/{id}/files/{n}/preview", authz.ManageSettings, d.heldPreview)
}

func (d *Docs) activityGet(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), docsPrincipal(r)
	arr, err := d.Store.Arrivals(ctx, p)
	if err != nil {
		docsFail(w, err)
		return
	}
	processing, _, err := d.Store.ArrivalCounts(ctx, p)
	if err != nil {
		docsFail(w, err)
		return
	}
	waiting, err := d.Store.Waiting(ctx, p)
	if err != nil {
		docsFail(w, err)
		return
	}
	recent, err := d.Store.List(ctx, p, query.Filter{Which: authz.Live, Statuses: []string{"ready"}}, query.SortAdded, "", docsRecentCount)
	if err != nil {
		docsFail(w, err)
		return
	}
	out := api.ActivityResponse{Processing: arr.Processing, NeedsLook: arr.NeedsLook, ProcessingTotal: processing, NeedsLookTotal: waiting.Total, NeedsLookCauses: waiting.Causes, RetryIDs: waiting.Retry, Recent: recent.Documents, Held: []api.HeldMail{}, Warnings: []api.HealthPart{}}
	if out.RulesNeed, err = rulesNeeding(ctx, d.DB, p); err != nil {
		docsFail(w, err)
		return
	}
	// Held mail is in no collection yet: it is for those who may decide on it.
	if d.Mail != nil && p.Admin() && seesEverything(p) {
		held, err := d.Mail.ListHeld(ctx)
		if err != nil {
			docsFail(w, err)
			return
		}
		for _, h := range held {
			out.Held = append(out.Held, api.HeldMail{ID: h.ID, From: h.From, Subject: h.Subject, Files: h.Files, ReceivedAt: h.ReceivedAt.UTC().Format("2006-01-02T15:04:05Z07:00"), Reason: h.Reason, CanAllow: h.CanAllow, Filed: h.Filed})
		}
	}
	if d.Warnings != nil {
		if ws := d.Warnings(ctx, p); ws != nil {
			out.Warnings = ws
		}
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("claude"))
	editsPage, _ := strconv.Atoi(r.URL.Query().Get("edits"))
	changed, edits, err := d.claudeChanged(ctx, p, page, editsPage)
	if err != nil {
		docsFail(w, err)
		return
	}
	peoplePage, _ := strconv.Atoi(r.URL.Query().Get("people"))
	if out.People, err = d.peopleChanged(ctx, p, peoplePage); err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, struct {
		api.ActivityResponse
		Claude      *claudeChanges `json:"claude,omitempty"`
		ClaudeEdits *claudeChanges `json:"claude_edits,omitempty"`
	}{out, changed, edits})
}

// mayDecideHeld answers for a person who may not decide where held mail goes.
func mayDecideHeld(w http.ResponseWriter, r *http.Request) bool {
	p := docsPrincipal(r)
	if seesEverything(p) {
		return true
	}
	refusal := sightRefusal(p, errNeedsAllCollections)
	Error(w, refusal.status, refusal.msg)
	return false
}

func (d *Docs) heldAccept(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Mail == nil {
		docsNotFound(w)
		return
	}
	if !mayDecideHeld(w, r) {
		return
	}
	var req api.AcceptHeldRequest
	if !docsDecode(w, r, &req) {
		return
	}
	if req.UserID < 1 {
		Error(w, http.StatusBadRequest, "user_id is required")
		return
	}
	n, kept, err := d.Mail.AcceptHeld(r.Context(), id, req.UserID)
	if err != nil {
		heldFail(w, err)
		return
	}
	d.audit(r, seclog.HeldAccepted, map[string]any{"held": id, "for_user": req.UserID, "kept": n == 0})
	JSON(w, http.StatusOK, api.AcceptHeldResponse{DocumentsFiled: n, Kept: kept})
}

func (d *Docs) heldDrop(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Mail == nil {
		docsNotFound(w)
		return
	}
	if !mayDecideHeld(w, r) {
		return
	}
	if err := d.Mail.DropHeld(r.Context(), id, docsPrincipal(r).UserID); err != nil {
		docsFail(w, err)
		return
	}
	d.audit(r, seclog.HeldDropped, map[string]any{"held": id})
	JSON(w, http.StatusOK, api.DropHeldResponse{Undo: true})
}
