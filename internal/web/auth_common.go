package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

const (
	// StepupHeader carries a step-up grant on the destructive call it unlocks.
	StepupHeader = "X-Archive-Stepup"
	// StepupCookie holds the nonce a step-up grant is bound to.
	StepupCookie = "__Host-archive-stepup"

	totpCookie = "__Host-archive-totp"

	// authMaxBody caps every JSON request body of the auth routes.
	authMaxBody = 1 << 16
	// maxCredential caps an email or password; the hash is slow on long input.
	maxCredential = 1024
	// minPassword is the shortest password accepted when one is set.
	minPassword = 12

	ticketTTL = 5 * time.Minute
	totpTTL   = 10 * time.Minute
)

// AuthDeps is what the sign-in and session routes need.
type AuthDeps struct {
	Auth     *auth.Service // Auth.Sealer must be set: it seals login tickets and pending authenticator secrets
	Settings *settings.Store
	// SecLog is optional; when set, sign-ins and failures are recorded.
	SecLog *seclog.Log
	// Passkeys serves the passkey and step-up routes.
	Passkeys *passkey.Service
	// Verifier checks gateway tokens; nil means none is trusted.
	Verifier Verifier
	// RateLimit wraps the sign-in routes so one address cannot flood them; nil means no limit.
	RateLimit func(http.Handler) http.Handler
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (d *AuthDeps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// decode reads a JSON body into v; it answers 400 and returns false when the
// body is missing, too large or not the expected shape.
func authDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, authMaxBody))
	if err := dec.Decode(v); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func authISO(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

func (d *AuthDeps) log(ctx context.Context, kind string, uid int64, detail map[string]any) {
	if d.SecLog == nil {
		return
	}
	var id *int64
	if uid != 0 {
		id = &uid
	}
	// What it tells of has happened, whether or not the browser is still there.
	if err := d.SecLog.Write(context.WithoutCancel(ctx), kind, id, ClientIP(ctx), detail); err != nil {
		slog.Error("web: write security log", "err", err)
	}
}

// failedWindow is how long repeated failed sign-ins from one address stay one log entry.
const failedWindow = 10 * time.Minute

// logFailed records a failed sign-in, merged with the others from this address.
func (d *AuthDeps) logFailed(ctx context.Context, method string) {
	if d.SecLog == nil {
		return
	}
	if err := d.SecLog.WriteMerged(context.WithoutCancel(ctx), seclog.SignInFailed, nil, ClientIP(ctx), map[string]any{"method": method}, failedWindow); err != nil {
		slog.Error("web: write security log", "err", err)
	}
}

// startSession signs the person in: it makes the session and sets the cookie.
func (d *AuthDeps) startSession(w http.ResponseWriter, r *http.Request, uid int64, kind string, fresh bool) error {
	ctx := r.Context()
	tok, err := d.Auth.CreateSession(ctx, uid, kind, ClientIP(ctx), r.UserAgent(), fresh)
	if err != nil {
		return err
	}
	return d.signedIn(w, r, uid, kind, tok)
}

// signedIn hands the browser a session already made.
func (d *AuthDeps) signedIn(w http.ResponseWriter, r *http.Request, uid int64, kind, tok string) error {
	ctx := r.Context()
	ttl, err := d.Auth.SessionLifetime(ctx, kind)
	if err != nil {
		return err
	}
	setAuthCookie(w, SessionCookie, tok, ttl)
	d.log(ctx, seclog.SignIn, uid, map[string]any{"kind": kind})
	return nil
}

// startLinkSession spends a passkey link and signs in the short session it starts.
func (d *AuthDeps) startLinkSession(w http.ResponseWriter, r *http.Request, link string) error {
	ctx := r.Context()
	tok, uid, err := d.Auth.UsePasskeyLink(ctx, link, ClientIP(ctx), r.UserAgent())
	if err != nil {
		return err
	}
	setAuthCookie(w, SessionCookie, tok, limits.RecoverySessionTTL)
	d.log(ctx, seclog.SignIn, uid, map[string]any{"kind": auth.KindRecovery})
	return nil
}

func setAuthCookie(w http.ResponseWriter, name, value string, ttl time.Duration) {
	c := &http.Cookie{Name: name, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(ttl / time.Second)}
	if ttl < 0 {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// methodOn answers 403 and returns false when this sign-in method is switched
// off, or 404 in Cloudflare mode. Recovery links never come through here.
func (d *AuthDeps) methodOn(w http.ResponseWriter, r *http.Request, passkeys bool) bool {
	cfg, err := d.Settings.SignIn(r.Context())
	if err != nil {
		Fail(w, err)
		return false
	}
	if cfg.Mode == settings.ModeCloudflare {
		Error(w, http.StatusNotFound, "not found")
		return false
	}
	if (passkeys && !cfg.Passkeys) || (!passkeys && !cfg.PasswordCode) {
		Error(w, http.StatusForbidden, "this way of signing in is turned off")
		return false
	}
	return true
}

// sealJSON seals v for the client to hold, bound to purpose.
func (d *AuthDeps) sealJSON(purpose string, v any) (string, error) {
	if d.Auth.Sealer == nil {
		return "", errors.New("web: no sealer configured")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	ct, err := d.Auth.Sealer.Seal(purpose, b)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(ct), nil
}

// openJSON reverses sealJSON; ok is false for anything not sealed here.
func (d *AuthDeps) openJSON(purpose, s string, v any) bool {
	ct, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || d.Auth.Sealer == nil {
		return false
	}
	b, err := d.Auth.Sealer.Open(purpose, ct)
	return err == nil && json.Unmarshal(b, v) == nil
}

// SafeNext returns next when it is a path on this site and "" otherwise, so a
// sign-in can send people on to /oauth/authorize without becoming an open redirect.
func SafeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\") {
		return ""
	}
	for _, c := range next {
		if c < ' ' || c == 0x7f {
			return ""
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return ""
	}
	return next
}

// StepupGrant returns the grant and nonce a destructive call presents; either
// may be empty, and the call must then be refused.
func StepupGrant(r *http.Request) (grant, nonce string) {
	if c, err := r.Cookie(StepupCookie); err == nil {
		nonce = c.Value
	}
	return r.Header.Get(StepupHeader), nonce
}

func isInvalidCreds(err error) bool { return errors.Is(err, auth.ErrInvalidCredentials) }
