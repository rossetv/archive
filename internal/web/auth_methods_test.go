package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/settings"
)

func (e *authEnv) putSignIn(t *testing.T, v settings.SignIn) {
	t.Helper()
	v.Mode = settings.ModeDirect
	if err := e.st.Put(context.Background(), settings.KeySignIn, v); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordSignInIsRefusedWhenSwitchedOff(t *testing.T) {
	e := newAuthEnv(t)
	_, secret := e.passwordUser(t, "mia@example.com", "correct horse battery")
	e.putSignIn(t, settings.SignIn{Passkeys: true, PasswordCode: false, SessionDays: 30})

	authWantStatus(t, e.do("POST", "/api/login/password", `{"email":"mia@example.com","password":"correct horse battery"}`), http.StatusForbidden)
	authWantStatus(t, e.do("POST", "/api/login/code", `{"ticket":"x","code":"`+authTOTPCode(secret, 1)+`"}`), http.StatusForbidden)
	if rec := e.do("POST", "/api/login/passkey/begin", ""); rec.Code == http.StatusForbidden {
		t.Fatalf("passkeys are on but begin answered %d", rec.Code)
	}
}

func TestPasskeySignInIsRefusedWhenSwitchedOff(t *testing.T) {
	e := newAuthEnv(t)
	e.putSignIn(t, settings.SignIn{Passkeys: false, PasswordCode: true, SessionDays: 30})
	authWantStatus(t, e.do("POST", "/api/login/passkey/begin", ""), http.StatusForbidden)
	authWantStatus(t, e.do("POST", "/api/login/passkey/finish", `{}`), http.StatusForbidden)
}

func TestRecoveryLinkWorksWithBothMethodsOff(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	authWantStatus(t, e.do("POST", "/api/setup", `{"token":"`+token+`","name":"Alex","email":"alex@example.com","method":"passkey"}`), 200)
	e.putSignIn(t, settings.SignIn{SessionDays: 30})
	link, err := e.auth.IssueRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.do("POST", "/api/recovery/"+link, ""); authCookie(rec, SessionCookie) == nil {
		t.Fatalf("no recovery session: %d", rec.Code)
	}
}

func TestLoginNextReportsTheEnabledMethods(t *testing.T) {
	e := newAuthEnv(t)
	e.putSignIn(t, settings.SignIn{Passkeys: false, PasswordCode: true, SessionDays: 30})
	body := e.do("GET", "/api/login/next", "").Body.String()
	if !strings.Contains(body, `"passkeys":false`) || !strings.Contains(body, `"password_code":true`) {
		t.Fatalf("next = %s", body)
	}
}

func TestSessionCookieFollowsTheSessionDaysSetting(t *testing.T) {
	e := newAuthEnv(t)
	_, secret := e.passwordUser(t, "mia@example.com", "correct horse battery")
	e.putSignIn(t, settings.SignIn{Passkeys: true, PasswordCode: true, SessionDays: 7})
	c := authCookie(e.login(t, "mia@example.com", "correct horse battery", authTOTPCode(secret, 1)), SessionCookie)
	if c == nil || c.MaxAge != int((7*24*time.Hour)/time.Second) {
		t.Fatalf("cookie = %+v", c)
	}
}

func TestMeSaysWhenYouCouldNotSignInAgain(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	uid, err := e.auth.CreateUser(ctx, "robin@example.com", "Robin")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := e.auth.CreateSession(ctx, uid, auth.KindNormal, "192.0.2.9", "test", true)
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Cookie{Name: SessionCookie, Value: tok}
	want := func(state string, needs bool) {
		t.Helper()
		rec := e.do("GET", "/api/me", "", c)
		authWantStatus(t, rec, 200)
		if got := strings.Contains(rec.Body.String(), `"needs_method":true`); got != needs {
			t.Fatalf("%s: needs_method = %v, want %v", state, got, needs)
		}
	}
	want("no way to sign in", true)
	if err := e.auth.SetPassword(ctx, uid, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	want("a password without a code", true)
	secret, _, err := e.auth.BeginTOTP(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.auth.ConfirmTOTP(ctx, uid, secret, authTOTPCode(secret, 0)); err != nil {
		t.Fatal(err)
	}
	want("a password with a code", false)
	if _, err := e.db.W.ExecContext(ctx, `UPDATE users SET password_hash = NULL, totp_secret_enc = NULL;
		INSERT INTO passkeys (user_id, credential_id, public_key, created_at) VALUES (?, x'01', x'02', 0)`, uid); err != nil {
		t.Fatal(err)
	}
	want("a passkey", false)
}

func TestLoginNextNamesTheGatewayAddressOnlyOfAVerifiedStranger(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	v := tokenVerifier{token: "good", email: "robin@example.com"}
	e.h = New(Deps{Auth: e.auth, Settings: e.st, Verifier: v, Static: testShell()},
		Routes(Areas{Auth: AuthArea(AuthDeps{Auth: e.auth, Settings: e.st, Verifier: v})}))
	next := func(header, value string) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/login/next", nil)
		r.Header.Set(header, value)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		authWantStatus(t, rec, 200)
		return rec.Body.String()
	}
	const named = `"gateway_email":"robin@example.com"`
	if body := next(cfaccess.Header, "good"); !strings.Contains(body, `"mode":"own"`) || strings.Contains(body, "gateway_email") {
		t.Fatalf("own mode: %s", body)
	}
	if err := e.st.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	if body := next(cfaccess.Header, "good"); !strings.Contains(body, `"mode":"sso"`) || !strings.Contains(body, named) {
		t.Fatalf("a stranger: %s", body)
	}
	for _, h := range [][2]string{{cfaccess.Header, "forged"}, {"Cf-Access-Authenticated-User-Email", "robin@example.com"}} {
		if body := next(h[0], h[1]); strings.Contains(body, "gateway_email") {
			t.Fatalf("unverified %s: %s", h[0], body)
		}
	}
	uid, err := e.auth.CreateUser(ctx, "robin@example.com", "Robin")
	if err != nil {
		t.Fatal(err)
	}
	if body := next(cfaccess.Header, "good"); strings.Contains(body, "gateway_email") {
		t.Fatalf("a user: %s", body)
	}
	if _, err := e.db.W.ExecContext(ctx, `UPDATE users SET disabled = 1 WHERE id = ?`, uid); err != nil {
		t.Fatal(err)
	}
	if body := next(cfaccess.Header, "good"); !strings.Contains(body, named) {
		t.Fatalf("a disabled user: %s", body)
	}
}
