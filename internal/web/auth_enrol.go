package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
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

type pendingTOTP struct {
	UserID  int64  `json:"u"`
	Secret  string `json:"s"`
	Expires int64  `json:"x"`
	// Link is the passkey link that allowed this, spent when the code is confirmed.
	Link string `json:"l,omitempty"`
}

const totpPurpose = "totp-pending"

func (d *AuthDeps) setupInfo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	users, err := d.Auth.ListUsers(ctx)
	if err != nil {
		Fail(w, err)
		return
	}
	l, err := d.Auth.PeekLink(ctx, auth.LinkSetup, r.PathValue("token"))
	if len(users) > 0 || errors.Is(err, auth.ErrInvalidLink) {
		JSON(w, http.StatusOK, api.SetupInfoResponse{})
		return
	}
	if err != nil {
		Fail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.SetupInfoResponse{Valid: true, ExpiresAt: authISO(l.ExpiresAt)})
}

func validEnrol(w http.ResponseWriter, method, password string) bool {
	switch method {
	case "passkey":
		return true
	case "password":
		if len(password) < minPassword || len(password) > maxCredential {
			Error(w, http.StatusBadRequest, "the password must be at least 12 characters")
			return false
		}
		return true
	}
	Error(w, http.StatusBadRequest, "method must be passkey or password")
	return false
}

func (d *AuthDeps) setup(w http.ResponseWriter, r *http.Request) {
	var req api.SetupRequest
	if !authDecode(w, r, &req) {
		return
	}
	req.Email, req.Name = strings.TrimSpace(req.Email), strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > maxCredential {
		Error(w, http.StatusBadRequest, "a name and a valid email are required")
		return
	}
	if problem := emailProblem(req.Email); problem != "" {
		Error(w, http.StatusBadRequest, problem)
		return
	}
	if !validEnrol(w, req.Method, req.Password) {
		return
	}
	// Checked before the link is spent, so a refusal costs the person nothing.
	if plainHTTPOffLoopback(r) {
		Error(w, http.StatusBadRequest, "setup needs HTTPS or localhost: browsers drop the sign-in cookies on plain http. Open Archive at http://localhost (an ssh tunnel or a published port works) or over https")
		return
	}
	pub, ok := d.setupPublicURL(w, r, req.Method, req.PublicURL)
	if !ok {
		return
	}
	uid, err := d.Auth.CompleteSetup(r.Context(), req.Token, req.Email, req.Name)
	switch {
	case errors.Is(err, auth.ErrInvalidLink):
		Error(w, http.StatusNotFound, "this link is invalid or has expired")
		return
	case errors.Is(err, auth.ErrSetupDone):
		Error(w, http.StatusConflict, "setup is already done")
		return
	case err != nil:
		Fail(w, err)
		return
	}
	if pub != "" {
		// The link is spent, so a failure must not strand the new admin without a session.
		if err := d.Settings.Put(r.Context(), settings.KeyPublicURL, pub); err != nil {
			slog.Error("web: save public address at setup", "err", err)
		}
	}
	d.log(r.Context(), seclog.FirstAdmin, uid, nil)
	d.enrol(w, r, uid, nil, req.Method, req.Password)
}

// plainHTTPOffLoopback reports whether the browser reached Archive over plain
// http at an address other than localhost, where it refuses the Secure
// __Host- cookies. The Origin the browser sent says which scheme it used, so
// it wins over what a proxy forwards; without one, TLS or a proxy header and
// the Host decide.
func plainHTTPOffLoopback(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || u.Host == "" {
			return true
		}
		return strings.EqualFold(u.Scheme, "http") && !loopbackHost(u.Hostname())
	}
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return !loopbackHost(host)
}

func loopbackHost(host string) bool {
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// setupPublicURL returns the address to save ("" keeps the saved one). A
// passkey setup needs one saved or given; a password setup may go without.
func (d *AuthDeps) setupPublicURL(w http.ResponseWriter, r *http.Request, method, raw string) (string, bool) {
	if strings.TrimSpace(raw) != "" {
		pub, err := settings.NormalizePublicURL(raw)
		if err != nil {
			Error(w, http.StatusBadRequest, err.Error())
			return "", false
		}
		// Refused before the link is spent: no passkey can be made at a bare IP address.
		if method == "passkey" && !passkey.Works(pub) {
			Error(w, http.StatusBadRequest, "a passkey needs an address with a name, not a bare IP: choose a password, or open Archive by a name")
			return "", false
		}
		return pub, true
	}
	if method != "passkey" {
		return "", true
	}
	saved, err := d.Settings.PublicURL(r.Context())
	if err != nil {
		Fail(w, err)
		return "", false
	}
	if saved == "" {
		Error(w, http.StatusBadRequest, "enter the public address people will use to reach Archive")
		return "", false
	}
	return "", true
}

func (d *AuthDeps) inviteInfo(w http.ResponseWriter, r *http.Request) {
	l, err := d.Auth.PeekLink(r.Context(), auth.LinkInvite, r.PathValue("token"))
	if errors.Is(err, auth.ErrInvalidLink) {
		JSON(w, http.StatusOK, api.InviteInfoResponse{})
		return
	}
	if err != nil {
		Fail(w, err)
		return
	}
	email, name, err := d.Auth.InviteWho(r.Context(), r.PathValue("token"))
	if err != nil {
		Fail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.InviteInfoResponse{Valid: true, Name: inviteeName(name, email), Email: email, ExpiresAt: authISO(l.ExpiresAt)})
}

func (d *AuthDeps) inviteAccept(w http.ResponseWriter, r *http.Request) {
	var req api.InviteAcceptRequest
	if !authDecode(w, r, &req) {
		return
	}
	cfg, err := d.Settings.SignIn(r.Context())
	if err != nil {
		Fail(w, err)
		return
	}
	// Behind a gateway the person is known by their verified address: there is no way to sign in to choose.
	gateway := cfg.Mode == settings.ModeCloudflare
	// Checked before the link is spent, so a refusal costs the person nothing.
	if !gateway && (!validEnrol(w, req.Method, req.Password) || !d.methodOn(w, r, req.Method == "passkey")) {
		return
	}
	token := r.PathValue("token")
	email, name, err := d.Auth.InviteWho(r.Context(), token)
	if errors.Is(err, auth.ErrInvalidLink) {
		Error(w, http.StatusNotFound, "this link is invalid or has expired")
		return
	}
	if err != nil {
		Fail(w, err)
		return
	}
	if !gateway && req.Method == "passkey" && d.linkAtOtherAddress(w, r, cfg.PasswordCode) {
		return
	}
	uid, origin, err := d.Auth.AcceptInvite(r.Context(), token, inviteeName(name, email), func(tx *sql.Tx, uid int64) error {
		if d.SecLog == nil {
			return nil
		}
		return d.SecLog.WriteTx(r.Context(), tx, seclog.UserChanged, &uid, ClientIP(r.Context()),
			map[string]any{"action": "joined", "name": inviteeName(name, email), "email": email})
	})
	if errors.Is(err, auth.ErrInvalidLink) {
		Error(w, http.StatusNotFound, "this link is invalid or has expired")
		return
	}
	if err != nil {
		Fail(w, err)
		return
	}
	if gateway {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	d.enrol(w, r, uid, origin, req.Method, req.Password)
}

// enrol signs the new person in and starts the chosen method; the browser
// finishes it with /api/passkeys/finish or /api/totp/confirm.
// inviteeName is the name the admin typed, or the one the email suggests when none.
func inviteeName(name, email string) string {
	if name != "" {
		return name
	}
	return emailName(email)
}

func (d *AuthDeps) enrol(w http.ResponseWriter, r *http.Request, uid int64, origin auth.Origin, method, password string) {
	ctx := r.Context()
	// Sign in first: the link is already spent, so a failed method must leave a session to add one from.
	tok, err := d.Auth.EnrolSession(ctx, uid, origin, ClientIP(ctx), r.UserAgent())
	if err == nil {
		err = d.signedIn(w, r, uid, auth.KindNormal, tok)
	}
	var sess auth.Session
	if err == nil {
		sess, err = d.Auth.LookupSession(ctx, tok)
	}
	if err != nil {
		Fail(w, err)
		return
	}
	var out api.EnrolResponse
	if method == "password" {
		if err := d.Auth.ChangePassword(ctx, uid, password, sess.ID, ""); err != nil {
			Fail(w, err)
			return
		}
		t, err := d.beginTOTP(ctx, w, uid, "")
		if err != nil {
			Fail(w, err)
			return
		}
		out.TOTP = &t
	} else {
		opts, ceremony, err := d.Passkeys.BeginRegistration(ctx, uid, passkey.Authorization{Fresh: true, SessionID: sess.ID})
		if err != nil {
			passkeyFail(w, err)
			return
		}
		b, err := json.Marshal(opts)
		if err != nil {
			Fail(w, err)
			return
		}
		out.Passkey = &api.PasskeyBeginResponse{Ceremony: ceremony, Options: b}
	}
	JSON(w, http.StatusOK, out)
}

// beginTOTP makes a secret and keeps it, sealed, in a cookie until the code is confirmed.
func (d *AuthDeps) beginTOTP(ctx context.Context, w http.ResponseWriter, uid int64, link string) (api.TOTPBeginResponse, error) {
	secret, uri, err := d.Auth.BeginTOTP(ctx, uid)
	if err != nil {
		return api.TOTPBeginResponse{}, err
	}
	sealed, err := d.sealJSON(totpPurpose, pendingTOTP{UserID: uid, Secret: secret, Expires: d.now().Add(totpTTL).Unix(), Link: link})
	if err != nil {
		return api.TOTPBeginResponse{}, err
	}
	setAuthCookie(w, totpCookie, sealed, totpTTL)
	return api.TOTPBeginResponse{Secret: secret, URI: uri}, nil
}

// totpBegin replaces the caller's own authenticator code, so it needs the same
// proof as a password change; a link (?link=) must be the caller's own.
func (d *AuthDeps) totpBegin(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFrom(r.Context())
	link, ok := d.allowSignInChange(w, r, id, passkey.ActionResetCode)
	if !ok {
		return
	}
	t, err := d.beginTOTP(r.Context(), w, id.Principal.UserID, link)
	if err != nil {
		Fail(w, err)
		return
	}
	JSON(w, http.StatusOK, t)
}

func (d *AuthDeps) totpConfirm(w http.ResponseWriter, r *http.Request) {
	var req api.TOTPConfirmRequest
	if !authDecode(w, r, &req) {
		return
	}
	id, _ := IdentityFrom(r.Context())
	var p pendingTOTP
	c, err := r.Cookie(totpCookie)
	if err != nil || !d.openJSON(totpPurpose, c.Value, &p) || p.UserID != id.Principal.UserID || p.Expires < d.now().Unix() {
		Error(w, http.StatusBadRequest, "start again to get a new secret")
		return
	}
	had := false
	if u, uerr := d.Auth.GetUser(r.Context(), p.UserID); uerr == nil {
		had = u.HasTOTP
	}
	err = d.Auth.ConfirmTOTP(r.Context(), p.UserID, p.Secret, req.Code, id.SessionID, p.Link)
	if errors.Is(err, auth.ErrTOTPCode) {
		Error(w, http.StatusBadRequest, "that code is not right")
		return
	}
	if errors.Is(err, auth.ErrNoSession) {
		Error(w, http.StatusUnauthorized, "sign in required")
		return
	}
	if err != nil {
		Fail(w, err)
		return
	}
	setAuthCookie(w, totpCookie, "", -1)
	d.log(r.Context(), seclog.AuthenticatorSet, p.UserID, map[string]any{"replaced": had})
	w.WriteHeader(http.StatusNoContent)
}

// passwordChange needs the same proof as a code reset, so a stolen session
// cannot set a password of its own. It ends the person's other sessions and links.
// Behind a gateway, whoever manages settings may set theirs ahead of leaving it:
// password sign-in stays off there.
func (d *AuthDeps) passwordChange(w http.ResponseWriter, r *http.Request) {
	var req api.PasswordChangeRequest
	if !authDecode(w, r, &req) || !validEnrol(w, "password", req.Password) {
		return
	}
	ctx := r.Context()
	id, _ := IdentityFrom(ctx)
	cfg, err := d.Settings.SignIn(ctx)
	if err != nil {
		Fail(w, err)
		return
	}
	preparing := cfg.Mode == settings.ModeCloudflare && id.Principal.Has(authz.ManageSettings)
	// Before the proof, so a refusal costs no step-up grant.
	if !id.Recovery && !preparing && !d.methodOn(w, r, false) {
		return
	}
	if _, ok := d.allowSignInChange(w, r, id, passkey.ActionChangePassword); !ok {
		return
	}
	uid := id.Principal.UserID
	// The store checks the token itself, and taken from here it stays apart from anything about passwords.
	linkToken := r.URL.Query().Get("link")
	if err := d.Auth.ChangePassword(ctx, uid, req.Password, id.SessionID, linkToken); errors.Is(err, auth.ErrNoSession) {
		Error(w, http.StatusUnauthorized, "sign in required")
		return
	} else if err != nil {
		Fail(w, err)
		return
	}
	d.log(ctx, seclog.PasswordChanged, uid, nil)
	claude, err := d.Auth.ClaudeConnections(ctx, uid)
	if err != nil {
		slog.Error("web: count Claude connections", "err", err) // the password is changed
	}
	if claude > 0 {
		JSON(w, http.StatusOK, api.PasswordChangeResponse{ClaudeConnections: claude})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// allowSignInChange decides whether the caller may change their own sign-in
// (set a password, reset the code, remove a passkey). A passkey link in ?link= that is still
// live must be the caller's own, whatever else they hold; it is returned when
// it is what allows the change, so the caller spends it. Otherwise it takes a
// fresh sign-in, a recovery session, or a step-up grant for action, which is
// spent here. Someone with no way to sign in may add a first one without any of
// these while the session is young. It answers 403 itself when the proof is missing.
func (d *AuthDeps) allowSignInChange(w http.ResponseWriter, r *http.Request, id Identity, action string) (link string, ok bool) {
	ctx := r.Context()
	uid := id.Principal.UserID
	if tok := r.URL.Query().Get("link"); tok != "" {
		l, err := d.Auth.PeekLink(ctx, auth.LinkPasskey, tok)
		switch {
		case err == nil && l.UserID != uid:
			Error(w, http.StatusForbidden, "this link is for someone else: sign out first")
			return "", false
		case err == nil && !id.Recovery:
			return tok, true
		case err != nil && !errors.Is(err, auth.ErrInvalidLink):
			Fail(w, err)
			return "", false
		}
	}
	if id.Fresh || id.Recovery {
		return "", true
	}
	if action != passkey.ActionRemovePasskey {
		first, err := d.addingFirstWay(ctx, id, action == passkey.ActionAddPasskey)
		if err != nil {
			Fail(w, err)
			return "", false
		}
		if first {
			return "", true
		}
	}
	grant, nonce := StepupGrant(r)
	err := d.Passkeys.ConsumeStepUp(ctx, grant, nonce, uid, action)
	switch {
	case err == nil:
		return "", true
	case errors.Is(err, passkey.ErrGrant):
		Error(w, http.StatusForbidden, "sign in again to change how you sign in")
	default:
		Fail(w, err)
	}
	return "", false
}

// addingFirstWay reports whether the account has no way to sign in, the wanted
// one is switched on and the session is younger than a recovery session lasts.
// Setup cut off part way is then finished without signing in, which nobody can.
func (d *AuthDeps) addingFirstWay(ctx context.Context, id Identity, passkeys bool) (bool, error) {
	cfg, err := d.Settings.SignIn(ctx)
	if err != nil || cfg.Mode != settings.ModeDirect || passkeys && !cfg.Passkeys || !passkeys && !cfg.PasswordCode {
		return false, err
	}
	needs, err := d.needsMethod(ctx, id.Principal.UserID, cfg)
	if err != nil || !needs {
		return false, err
	}
	sessions, err := d.Auth.ListSessions(ctx, id.Principal.UserID)
	if err != nil {
		return false, err
	}
	for _, s := range sessions {
		if s.ID == id.SessionID {
			return d.now().Sub(time.Unix(s.CreatedAt, 0)) < limits.RecoverySessionTTL, nil
		}
	}
	return false, nil
}

// needsMethod reports that the person has no complete way to sign in that is
// switched on: neither a passkey for the public address nor a password with a code.
// A passkey whose address was never recorded counts, as it may well work here.
func (d *AuthDeps) needsMethod(ctx context.Context, uid int64, cfg settings.SignIn) (needs bool, err error) {
	public, err := d.Settings.PublicURL(ctx)
	if err != nil {
		return false, err
	}
	err = d.Auth.DB.R.QueryRowContext(ctx, `SELECT NOT (? AND password_hash IS NOT NULL AND totp_secret_enc IS NOT NULL
		OR ? AND EXISTS (SELECT 1 FROM passkeys WHERE user_id = users.id AND host IN ('', ?))) FROM users WHERE id = ?`,
		cfg.PasswordCode, cfg.Passkeys, hostname(public), uid).Scan(&needs)
	return needs, err
}
