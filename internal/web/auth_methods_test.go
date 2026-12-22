package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/seclog"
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
	if err := e.auth.ConfirmTOTP(ctx, uid, secret, authTOTPCode(secret, 0), 0, ""); err != nil {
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

// signedInUser is a person with no way to sign in, on a session that is not fresh.
func (e *authEnv) signedInUser(t *testing.T) (int64, *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	uid, err := e.auth.CreateUser(ctx, "robin@example.com", "Robin")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := e.auth.CreateSession(ctx, uid, auth.KindNormal, "192.0.2.9", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	return uid, &http.Cookie{Name: SessionCookie, Value: tok}
}

func (e *authEnv) ageSessions(t *testing.T, by time.Duration) {
	t.Helper()
	if _, err := e.db.W.ExecContext(context.Background(), `UPDATE sessions SET created_at = created_at - ?`, int(by.Seconds())); err != nil {
		t.Fatal(err)
	}
}

func TestSomeoneWithNoWayToSignInAddsTheFirstWithinTheHour(t *testing.T) {
	const password = `{"password":"correct horse battery"}`
	t.Run("password then code", func(t *testing.T) {
		e := newAuthEnv(t)
		_, c := e.signedInUser(t)
		e.ageSessions(t, 59*time.Minute)
		authWantStatus(t, e.do("PUT", "/api/password", password, c), http.StatusNoContent)
		rec := e.do("POST", "/api/totp/begin", "", c)
		authWantStatus(t, rec, 200)
		var begin api.TOTPBeginResponse
		authDecodeInto(t, rec, &begin)
		authWantStatus(t, e.do("POST", "/api/totp/confirm", `{"code":"`+authTOTPCode(begin.Secret, 0)+`"}`, c, authCookie(rec, totpCookie)), http.StatusNoContent)
		// With a way in, the usual proof is needed again.
		authWantStatus(t, e.do("POST", "/api/totp/begin", "", c), http.StatusForbidden)
		authWantStatus(t, e.do("PUT", "/api/password", password, c), http.StatusForbidden)
	})
	t.Run("passkey", func(t *testing.T) {
		e := newAuthEnv(t)
		_, c := e.signedInUser(t)
		authWantStatus(t, e.do("POST", "/api/passkeys/begin", "", c), 200)
	})
	t.Run("not after the hour", func(t *testing.T) {
		e := newAuthEnv(t)
		_, c := e.signedInUser(t)
		e.ageSessions(t, time.Hour+time.Second)
		for _, call := range [][3]string{{"PUT", "/api/password", password}, {"POST", "/api/totp/begin", ""}, {"POST", "/api/passkeys/begin", ""}} {
			authWantStatus(t, e.do(call[0], call[1], call[2], c), http.StatusForbidden)
		}
	})
	t.Run("not by a method that is switched off", func(t *testing.T) {
		e := newAuthEnv(t)
		_, c := e.signedInUser(t)
		e.putSignIn(t, settings.SignIn{Passkeys: true, SessionDays: 30})
		authWantStatus(t, e.do("POST", "/api/totp/begin", "", c), http.StatusForbidden)
		e.putSignIn(t, settings.SignIn{PasswordCode: true, SessionDays: 30})
		authWantStatus(t, e.do("POST", "/api/passkeys/begin", "", c), http.StatusForbidden)
	})
	t.Run("not to remove a passkey", func(t *testing.T) {
		e := newAuthEnv(t)
		uid, c := e.signedInUser(t)
		if _, err := e.db.W.ExecContext(context.Background(), `INSERT INTO passkeys (user_id, credential_id, public_key, created_at) VALUES (?, x'01', x'02', 0)`, uid); err != nil {
			t.Fatal(err)
		}
		e.putSignIn(t, settings.SignIn{PasswordCode: true, SessionDays: 30})
		authWantStatus(t, e.do("DELETE", "/api/passkeys/1", "", c), http.StatusForbidden)
	})
}

func TestOnlyASwitchedOnWayCountsAsAWayToSignIn(t *testing.T) {
	e := newAuthEnv(t)
	uid, c := e.signedInUser(t)
	ctx := context.Background()
	needs := func() bool {
		t.Helper()
		rec := e.do("GET", "/api/me", "", c)
		authWantStatus(t, rec, 200)
		return strings.Contains(rec.Body.String(), `"needs_method":true`)
	}
	if _, err := e.db.W.ExecContext(ctx, `INSERT INTO passkeys (user_id, credential_id, public_key, created_at) VALUES (?, x'01', x'02', 0)`, uid); err != nil {
		t.Fatal(err)
	}
	e.putSignIn(t, settings.SignIn{PasswordCode: true, SessionDays: 30})
	if !needs() {
		t.Error("a passkey counted with passkeys off")
	}
	if _, err := e.db.W.ExecContext(ctx, `DELETE FROM passkeys; UPDATE users SET password_hash = 'x', totp_secret_enc = x'01'`); err != nil {
		t.Fatal(err)
	}
	e.putSignIn(t, settings.SignIn{Passkeys: true, SessionDays: 30})
	if !needs() {
		t.Error("a password and code counted with them off")
	}
}

func TestAnInviteCannotBeAcceptedWithAMethodThatIsOff(t *testing.T) {
	for method, on := range map[string]settings.SignIn{
		"password": {Passkeys: true, SessionDays: 30},
		"passkey":  {PasswordCode: true, SessionDays: 30},
	} {
		e := newAuthEnv(t)
		e.putSignIn(t, on)
		token, err := e.auth.IssueInvite(context.Background(), "robin@example.com", nil, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		authWantStatus(t, e.do("POST", "/api/invites/"+token+"/accept", `{"method":"`+method+`","password":"correct horse battery"}`), http.StatusForbidden)
		if body := e.do("GET", "/api/invites/"+token, "").Body.String(); !strings.Contains(body, `"valid":true`) {
			t.Errorf("%s: the invite was used up: %s", method, body)
		}
	}
}

func TestJoiningBehindAGatewayIsWrittenToTheSecurityLog(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	token, err := e.Auth.IssueInvite(ctx, "robin@example.com", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.do("POST", "/api/invites/"+token+"/accept", `{}`), http.StatusNoContent)
	u, err := e.Auth.GetUserByEmail(ctx, "robin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	got := e.wantKind(t, seclog.UserChanged)
	_, what := logWords(got)
	if got.UserID == nil || *got.UserID != u.ID || got.Detail["email"] != "robin@example.com" || what != "Joined from an invite" {
		t.Errorf("entry = %+v, %q, want robin's joining", got, what)
	}
}

func TestAnInviteAcceptedBehindAGatewayMakesThePersonAndNoSession(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	group, err := e.auth.CreateGroup(ctx, auth.Group{Name: "Family", AllCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	token, err := e.auth.IssueNamedInvite(ctx, "Robin", "robin@example.com", []int64{group}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, SessionDays: 30}); err != nil {
		t.Fatal(err)
	}

	rec := e.do("POST", "/api/invites/"+token+"/accept", `{}`)
	authWantStatus(t, rec, http.StatusNoContent)
	if c := rec.Result().Cookies(); len(c) != 0 {
		t.Errorf("accepting set cookies: %v", c)
	}
	u, err := e.auth.GetUserByEmail(ctx, "robin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "Robin" || len(u.GroupIDs) != 1 || u.GroupIDs[0] != group || u.HasPassword || u.HasTOTP {
		t.Errorf("user = %+v, want the invite's name and group and no way to sign in", u)
	}
	if s, err := e.auth.ListSessions(ctx, u.ID); err != nil || len(s) != 0 {
		t.Errorf("sessions = %v, %v, want none", s, err)
	}
	authWantStatus(t, e.do("POST", "/api/invites/"+token+"/accept", `{}`), http.StatusNotFound)
}

func TestSetupRefusesAnEmailThatLooksMistyped(t *testing.T) {
	e := newAuthEnv(t)
	token, _, err := e.auth.EnsureSetupLink(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"alex@mailserver", "alex@example.", "alex@.com"} {
		body := `{"token":"` + token + `","name":"Alex","email":"` + email + `","method":"passkey","public_url":"https://archive.example.com"}`
		authWantStatus(t, e.do("POST", "/api/setup", body), http.StatusBadRequest)
	}
}
