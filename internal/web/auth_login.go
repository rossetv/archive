package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

// AuthArea registers sign-in, one-time links, enrolment, passkeys, step-up and
// password routes. The ones that regain sign-in work in a recovery session.
func AuthArea(d AuthDeps) Area {
	return func(r *Registry) {
		r.HandlePublic("GET", "/api/setup/{token}", d.setupInfo)
		r.HandlePublic("POST", "/api/setup", d.setup)
		r.HandlePublic("GET", "/api/invites/{token}", d.inviteInfo)
		r.HandlePublic("POST", "/api/invites/{token}/accept", d.inviteAccept)
		r.HandlePublic("POST", "/api/recovery/{token}", d.useRecovery)
		r.HandlePublic("GET", "/api/passkey-link/{token}", d.limited(d.passkeyLinkInfo))
		r.HandlePublic("POST", "/api/passkey-link/{token}", d.limited(d.usePasskeyLink))
		r.HandlePublic("GET", "/api/login/next", d.limited(d.loginNext))
		r.HandlePublic("POST", "/api/login/password", d.limited(d.loginPassword))
		r.HandlePublic("POST", "/api/login/code", d.limited(d.loginCode))
		r.HandlePublic("POST", "/api/login/passkey/begin", d.limited(d.loginPasskeyBegin))
		r.HandlePublic("POST", "/api/login/passkey/finish", d.limited(d.loginPasskeyFinish))

		r.HandleRecovery("GET", "/api/passkeys", authz.Perm(0), d.passkeyList)
		r.HandleRecovery("POST", "/api/passkeys/begin", authz.Perm(0), d.passkeyBegin)
		r.HandleRecovery("POST", "/api/passkeys/finish", authz.Perm(0), d.passkeyFinish)
		r.HandleRecovery("DELETE", "/api/passkeys/{id}", authz.Perm(0), d.passkeyDelete)
		r.HandleRecovery("POST", "/api/totp/begin", authz.Perm(0), d.totpBegin)
		r.HandleRecovery("POST", "/api/totp/confirm", authz.Perm(0), d.totpConfirm)
		r.HandleRecovery("PUT", "/api/password", authz.Perm(0), d.passwordChange)
		r.Handle("POST", "/api/stepup/begin", 0, d.stepupBegin)
		r.Handle("POST", "/api/stepup/finish", 0, d.stepupFinish)
	}
}

// limited puts a handler behind the sign-in rate limit, when there is one.
func (d *AuthDeps) limited(h http.HandlerFunc) http.HandlerFunc {
	if d.RateLimit == nil {
		return h
	}
	return d.RateLimit(h).ServeHTTP
}

// loginTicket is what the password step hands back, sealed, for the code step.
// The password is only checked in the second step so a wrong password and a
// wrong code are indistinguishable and every guess counts toward the lockout.
type loginTicket struct {
	Email    string `json:"e"`
	Password string `json:"p"`
	Expires  int64  `json:"x"`
}

const ticketPurpose = "login-ticket"

// wrongSignIn answers every refused code alike, so the lock rule it states
// tells nobody whether the account exists or is locked.
var wrongSignIn = fmt.Sprintf("email, password or code is wrong. After %d wrong tries, wait %d minutes.",
	limits.LoginFailuresBeforeLock, int(limits.LockDuration.Minutes()))

func (d *AuthDeps) loginPassword(w http.ResponseWriter, r *http.Request) {
	if !d.methodOn(w, r, false) {
		return
	}
	var req api.PasswordLoginRequest
	if !authDecode(w, r, &req) {
		return
	}
	if req.Email == "" || req.Password == "" || len(req.Email) > maxCredential || len(req.Password) > maxCredential {
		Error(w, http.StatusBadRequest, "email and password are required")
		return
	}
	t, err := d.sealJSON(ticketPurpose, loginTicket{Email: req.Email, Password: req.Password, Expires: d.now().Add(ticketTTL).Unix()})
	if err != nil {
		Fail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.LoginResponse{Next: "code", Ticket: t})
}

func (d *AuthDeps) loginCode(w http.ResponseWriter, r *http.Request) {
	if !d.methodOn(w, r, false) {
		return
	}
	var req api.CodeLoginRequest
	if !authDecode(w, r, &req) {
		return
	}
	var t loginTicket
	if !d.openJSON(ticketPurpose, req.Ticket, &t) || t.Expires < d.now().Unix() {
		Error(w, http.StatusUnauthorized, "sign in again")
		return
	}
	ctx := r.Context()
	tok, uid, err := d.Auth.PasswordSignIn(ctx, t.Email, t.Password, req.Code, ClientIP(ctx), r.UserAgent())
	// A lost authenticator secret answers like any wrong guess, so it tells a stranger nothing.
	if isInvalidCreds(err) || errors.Is(err, auth.ErrTOTPLost) {
		d.logFailed(ctx, "password")
		Error(w, http.StatusUnauthorized, wrongSignIn)
		return
	}
	if err != nil {
		Fail(w, err)
		return
	}
	if err := d.signedIn(w, r, uid, auth.KindNormal, tok); err != nil {
		Fail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.LoginResponse{Next: "done"})
}

func (d *AuthDeps) loginPasskeyBegin(w http.ResponseWriter, r *http.Request) {
	if !d.methodOn(w, r, true) {
		return
	}
	if d.noAddress(r) {
		Error(w, http.StatusConflict, notSetUp+"use your email and password, or ask an admin.")
		return
	}
	if at := d.otherAddress(r); at != "" {
		refuseAddress(w, at, "Open Archive there to sign in with one. If Archive has moved, run "+recoverAt(r.Header.Get("Origin"))+" on the server to get in and change the address.")
		return
	}
	opts, ceremony, err := d.Passkeys.BeginLogin(r.Context())
	if err != nil {
		passkeyFail(w, err)
		return
	}
	writeAuthBegin(w, opts, ceremony)
}

func (d *AuthDeps) loginPasskeyFinish(w http.ResponseWriter, r *http.Request) {
	if !d.methodOn(w, r, true) {
		return
	}
	var req api.PasskeyFinishRequest
	if !authDecode(w, r, &req) {
		return
	}
	ctx := r.Context()
	uid, kid, err := d.Passkeys.FinishLogin(ctx, req.Ceremony, req.Credential)
	var tok string
	if err == nil {
		tok, err = d.Auth.PasskeySession(ctx, uid, kid, ClientIP(ctx), r.UserAgent())
	}
	if errors.Is(err, passkey.ErrCeremony) || errors.Is(err, passkey.ErrVerify) || errors.Is(err, auth.ErrDisabled) || isInvalidCreds(err) {
		d.logFailed(ctx, "passkey")
		Error(w, http.StatusUnauthorized, "passkey sign-in failed")
		return
	}
	if err != nil {
		passkeyFail(w, err)
		return
	}
	if err := d.signedIn(w, r, uid, auth.KindNormal, tok); err != nil {
		Fail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.LoginResponse{Next: "done"})
}

// loginNext tells the sign-in page where to go afterwards (the next query
// value when it is a path on this site, else "/"), the sign-in mode and which
// methods are on. Behind a gateway, someone it lets in who cannot use Archive
// is told the address they came with.
func (d *AuthDeps) loginNext(w http.ResponseWriter, r *http.Request) {
	next := SafeNext(r.URL.Query().Get("next"))
	if next == "" {
		next = "/"
	}
	cfg, err := d.Settings.SignIn(r.Context())
	if err != nil {
		Fail(w, err)
		return
	}
	out := map[string]any{"next": next, "mode": "own", "passkeys": cfg.Passkeys, "password_code": cfg.PasswordCode}
	if cfg.Mode == settings.ModeCloudflare {
		out["mode"] = "sso"
		email, err := d.gatewayStranger(r, cfg)
		if err != nil {
			Fail(w, err)
			return
		}
		if email != "" {
			out["gateway_email"] = email
		}
	}
	JSON(w, http.StatusOK, out)
}

// gatewayStranger returns the address in this request's verified gateway token
// when no enabled account has it, and "" otherwise.
func (d *AuthDeps) gatewayStranger(r *http.Request, cfg settings.SignIn) (string, error) {
	tok := cfaccess.TokenFrom(r)
	if tok == "" || d.Verifier == nil {
		return "", nil
	}
	claims, err := d.Verifier.Verify(r.Context(), tok, cfg.CFTeamDomain, cfg.WebAudience)
	if err != nil {
		return "", nil
	}
	u, err := d.Auth.GetUserByEmail(r.Context(), claims.Email)
	if errors.Is(err, auth.ErrNotFound) || (err == nil && u.Disabled) {
		return claims.Email, nil
	}
	return "", err
}

// useRecovery turns the one-time link printed by the recover command into a
// recovery session, which works in both sign-in modes.
func (d *AuthDeps) useRecovery(w http.ResponseWriter, r *http.Request) {
	l, err := d.Auth.ConsumeLink(r.Context(), auth.LinkRecovery, r.PathValue("token"))
	if errors.Is(err, auth.ErrInvalidLink) {
		Error(w, http.StatusNotFound, "this link is invalid or has expired")
		return
	}
	if err != nil {
		Fail(w, err)
		return
	}
	if err := d.startSession(w, r, l.UserID, auth.KindRecovery, true); err != nil {
		Fail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.LoginResponse{Next: "done"})
}

// passkeyLinkInfo says whether a passkey link can still be used, without using
// it up, and whose it is, so the page can tell someone signed in as another person.
func (d *AuthDeps) passkeyLinkInfo(w http.ResponseWriter, r *http.Request) {
	l, err := d.livePasskeyLink(r)
	if err != nil {
		d.linkFail(w, err)
		return
	}
	u, err := d.Auth.GetUser(r.Context(), l.UserID)
	if err != nil {
		d.linkFail(w, err)
		return
	}
	cfg, err := d.Settings.SignIn(r.Context())
	if err != nil {
		Fail(w, err)
		return
	}
	id, signedIn := IdentityFrom(r.Context())
	JSON(w, http.StatusOK, api.PasskeyLinkInfoResponse{Name: u.Name, SignedInAsOther: signedIn && id.Principal.UserID != l.UserID,
		Passkeys: cfg.Passkeys, PasswordCode: cfg.PasswordCode})
}

// livePasskeyLink reads a passkey link that is unused and whose person is not removed.
func (d *AuthDeps) livePasskeyLink(r *http.Request) (auth.Link, error) {
	ctx := r.Context()
	l, err := d.Auth.PeekLink(ctx, auth.LinkPasskey, r.PathValue("token"))
	if err != nil {
		return l, err
	}
	u, err := d.Auth.GetUser(ctx, l.UserID)
	if err == nil && u.Disabled {
		err = auth.ErrInvalidLink
	}
	return l, err
}

func (d *AuthDeps) linkFail(w http.ResponseWriter, err error) {
	if errors.Is(err, auth.ErrInvalidLink) || errors.Is(err, auth.ErrNotFound) {
		Error(w, http.StatusNotFound, "this link is invalid or has expired")
		return
	}
	Fail(w, err)
}

// usePasskeyLink lets someone who is not signed in add a passkey from the link
// an admin made for them: it starts a short session like a recovery one, and
// the link is used up as the session starts, and the session can do nothing else.
// ?for=passkey says the page means to make a passkey.
func (d *AuthDeps) usePasskeyLink(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("for") == "passkey" {
		cfg, err := d.Settings.SignIn(r.Context())
		if err != nil {
			Fail(w, err)
			return
		}
		if d.linkAtOtherAddress(w, r, cfg.PasswordCode) {
			return
		}
	}
	if err := d.startLinkSession(w, r, r.PathValue("token")); err != nil {
		d.linkFail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.LoginResponse{Next: "done"})
}

func writeAuthBegin(w http.ResponseWriter, opts any, ceremony string) {
	b, err := json.Marshal(opts)
	if err != nil {
		Fail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.PasskeyBeginResponse{Ceremony: ceremony, Options: b})
}

// passkeyFail maps a passkey service error to a status; internals stay hidden.
func passkeyFail(w http.ResponseWriter, err error) {
	var only errOnlyWay
	switch {
	case errors.As(err, &only):
		Error(w, http.StatusConflict, only.Error())
	case errors.Is(err, passkey.ErrNoPublicURL):
		Error(w, http.StatusConflict, "set the public address in settings first")
	case errors.Is(err, passkey.ErrNotAuthorized), errors.Is(err, passkey.ErrGrant):
		Error(w, http.StatusForbidden, "a recent sign-in or passkey check is needed first")
	case errors.Is(err, passkey.ErrCeremony), errors.Is(err, passkey.ErrVerify), errors.Is(err, passkey.ErrAction):
		Error(w, http.StatusBadRequest, "the passkey could not be verified")
	case errors.Is(err, passkey.ErrNoPasskey):
		Error(w, http.StatusConflict, "no passkey is registered")
	case errors.Is(err, passkey.ErrExists):
		Error(w, http.StatusConflict, "this passkey is already registered")
	case errors.Is(err, passkey.ErrNotFound):
		Error(w, http.StatusNotFound, "not found")
	default:
		Fail(w, err)
	}
}

func emailName(email string) string {
	n, _, _ := strings.Cut(email, "@")
	return n
}
