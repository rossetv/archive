package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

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
