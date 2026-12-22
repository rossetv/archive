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
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

const newPasswordBody = `{"password":"another long password"}`

func TestEveryRefusedCodeSaysTheLockRuleInTheSameWords(t *testing.T) {
	e := newAuthEnv(t)
	_, secret := e.passwordUser(t, "mia@example.com", "correct horse battery")
	refusal := func(email, password string) string {
		rec := e.login(t, email, password, authTOTPCode(secret, 1))
		authWantStatus(t, rec, http.StatusUnauthorized)
		var out api.Error
		authDecodeInto(t, rec, &out)
		return out.Error
	}
	unknown := refusal("nobody@example.com", "correct horse battery")
	if !strings.Contains(unknown, "After 5 wrong tries, wait 15 minutes.") {
		t.Errorf("refusal = %q", unknown)
	}
	for range 5 {
		if got := refusal("mia@example.com", "wrong horse battery"); got != unknown {
			t.Errorf("a wrong password reads %q, an unknown email %q", got, unknown)
		}
	}
	if got := refusal("mia@example.com", "correct horse battery"); got != unknown {
		t.Errorf("a locked account reads %q, an unknown email %q", got, unknown)
	}
}

func (e *fixEnv) doWithBodyAndGrant(method, path, body, grant string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set(StepupHeader, grant)
	r.RemoteAddr = "198.51.100.7:4000"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

// liveSessions returns how many of the cookies still sign someone in.
func liveSessions(e *fixEnv, cookies ...*http.Cookie) (n int) {
	for _, c := range cookies {
		if e.do("GET", "/api/me", "", c).Code == http.StatusOK {
			n++
		}
	}
	return n
}

func TestANewPasswordFromALinkEndsTheOtherSessionsButNotThisOne(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	other, sam := e.session(t, e.Sam, auth.KindNormal, true), e.session(t, e.Alex, auth.KindNormal, true)
	c, _ := e.linkSession(t, e.Sam)
	authWantStatus(t, e.do("PUT", "/api/password", newPasswordBody, c), http.StatusNoContent)
	if liveSessions(e, c) != 1 || liveSessions(e, other, e.SamCookie) != 0 {
		t.Error("want this session kept and the person's others ended")
	}
	if liveSessions(e, sam) != 1 {
		t.Error("another person's session ended")
	}
}

func TestANewPasswordFromAccountNeedsAFreshSignInOrAPasskeyCheck(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	// Sam can sign in already, so changing how takes proof.
	if _, err := e.DB.W.ExecContext(context.Background(), `UPDATE users SET password_hash = 'x', totp_secret_enc = x'01' WHERE id = ?`, e.Sam); err != nil {
		t.Fatal(err)
	}
	stale, other := e.session(t, e.Sam, auth.KindNormal, false), e.session(t, e.Sam, auth.KindNormal, false)
	authWantStatus(t, e.do("PUT", "/api/password", newPasswordBody, stale), http.StatusForbidden)

	g, nonce := e.stepUpGrant(t, e.Sam, "reset_code")
	authWantStatus(t, e.doWithBodyAndGrant("PUT", "/api/password", newPasswordBody, g, stale, nonce), http.StatusForbidden)
	g, nonce = e.stepUpGrant(t, e.Sam, "change_password")
	authWantStatus(t, e.doWithBodyAndGrant("PUT", "/api/password", newPasswordBody, g, stale, nonce), http.StatusNoContent)
	if liveSessions(e, stale) != 1 || liveSessions(e, other) != 0 {
		t.Error("want this session kept and the person's others ended")
	}
	// The check can be asked for: without a passkey that is a conflict, not an unknown action.
	authWantStatus(t, e.do("POST", "/api/stepup/begin", `{"action":"change_password"}`, stale), http.StatusConflict)
}

func TestANewPasswordFromOnesOwnLinkLetsTheCodeBeSetUpNext(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	// Sam can sign in already, so changing how takes proof.
	if _, err := e.DB.W.ExecContext(ctx, `UPDATE users SET password_hash = 'x', totp_secret_enc = x'01' WHERE id = ?`, e.Sam); err != nil {
		t.Fatal(err)
	}
	linkFor := func(uid int64) string {
		link, err := e.Auth.IssueLink(ctx, auth.LinkPasskey, &uid, nil, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}
	old := e.session(t, e.Sam, auth.KindNormal, false)
	authWantStatus(t, e.do("PUT", "/api/password?link="+linkFor(e.Alex), newPasswordBody, old), http.StatusForbidden)
	authWantStatus(t, e.do("PUT", "/api/password", newPasswordBody, old), http.StatusForbidden)
	authWantStatus(t, e.do("POST", "/api/totp/begin", "", old), http.StatusForbidden)

	link := linkFor(e.Sam)
	authWantStatus(t, e.do("PUT", "/api/password?link="+link, newPasswordBody, old), http.StatusNoContent)
	rec := e.do("POST", "/api/totp/begin?link="+link, "", old)
	authWantStatus(t, rec, http.StatusOK)
	var begin api.TOTPBeginResponse
	authDecodeInto(t, rec, &begin)
	authWantStatus(t, e.do("POST", "/api/totp/confirm", `{"code":"`+authTOTPCode(begin.Secret, 0)+`"}`, old, authCookie(rec, totpCookie)), http.StatusNoContent)
}

// The page sends someone to set a way up when told they need one, so it is told only while one would be accepted.
func TestMeAsksForAFirstWayOnlyWhileOneWouldBeAccepted(t *testing.T) {
	e := newAuthEnv(t)
	uid, c := e.signedInUser(t)
	needs := func(c *http.Cookie) bool {
		t.Helper()
		rec := e.do("GET", "/api/me", "", c)
		authWantStatus(t, rec, 200)
		return strings.Contains(rec.Body.String(), `"needs_method":true`)
	}
	if !needs(c) {
		t.Fatal("not asked while the session is young")
	}
	e.ageSessions(t, time.Hour+time.Second)
	if needs(c) {
		t.Error("asked after the hour, when adding one is refused")
	}
	for name, kind := range map[string]string{"fresh sign-in": auth.KindNormal, "recovery": auth.KindRecovery} {
		tok, err := e.auth.CreateSession(context.Background(), uid, kind, "192.0.2.9", "test", kind == auth.KindNormal)
		if err != nil {
			t.Fatal(err)
		}
		e.ageSessions(t, 2*time.Hour)
		if !needs(&http.Cookie{Name: SessionCookie, Value: tok}) {
			t.Errorf("%s: not asked, though adding one is allowed", name)
		}
	}
}

func TestACodeSetUpThroughOnesOwnLinkLetsThePasswordBeSetNext(t *testing.T) {
	// Sam has no way to sign in and signed in too long ago to add one without the link.
	for name, c := range map[string]struct {
		meanwhile string
		fresh     bool
	}{
		"live link":              {"", true},
		"link spent meanwhile":   {`UPDATE links SET used_at = 1`, false},
		"link expired meanwhile": {`UPDATE links SET expires_at = 1`, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFixEnv(t, nil, nil)
			link, err := e.Auth.IssueLink(context.Background(), auth.LinkPasskey, &e.Sam, nil, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			old := e.session(t, e.Sam, auth.KindNormal, false)
			if _, err := e.DB.W.Exec(`UPDATE sessions SET created_at = created_at - 7200`); err != nil {
				t.Fatal(err)
			}
			rec := e.do("POST", "/api/totp/begin?link="+link, "", old)
			authWantStatus(t, rec, http.StatusOK)
			var begin api.TOTPBeginResponse
			authDecodeInto(t, rec, &begin)
			if c.meanwhile != "" {
				if _, err := e.DB.W.Exec(c.meanwhile); err != nil {
					t.Fatal(err)
				}
			}
			authWantStatus(t, e.do("POST", "/api/totp/confirm", `{"code":"`+authTOTPCode(begin.Secret, 0)+`"}`, old, authCookie(rec, totpCookie)), http.StatusNoContent)

			if asked := strings.Contains(e.do("GET", "/api/me", "", old).Body.String(), `"needs_method":true`); asked != c.fresh {
				t.Errorf("asked for the password = %v, want %v", asked, c.fresh)
			}
			want := http.StatusForbidden
			if c.fresh {
				want = http.StatusNoContent
				authWantStatus(t, e.do("GET", "/api/passkey-link/"+link, ""), http.StatusNotFound)
			}
			authWantStatus(t, e.do("PUT", "/api/password", newPasswordBody, old), want)
		})
	}
}

func TestNoPasswordIsSetWhilePasswordSignInIsOffExceptInRecovery(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	cfg, err := e.Settings.SignIn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PasswordCode = false
	if err := e.Settings.Put(ctx, settings.KeySignIn, cfg); err != nil {
		t.Fatal(err)
	}
	fresh := e.session(t, e.Sam, auth.KindNormal, true)
	authWantStatus(t, e.do("PUT", "/api/password", newPasswordBody, fresh), http.StatusForbidden)
	rc := e.session(t, e.Sam, auth.KindRecovery, false)
	authWantStatus(t, e.do("PUT", "/api/password", newPasswordBody, rc), http.StatusNoContent)
}

func TestTheLinkPageAndAccountSayWhatThePersonCanUse(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	link, err := e.Auth.IssueLink(ctx, auth.LinkPasskey, &e.Sam, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var info api.PasskeyLinkInfoResponse
	authDecodeInto(t, e.do("GET", "/api/passkey-link/"+link, ""), &info)
	if !info.Passkeys || !info.PasswordCode {
		t.Errorf("link info = %+v, want both methods", info)
	}

	has := func() api.PasskeysResponse {
		var out api.PasskeysResponse
		authDecodeInto(t, e.do("GET", "/api/passkeys", "", e.SamCookie), &out)
		return out
	}
	if got := has(); got.HasPassword || got.HasCode {
		t.Errorf("before: %+v", got)
	}
	if err := e.Auth.SetPassword(ctx, e.Sam, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if got := has(); !got.HasPassword || got.HasCode {
		t.Errorf("with a password only: %+v", got)
	}
}

// Only a young sign-in may add a first way in, so the page has to say what an old one cannot do.
func TestAnOldSignInWithNoWayToSignInAgainIsSaidToTheirOwnAccountOnly(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	c := e.session(t, e.Sam, auth.KindNormal, false)
	noWayIn := func() bool {
		var out api.PasskeysResponse
		authDecodeInto(t, e.do("GET", "/api/passkeys", "", c), &out)
		return out.NoWayIn
	}
	if noWayIn() {
		t.Error("a sign-in young enough to add a first way in was told there is none")
	}
	if _, err := e.DB.W.Exec(`UPDATE sessions SET created_at = created_at - ?`, int64(2*limits.RecoverySessionTTL/time.Second)); err != nil {
		t.Fatal(err)
	}
	if !noWayIn() {
		t.Error("an old sign-in with no passkey or password was not told")
	}
	if err := e.Auth.SetPassword(ctx, e.Sam, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if !noWayIn() {
		t.Error("a password without a code is no way in yet")
	}
	if _, err := e.DB.W.Exec(`UPDATE users SET totp_secret_enc = x'01' WHERE id = ?`, e.Sam); err != nil {
		t.Fatal(err)
	}
	if noWayIn() {
		t.Error("someone with a password and a code was told there is no way in")
	}
}

// A passkey made for the address Archive has left signs nobody in.
func TestAPasskeyForAnotherAddressDoesNotCountAsAWayIn(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	c := e.session(t, e.Sam, auth.KindNormal, true)
	needs := func(host string) bool {
		if _, err := e.DB.W.Exec(`INSERT OR REPLACE INTO passkeys (user_id, credential_id, public_key, created_at, host) VALUES (?, x'01', x'02', 1, ?)`, e.Sam, host); err != nil {
			t.Fatal(err)
		}
		var out api.MeResponse
		authDecodeInto(t, e.do("GET", "/api/me", "", c), &out)
		return out.NeedsMethod
	}
	if !needs("old.example.com") {
		t.Error("a passkey for another address was counted")
	}
	if needs("archive.example.com") {
		t.Error("a passkey for this address was not counted")
	}
	// Its address was never recorded, so it may well work here.
	if needs("") {
		t.Error("a passkey of unknown address was not counted")
	}
}
