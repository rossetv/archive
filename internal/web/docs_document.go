package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/pipeline"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

func (d *Docs) document(r *Registry) {
	r.Handle("GET", "/api/documents/{id}", authz.View, d.get)
	r.Handle("GET", "/api/documents/{id}/kept", authz.View, d.kept)
	r.Handle("GET", "/api/documents/{id}/text", authz.View, d.text)
	r.Handle("GET", "/api/documents/{id}/pages/{n}", authz.View, d.pageImage)
	r.Handle("GET", "/api/documents/{id}/sizes", authz.View, d.pageSizes)
	r.Handle("GET", "/api/documents/{id}/matches", authz.View, d.pageMatches)
	r.Handle("GET", "/api/documents/{id}/review", authz.View, d.review)
	r.Handle("GET", "/api/documents/{id}/places", authz.View, d.places)
	r.Handle("GET", "/api/documents/{id}/download", authz.Download, d.download)
	r.Handle("GET", "/api/documents/{id}/thumb", authz.View, d.thumbImage)
	r.Handle("PATCH", "/api/documents/{id}", authz.Edit, d.edit)
	r.Handle("POST", "/api/documents/{id}/rerun", authz.Edit, d.rerun)
	r.Handle("POST", "/api/documents/{id}/no-date", authz.Edit, d.noDate)
	r.Handle("POST", "/api/documents/{id}/confirm", authz.Edit, d.confirm)
	r.Handle("POST", "/api/documents/{id}/unlock", authz.Edit, d.unlock)
	r.Handle("GET", "/api/unlocks/{try}", authz.Edit, d.unlockOutcome)
	r.Handle("POST", "/api/documents/{id}/trash", authz.Trash, d.trashOne)
	r.Handle("POST", "/api/documents/{id}/restore", authz.Restore, d.restoreOne)
	r.Handle("DELETE", "/api/documents/{id}", authz.EmptyTrash, d.deleteForever)
	r.Handle("POST", "/api/history/{hid}/undo", 0, d.undo)
	r.Handle("POST", "/api/copies/{id}/answer", authz.Edit|authz.Trash, d.answerCopy)
}

func docsNotFound(w http.ResponseWriter) { Error(w, http.StatusNotFound, "not found") }

func (d *Docs) get(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	doc, err := d.Store.Get(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, doc)
}

func (d *Docs) kept(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	out, err := d.Store.DroppedScan(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) text(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	page := 1
	if s := r.URL.Query().Get("page"); s != "" {
		var err error
		if page, err = strconv.Atoi(s); err != nil {
			Error(w, http.StatusBadRequest, "bad page")
			return
		}
	}
	out, err := d.Store.PageText(r.Context(), docsPrincipal(r), id, page)
	if err != nil {
		docsFail(w, err)
		return
	}
	if q := r.URL.Query().Get("q"); q != "" {
		text, ranges, err := search.PageRanges(r.Context(), d.DB.R, id, out.Page, q)
		if err != nil {
			docsFail(w, err)
			return
		}
		// The index holds the same text as the page; use its copy only when it matched.
		if len(ranges) > 0 {
			out.Text, out.Ranges = text, ranges
		}
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) edit(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	var req api.PatchRequest
	if !docsDecode(w, r, &req) {
		return
	}
	doc, err := d.Store.Edit(r.Context(), docsPrincipal(r), id, req)
	if errors.Is(err, store.ErrChanged) {
		now, gerr := d.Store.Get(r.Context(), docsPrincipal(r), id)
		if gerr != nil {
			docsFail(w, gerr)
			return
		}
		JSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "document": now})
		return
	}
	// A refused confirmation is written for the reader.
	if req.Confirm && errors.Is(err, store.ErrInvalid) {
		Error(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "))
		return
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, doc)
}

func (d *Docs) undo(w http.ResponseWriter, r *http.Request) {
	hid, ok := docsID(r, "hid")
	if !ok {
		docsNotFound(w)
		return
	}
	doc, err := d.Store.Undo(r.Context(), docsPrincipal(r), hid)
	if err != nil {
		docsFail(w, err)
		return
	}
	if doc.ID == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	JSON(w, http.StatusOK, doc)
}

func docsWhat(s string) bool { return s == "text" || s == "classify" || s == "retry" }

func (d *Docs) noDate(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	doc, err := d.Store.NoDate(r.Context(), docsPrincipal(r), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, doc)
}

func (d *Docs) confirm(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	doc, err := d.Store.Confirm(r.Context(), docsPrincipal(r), id)
	// Confirm's refusals are written for the reader.
	if errors.Is(err, store.ErrInvalid) {
		Error(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "))
		return
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, doc)
}

func (d *Docs) rerun(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	var req api.RerunRequest
	if !docsDecode(w, r, &req) {
		return
	}
	if !docsWhat(req.What) {
		Error(w, http.StatusBadRequest, `what must be "text", "classify" or "retry"`)
		return
	}
	p := docsPrincipal(r)
	doc, err := d.Store.Get(r.Context(), p, id)
	if err != nil {
		docsFail(w, err)
		return
	}
	if doc.InTrash {
		docsNotFound(w)
		return
	}
	if doc.Status == "processing" {
		Error(w, http.StatusConflict, "already being read")
		return
	}
	if err := d.Rerun.Rerun(r.Context(), p, id, req.What); err != nil {
		if errors.Is(err, pipeline.ErrBusy) {
			Error(w, http.StatusConflict, "This document is being processed; try again shortly.")
			return
		}
		docsFail(w, err)
		return
	}
	doc, err = d.Store.Get(r.Context(), p, id)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, doc)
}

func (d *Docs) trashOne(w http.ResponseWriter, r *http.Request) {
	d.move(w, r, d.Store.MoveToTrash)
}

func (d *Docs) restoreOne(w http.ResponseWriter, r *http.Request) {
	d.move(w, r, d.Store.Restore)
}

func (d *Docs) move(w http.ResponseWriter, r *http.Request, do func(context.Context, authz.Principal, int64) error) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	if err := do(r.Context(), docsPrincipal(r), id); err != nil {
		docsFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *Docs) deleteForever(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok {
		docsNotFound(w)
		return
	}
	p := docsPrincipal(r)
	// Scope and Trash are checked before the grant is spent, so a wrong id burns nothing.
	doc, err := d.Store.Get(r.Context(), p, id)
	if err != nil {
		docsFail(w, err)
		return
	}
	if !doc.InTrash {
		docsNotFound(w)
		return
	}
	if !d.consumeStepUp(w, r, p, passkey.ActionDeletePrefix+strconv.FormatInt(id, 10)) {
		return
	}
	if err := d.Store.DeleteForever(r.Context(), p, id, true); err != nil {
		docsFail(w, err)
		return
	}
	d.dropPictures()
	d.audit(r, seclog.DeletedForever, map[string]any{"document": id})
	w.WriteHeader(http.StatusNoContent)
}
