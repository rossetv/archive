package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
)

func (d *AuthDeps) passkeyList(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFrom(r.Context())
	list, err := d.Passkeys.List(r.Context(), id.Principal.UserID)
	if err != nil {
		Fail(w, err)
		return
	}
	u, err := d.Auth.GetUser(r.Context(), id.Principal.UserID)
	if err != nil {
		Fail(w, err)
		return
	}
	out := api.PasskeysResponse{Passkeys: []api.Passkey{}, HasPassword: u.HasPassword, HasCode: u.HasTOTP}
	for _, p := range list {
		k := api.Passkey{ID: p.ID, Name: p.Name, AddedAt: authISO(p.CreatedAt), OtherAddress: p.OtherAddress}
		if p.LastUsed > 0 {
			k.LastUsedAt = authISO(p.LastUsed)
		}
		out.Passkeys = append(out.Passkeys, k)
	}
	JSON(w, http.StatusOK, out)
}

// passkeyBegin proves the right to add a passkey from, in turn, a one-time
// passkey link (?link=), a recovery session, a step-up grant for add_passkey,
// or a fresh sign-in.
func (d *AuthDeps) passkeyBegin(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFrom(r.Context())
	if d.atOtherAddress(w, r, id) {
		return
	}
	grant, nonce := StepupGrant(r)
	link := r.URL.Query().Get("link")
	if link != "" {
		// A live link of someone else never works here, even from a session that needs no link.
		if l, err := d.Auth.PeekLink(r.Context(), auth.LinkPasskey, link); err == nil && l.UserID != id.Principal.UserID {
			Error(w, http.StatusForbidden, "this link is for someone else: sign out first")
			return
		}
	}
	if id.Recovery {
		link = "" // the link was used up when this session started
	}
	first, err := d.addingFirstWay(r.Context(), id, true)
	if err != nil {
		Fail(w, err)
		return
	}
	opts, ceremony, err := d.Passkeys.BeginRegistration(r.Context(), id.Principal.UserID,
		passkey.Authorization{Fresh: id.Fresh || first, Recovery: id.Recovery, LinkToken: link, Grant: grant, Nonce: nonce})
	if err != nil {
		passkeyFail(w, err)
		return
	}
	writeAuthBegin(w, opts, ceremony)
}

func (d *AuthDeps) passkeyFinish(w http.ResponseWriter, r *http.Request) {
	var req api.PasskeyFinishRequest
	if !authDecode(w, r, &req) {
		return
	}
	ctx := r.Context()
	id, _ := IdentityFrom(ctx)
	before, err := d.Passkeys.List(ctx, id.Principal.UserID)
	if err != nil {
		Fail(w, err)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = defaultPasskeyName(r.UserAgent())
	}
	if _, err := d.Passkeys.FinishRegistration(ctx, id.Principal.UserID, req.Ceremony, req.Name, req.Credential); err != nil {
		passkeyFail(w, err)
		return
	}
	d.log(ctx, seclog.PasskeyAdded, id.Principal.UserID, map[string]any{"first": len(before) == 0})
	w.WriteHeader(http.StatusNoContent)
}

// atOtherAddress refuses a page at another host than the public address, where the
// browser would turn a passkey down and say only that it failed.
func (d *AuthDeps) atOtherAddress(w http.ResponseWriter, r *http.Request, id Identity) bool {
	raw, err := d.Settings.PublicURL(r.Context())
	if err != nil {
		return false // passkeyFail answers for it
	}
	pub, perr := url.Parse(raw)
	origin, oerr := url.Parse(r.Header.Get("Origin"))
	if perr != nil || oerr != nil || pub.Hostname() == "" || origin.Hostname() == "" || strings.EqualFold(pub.Hostname(), origin.Hostname()) {
		return false
	}
	what := "Open Archive there to use one, or ask an admin to change the address."
	if id.Principal.Has(authz.ManageSettings) && !id.Link {
		what = "Change the public address under Settings, Sign-in, then try again."
	}
	Error(w, http.StatusConflict, "Passkeys only work at Archive’s public address, "+pub.Scheme+"://"+pub.Host+", and this page is at another one. "+what)
	return true
}

// defaultPasskeyName names a passkey by browser and system; the list shows when it was added.
func defaultPasskeyName(ua string) string {
	if dev := deviceName(ua); dev != "Unknown device" {
		return dev
	}
	return "Passkey"
}

func (d *AuthDeps) passkeyDelete(w http.ResponseWriter, r *http.Request) {
	kid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		Error(w, http.StatusNotFound, "not found")
		return
	}
	id, _ := IdentityFrom(r.Context())
	link, ok := d.allowSignInChange(w, r, id, passkey.ActionRemovePasskey)
	if !ok {
		return
	}
	if err := d.Passkeys.Delete(r.Context(), id.Principal.UserID, kid); err != nil {
		passkeyFail(w, err)
		return
	}
	if link != "" {
		if _, err := d.Auth.ConsumeLink(r.Context(), auth.LinkPasskey, link); err != nil && !errors.Is(err, auth.ErrInvalidLink) {
			slog.Error("web: spend passkey link", "err", err)
		}
	}
	d.log(r.Context(), seclog.PasskeyRemoved, id.Principal.UserID, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (d *AuthDeps) stepupBegin(w http.ResponseWriter, r *http.Request) {
	var req api.StepupBeginRequest
	if !authDecode(w, r, &req) {
		return
	}
	id, _ := IdentityFrom(r.Context())
	if d.atOtherAddress(w, r, id) {
		return
	}
	opts, nonce, err := d.Passkeys.BeginStepUp(r.Context(), id.Principal.UserID, req.Action)
	if err != nil {
		passkeyFail(w, err)
		return
	}
	setAuthCookie(w, StepupCookie, nonce, limits.PasskeyCeremonyTTL)
	writeAuthBegin(w, opts, nonce)
}

func (d *AuthDeps) stepupFinish(w http.ResponseWriter, r *http.Request) {
	var req api.PasskeyFinishRequest
	if !authDecode(w, r, &req) {
		return
	}
	if _, nonce := StepupGrant(r); nonce == "" || nonce != req.Ceremony {
		Error(w, http.StatusBadRequest, "the passkey check was not started in this browser")
		return
	}
	id, _ := IdentityFrom(r.Context())
	tok, err := d.Passkeys.FinishStepUp(r.Context(), id.Principal.UserID, req.Ceremony, req.Credential)
	if err != nil {
		passkeyFail(w, err)
		return
	}
	exp := d.now().Add(limits.StepUpTTL).UTC().Format(time.RFC3339)
	JSON(w, http.StatusOK, api.StepupResponse{Token: tok, ExpiresAt: exp})
}
