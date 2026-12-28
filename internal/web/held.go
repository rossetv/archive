package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/mail"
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
		heldFail(w, err)
		return
	}
	// The chosen message is logged even when it stays held: its sender is allowed.
	decided := allowed.Released
	if !slices.Contains(decided, id) {
		decided = append([]int64{id}, decided...)
	}
	for _, held := range decided {
		d.audit(r, seclog.HeldAccepted, map[string]any{"held": held, "for_user": req.UserID, "allowed_sender": true,
			"kept": !slices.Contains(allowed.Released, held)})
	}
	JSON(w, http.StatusOK, api.AllowHeldResponse{MailsFiled: allowed.Mails, DocumentsFiled: allowed.Documents, HeldUnverified: allowed.Unverified, HeldKept: allowed.Kept})
}

// heldFail answers for filing held mail, where a refusal to add is about the
// chosen person and not the caller.
func heldFail(w http.ResponseWriter, err error) {
	if errors.Is(err, ingest.ErrForbidden) {
		Error(w, http.StatusForbidden, "this person may not add documents, so choose someone else")
		return
	}
	docsFail(w, err)
}

// heldUndrop brings a dropped message back to the held list.
func (d *Docs) heldUndrop(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Mail == nil {
		docsNotFound(w)
		return
	}
	if !mayDecideHeld(w, r) {
		return
	}
	if err := d.Mail.UndropHeld(r.Context(), id); err != nil {
		docsFail(w, err)
		return
	}
	d.audit(r, seclog.HeldRestored, map[string]any{"held": id})
	w.WriteHeader(http.StatusNoContent)
}

// heldText sends the words of a held message, which are a stranger's, as text.
func (d *Docs) heldText(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Mail == nil {
		docsNotFound(w)
		return
	}
	if !mayDecideHeld(w, r) {
		return
	}
	text, cut, err := d.heldWords(r.Context(), id)
	if errors.Is(err, mail.ErrUnreadable) {
		Error(w, http.StatusUnprocessableEntity, "the words of this email cannot be read")
		return
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	JSON(w, http.StatusOK, api.HeldTextResponse{Text: text, Cut: cut})
}

// heldWords takes the heavy slot: reading a large message's words takes memory.
func (d *Docs) heldWords(ctx context.Context, id int64) (string, bool, error) {
	if err := d.Heavy.Acquire(ctx); err != nil {
		return "", false, err
	}
	defer d.Heavy.Release()
	return d.Mail.HeldText(ctx, id)
}

func (d *Docs) heldFiles(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	if !ok || d.Mail == nil {
		docsNotFound(w)
		return
	}
	if !mayDecideHeld(w, r) {
		return
	}
	files, err := d.Mail.HeldFiles(r.Context(), id)
	if err != nil {
		docsFail(w, err)
		return
	}
	out := api.HeldFilesResponse{Files: make([]api.HeldFile, len(files))}
	for i, f := range files {
		out.Files[i] = api.HeldFile(f)
	}
	JSON(w, http.StatusOK, out)
}

// heldPreview draws the first page of a held attachment. The file is a
// stranger's: only the picture drawn from it is ever sent.
func (d *Docs) heldPreview(w http.ResponseWriter, r *http.Request) {
	id, ok := docsID(r, "id")
	n, err := strconv.Atoi(r.PathValue("n"))
	if !ok || err != nil || n < 0 || d.Mail == nil {
		docsNotFound(w)
		return
	}
	if !mayDecideHeld(w, r) {
		return
	}
	path, mime, err := d.heldToDisk(r.Context(), id, n)
	if errors.Is(err, errNoPreview) {
		Error(w, http.StatusUnsupportedMediaType, "this file cannot be previewed")
		return
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	defer func() { _ = os.Remove(path) }()
	data, err := d.renderFile(r.Context(), path, mime, 1, docsViewVariant)
	if err != nil {
		if r.Context().Err() == nil {
			slog.Warn("web: preview held attachment", "held", id, "err", err)
			Error(w, http.StatusUnprocessableEntity, "this file cannot be previewed")
		}
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

var errNoPreview = errors.New("not a file that can be drawn")

// heldToDisk writes attachment n to a temporary file and names its type, which
// comes from its first bytes and never from the message. The attachment is in
// memory meanwhile, so it takes the heavy slot.
func (d *Docs) heldToDisk(ctx context.Context, id int64, n int) (path, mime string, err error) {
	if err := d.Heavy.Acquire(ctx); err != nil {
		return "", "", err
	}
	defer d.Heavy.Release()
	data, err := d.Mail.HeldAttachment(ctx, id, n)
	if err != nil {
		return "", "", err
	}
	mime, ok := ingest.Sniff(data)
	if !ok {
		return "", "", errNoPreview
	}
	// Beside the stored files, whose clean-up removes one left by a crash.
	blob, err := d.Files.Path(strings.Repeat("0", 64))
	if err != nil {
		return "", "", err
	}
	dir := filepath.Dir(filepath.Dir(blob))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", "", err
	}
	f, err := os.CreateTemp(dir, ".tmp-held-*")
	if err != nil {
		return "", "", err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", "", err
	}
	return f.Name(), mime, nil
}
