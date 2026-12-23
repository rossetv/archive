package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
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
	stranded, err := d.stranded(r.Context(), id)
	if err != nil {
		Fail(w, err)
		return
	}
	only, err := d.onlyPasskeyIn(r.Context(), id.Principal.UserID)
	if err != nil {
		Fail(w, err)
		return
	}
	out := api.PasskeysResponse{Passkeys: []api.Passkey{}, HasPassword: u.HasPassword, HasCode: u.HasTOTP, NoWayIn: stranded}
	for _, p := range list {
		k := api.Passkey{ID: p.ID, Name: p.Name, AddedAt: authISO(p.CreatedAt), OtherAddress: p.OtherAddress, OnlyWay: p.ID == only}
		if p.LastUsed > 0 {
			k.LastUsedAt = authISO(p.LastUsed)
		}
		out.Passkeys = append(out.Passkeys, k)
	}
	JSON(w, http.StatusOK, out)
}

// onlyPasskeyIn returns the passkey without which the person could not sign in
// again, 0 when there is no such one.
func (d *AuthDeps) onlyPasskeyIn(ctx context.Context, uid int64) (int64, error) {
	cfg, err := d.Settings.SignIn(ctx)
	if err != nil || cfg.Mode != settings.ModeDirect || !cfg.Passkeys {
		return 0, err
	}
	if cfg.PasswordCode {
		u, err := d.Auth.GetUser(ctx, uid)
		if err != nil {
			return 0, err
		}
		if u.HasPassword {
			if ok, err := d.Auth.TOTPReadable(ctx, uid); ok || err != nil {
				return 0, err
			}
		}
	}
	list, err := d.Passkeys.List(ctx, uid)
	if err != nil {
		return 0, err
	}
	var usable []int64
	for _, p := range list {
		if !p.OtherAddress {
			usable = append(usable, p.ID)
		}
	}
	if len(usable) != 1 {
		return 0, nil
	}
	return usable[0], nil
}

// keepsAWayIn refuses to remove a passkey without which no owner could sign in. Anyone
// else can be given a recovery link by an owner.
func (d *AuthDeps) keepsAWayIn(ctx context.Context, uid, kid int64) error {
	cfg, err := d.Settings.SignIn(ctx)
	if err != nil {
		return err
	}
	public, err := d.Settings.PublicURL(ctx)
	if err != nil {
		return err
	}
	v, at := d.Auth.Look(ctx), signInAt{cfg, public}
	before, err := ownersWayIn(v, at, uid, 0)
	if err != nil {
		return err
	}
	after, err := ownersWayIn(v, at, uid, kid)
	if err != nil {
		return err
	}
	switch lockoutOf(before, after, at, false, "") {
	case onlyUntried:
		return errOnlyWay{"this passkey is the only way in that is known to work here: sign in once with another first, or have another admin sign in with theirs, or " + passwordFirst(cfg.PasswordCode)}
	case nobodyLeft:
		return errOnlyWay{"this passkey is your only way to sign in, and nobody else could let you back in: add another passkey first, or " + passwordFirst(cfg.PasswordCode)}
	}
	return nil
}

// errOnlyWay says how to make another way in before this one goes.
type errOnlyWay struct{ msg string }

func (e errOnlyWay) Error() string { return e.msg }

// stranded reports that the person has no way to sign in again and that this
// sign-in is too old to add one.
func (d *AuthDeps) stranded(ctx context.Context, id Identity) (bool, error) {
	cfg, err := d.Settings.SignIn(ctx)
	if err != nil || cfg.Mode != settings.ModeDirect || id.Fresh || id.Recovery {
		return false, err
	}
	needs, err := d.needsMethod(ctx, id.Principal.UserID, cfg)
	if err != nil || !needs {
		return false, err
	}
	young, err := d.addingFirstWay(ctx, id, cfg.Passkeys)
	return !young, err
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
		passkey.Authorization{Fresh: id.Fresh || first, Recovery: id.Recovery, LinkToken: link, Grant: grant, Nonce: nonce, SessionID: id.SessionID})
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

// otherAddress returns the public address when the page asking is at another
// one, where the browser or the check turns a passkey down and says only that it failed.
func (d *AuthDeps) otherAddress(r *http.Request) string {
	raw, err := d.Settings.PublicURL(r.Context())
	if err != nil {
		return "" // passkeyFail answers for it
	}
	at, from := settings.Origin(raw), settings.Origin(r.Header.Get("Origin"))
	if at == "" || from == "" || from == at || !passkey.Works(raw) {
		return ""
	}
	return at
}

// noAddress reports that no public address is saved that a passkey can be made for.
func (d *AuthDeps) noAddress(r *http.Request) bool {
	raw, err := d.Settings.PublicURL(r.Context())
	return err == nil && !passkey.Works(raw)
}

const notSetUp = "Passkeys aren’t set up on this Archive yet: "

// canMove reports that changing the public address is open to this session: it takes a
// person who has everything, or the recover command's session.
func canMove(id Identity) bool {
	return !id.Link && id.Principal.Has(authz.ManageSettings) && (id.Recovery || coversEverything(&id.Principal))
}

// refuseAddress names the address passkeys work at and what this person can do about it.
func refuseAddress(w http.ResponseWriter, at, next string) {
	Error(w, http.StatusConflict, "Passkeys only work at Archive’s public address, "+at+", and this page is at another one. "+next)
}

// plainAddress is an address with nothing in it that a shell would read as more than that.
var plainAddress = regexp.MustCompile(`^https?://(\[[0-9a-f:.]+\]|[a-z0-9._-]+)(:[0-9]{1,5})?$`)

// recoverAt is the command for a recovery link to the address, for somebody to paste.
func recoverAt(address string) string {
	at := settings.Origin(address)
	if !plainAddress.MatchString(at) {
		at = "https://YOUR-ADDRESS"
	}
	return "“docker exec archive /archive recover --base " + at + "”"
}

// atOtherAddress refuses a signed-in person a passkey at another address.
func (d *AuthDeps) atOtherAddress(w http.ResponseWriter, r *http.Request, id Identity) bool {
	if d.noAddress(r) {
		next := "ask an admin."
		if canMove(id) {
			next = "set a public address with a name, not a bare IP, under Settings, Sign-in."
		}
		Error(w, http.StatusConflict, notSetUp+next)
		return true
	}
	at := d.otherAddress(r)
	if at == "" {
		return false
	}
	next, err := d.wayFromOtherAddress(r, id, at)
	if err != nil {
		Fail(w, err)
		return true
	}
	refuseAddress(w, at, next)
	return true
}

func (d *AuthDeps) wayFromOtherAddress(r *http.Request, id Identity, at string) (string, error) {
	ctx := r.Context()
	cfg, err := d.Settings.SignIn(ctx)
	if err != nil {
		return "", err
	}
	if canMove(id) {
		next := "If Archive now lives here, change the public address under Settings, Sign-in, then try again."
		if id.Recovery || hostname(at) == hostname(r.Header.Get("Origin")) {
			return next, nil
		}
		noPassword, err := d.needsMethod(ctx, id.Principal.UserID, settings.SignIn{PasswordCode: cfg.PasswordCode})
		if noPassword {
			next += " That change first needs another way in: " + passwordFirst(cfg.PasswordCode) + "."
		}
		return next, err
	}
	link := "new link"
	if !id.Link {
		needs, err := d.needsMethod(ctx, id.Principal.UserID, cfg)
		if err != nil || !needs {
			return "Open Archive there to use one, or ask an admin to change the address.", err
		}
		// With no way in they cannot sign in there, so they need a link.
		link = "recovery link"
	}
	if cfg.PasswordCode {
		return "Choose a password here instead, or ask an admin for a " + link + " and open it there.", nil
	}
	return "To add one, ask an admin for a " + link + " and open it there.", nil
}

// linkAtOtherAddress refuses a passkey to someone holding a one-time link at another
// address. It goes before the link is used up, so that it still works there.
func (d *AuthDeps) linkAtOtherAddress(w http.ResponseWriter, r *http.Request, passwords bool) bool {
	if d.noAddress(r) {
		next := "ask whoever sent you this link."
		if passwords {
			next += " Or choose another way here."
		}
		Error(w, http.StatusConflict, notSetUp+next)
		return true
	}
	at := d.otherAddress(r)
	if at == "" {
		return false
	}
	next := "To make one, open this link there: replace everything before /#/ in the address bar with that address."
	if passwords {
		next += " Or choose another way here."
	}
	refuseAddress(w, at, next)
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
	keeps := func() error { return d.keepsAWayIn(r.Context(), id.Principal.UserID, kid) }
	// Asked before the proof too, so a refusal costs no step-up grant.
	if err := keeps(); err != nil {
		passkeyFail(w, err)
		return
	}
	link, ok := d.allowSignInChange(w, r, id, passkey.ActionRemovePasskey)
	if !ok {
		return
	}
	if err := d.Passkeys.Delete(r.Context(), id.Principal.UserID, kid, keeps); err != nil {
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
	deletes := req.Action == passkey.ActionEmptyTrash || strings.HasPrefix(req.Action, passkey.ActionDeletePrefix)
	if deletes && id.Principal.Has(authz.EmptyTrash) && !id.Principal.Has(authz.View) {
		Error(w, http.StatusForbidden, "your groups do not let you view files, so you cannot delete them")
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
