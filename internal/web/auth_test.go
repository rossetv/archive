package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/settings"
)

const authTestURL = "https://archive.example.com"

// authTestSealer keeps a sealed value bound to its purpose, like the real one.
type authTestSealer struct{}

func (authTestSealer) Seal(n string, p []byte) ([]byte, error) {
	return append([]byte(n+":"), p...), nil
}
func (authTestSealer) Open(n string, c []byte) ([]byte, error) {
	if !bytes.HasPrefix(c, []byte(n+":")) {
		return nil, errors.New("wrong purpose")
	}
	return c[len(n)+1:], nil
}

type authEnv struct {
	db     *db.DB
	auth   *auth.Service
	st     *settings.Store
	health *health.Registry
	h      http.Handler
}

func newAuthEnv(t *testing.T) *authEnv {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	e := &authEnv{db: d, auth: &auth.Service{DB: d, Sealer: authTestSealer{}}, st: settings.New(d), health: health.New()}
	if err := e.st.Put(ctx, settings.KeyPublicURL, authTestURL); err != nil {
		t.Fatal(err)
	}
	deps := AuthDeps{Auth: e.auth, Settings: e.st, Passkeys: &passkey.Service{DB: d, Auth: e.auth, PublicURL: e.st.PublicURL}}
	reg := Routes(Areas{
		Session: SessionArea(SessionDeps{AuthDeps: deps, Health: e.health, ActivityCount: func(context.Context, authz.Principal) (int, error) { return 3, nil }}),
		Auth:    AuthArea(deps),
		Library: func(r *Registry) {
			r.Handle("GET", "/api/other", 0, func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, map[string]string{"ok": "yes"}) })
		},
	})
	e.h = New(Deps{Auth: e.auth, Settings: e.st, Verifier: noVerifier{}, Static: testShell()}, reg)
	return e
}

func (e *authEnv) do(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("Origin", "https://archive.example.com")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

func authCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func authWantStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body)
	}
}

func authDecodeInto(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	dec := json.NewDecoder(rec.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("response does not fit the contract: %v", err)
	}
}

// authShape describes the keys and value kinds of a JSON value down to depth.
func authShape(v any, depth int) string {
	switch x := v.(type) {
	case map[string]any:
		if depth == 0 {
			return "object"
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			parts = append(parts, k+":"+authShape(x[k], depth-1))
		}
		return "{" + strings.Join(parts, ",") + "}"
	case []any:
		if len(x) == 0 || depth == 0 {
			return "array"
		}
		return "[" + authShape(x[0], depth-1) + "]"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// authSameShape checks the response has the keys of the contract's example.
func authSameShape(t *testing.T, rec *httptest.ResponseRecorder, golden string, depth int) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "api", "testdata", golden))
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %s", rec.Body)
	}
	if authShape(got, depth) != authShape(want, depth) {
		t.Fatalf("shape differs from %s:\n got  %s\n want %s", golden, authShape(got, depth), authShape(want, depth))
	}
}

func authTOTPCode(secret string, stepOffset int64) string {
	c, _ := hotp.GenerateCodeCustom(secret, uint64(time.Now().Unix()/30+stepOffset), hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	return c
}

// passwordUser makes a user who can sign in with a password and code; the
// code for the next step is the first one accepted.
func (e *authEnv) passwordUser(t *testing.T, email, password string) (int64, string) {
	t.Helper()
	ctx := context.Background()
	uid, err := e.auth.CreateUser(ctx, email, "Mia Moreno")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.auth.SetPassword(ctx, uid, password); err != nil {
		t.Fatal(err)
	}
	secret, _, err := e.auth.BeginTOTP(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.auth.ConfirmTOTP(ctx, uid, secret, authTOTPCode(secret, 0), 0, ""); err != nil {
		t.Fatal(err)
	}
	return uid, secret
}

// login runs both password steps and returns the second answer.
func (e *authEnv) login(t *testing.T, email, password, code string) *httptest.ResponseRecorder {
	t.Helper()
	first := e.do("POST", "/api/login/password", fmt.Sprintf(`{"email":%q,"password":%q}`, email, password))
	authWantStatus(t, first, 200)
	var lr api.LoginResponse
	authDecodeInto(t, first, &lr)
	return e.do("POST", "/api/login/code", fmt.Sprintf(`{"ticket":%q,"code":%q}`, lr.Ticket, code))
}

func TestPasswordSignInTakesTwoStepsAndSetsAHardenedCookie(t *testing.T) {
	e := newAuthEnv(t)
	_, secret := e.passwordUser(t, "mia@example.com", "correct horse battery")

	first := e.do("POST", "/api/login/password", `{"email":"mia@example.com","password":"correct horse battery"}`)
	authWantStatus(t, first, 200)
	authSameShape(t, first, "login.json", 2)
	if authCookie(first, SessionCookie) != nil {
		t.Fatal("the password step must not sign anyone in")
	}

	rec := e.login(t, "mia@example.com", "correct horse battery", authTOTPCode(secret, 1))
	authWantStatus(t, rec, 200)
	authSameShape(t, rec, "login_done.json", 2)
	c := authCookie(rec, SessionCookie)
	if c == nil || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
		t.Fatalf("session cookie is not hardened: %+v", c)
	}
	me := e.do("GET", "/api/me", "", c)
	authWantStatus(t, me, 200)
	if !strings.Contains(me.Body.String(), "mia@example.com") {
		t.Fatalf("me: %s", me.Body)
	}
}

func TestSignInNeverTellsAWrongPasswordFromAWrongCodeOrAnUnknownEmail(t *testing.T) {
	e := newAuthEnv(t)
	_, secret := e.passwordUser(t, "mia@example.com", "correct horse battery")
	wrongPass := e.login(t, "mia@example.com", "wrong horse battery", authTOTPCode(secret, 1))
	wrongCode := e.login(t, "mia@example.com", "correct horse battery", "000000")
	unknown := e.login(t, "nobody@example.com", "whatever whatever", "000000")
	for _, rec := range []*httptest.ResponseRecorder{wrongPass, wrongCode, unknown} {
		authWantStatus(t, rec, http.StatusUnauthorized)
		if rec.Body.String() != wrongPass.Body.String() || authCookie(rec, SessionCookie) != nil {
			t.Fatalf("failures differ or signed in: %s", rec.Body)
		}
	}
}

func TestFiveWrongPasswordsLockTheAccountEvenForTheRightOnes(t *testing.T) {
	e := newAuthEnv(t)
	_, secret := e.passwordUser(t, "mia@example.com", "correct horse battery")
	for range 5 {
		authWantStatus(t, e.login(t, "mia@example.com", "wrong horse battery", authTOTPCode(secret, 1)), http.StatusUnauthorized)
	}
	rec := e.login(t, "mia@example.com", "correct horse battery", authTOTPCode(secret, 1))
	authWantStatus(t, rec, http.StatusUnauthorized)
	if authCookie(rec, SessionCookie) != nil {
		t.Fatal("a locked account was signed in")
	}
}

func TestAnAuthenticatorCodeWorksOnlyOnce(t *testing.T) {
	e := newAuthEnv(t)
	_, secret := e.passwordUser(t, "mia@example.com", "correct horse battery")
	code := authTOTPCode(secret, 1)
	authWantStatus(t, e.login(t, "mia@example.com", "correct horse battery", code), 200)
	authWantStatus(t, e.login(t, "mia@example.com", "correct horse battery", code), http.StatusUnauthorized)
}

func TestPostsNeedTheForgeryHeader(t *testing.T) {
	e := newAuthEnv(t)
	r := httptest.NewRequest("POST", "/api/login/password", strings.NewReader(`{"email":"a@example.com","password":"x"}`))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	authWantStatus(t, rec, http.StatusForbidden)
}

func TestExpiredOrForeignTicketsAreRefused(t *testing.T) {
	e := newAuthEnv(t)
	for _, ticket := range []string{"", "!!", "bm90LXNlYWxlZA"} {
		rec := e.do("POST", "/api/login/code", fmt.Sprintf(`{"ticket":%q,"code":"123456"}`, ticket))
		authWantStatus(t, rec, http.StatusUnauthorized)
	}
}

func TestFirstRunSetupCreatesTheAdminOnce(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	token, created, err := e.auth.EnsureSetupLink(ctx)
	if err != nil || !created {
		t.Fatal(err, created)
	}
	info := e.do("GET", "/api/setup/"+token, "")
	authWantStatus(t, info, 200)
	authSameShape(t, info, "setup_info.json", 2)

	body := fmt.Sprintf(`{"token":%q,"name":"Alex Moreno","email":"alex@example.com","method":"password","password":"correct horse battery"}`, token)
	rec := e.do("POST", "/api/setup", body)
	authWantStatus(t, rec, 200)
	authSameShape(t, rec, "enrol_totp.json", 3)
	var out api.EnrolResponse
	authDecodeInto(t, rec, &out)
	c := authCookie(rec, SessionCookie)
	if c == nil || out.TOTP == nil {
		t.Fatalf("setup did not sign in with an enrolment: %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "correct horse") {
		t.Fatal("the password came back")
	}

	// The secret is held for the confirm call; a wrong code fails, the right one stores it.
	totpC := authCookie(rec, totpCookie)
	authWantStatus(t, e.do("POST", "/api/totp/confirm", `{"code":"000000"}`, c, totpC), http.StatusBadRequest)
	authWantStatus(t, e.do("POST", "/api/totp/confirm", fmt.Sprintf(`{"code":%q}`, authTOTPCode(out.TOTP.Secret, 0)), c, totpC), http.StatusNoContent)
	authWantStatus(t, e.login(t, "alex@example.com", "correct horse battery", authTOTPCode(out.TOTP.Secret, 1)), 200)

	me := e.do("GET", "/api/me", "", c)
	var mr api.MeResponse
	authDecodeInto(t, me, &mr)
	if !mr.AllCollections || len(mr.User.Groups) != 1 || mr.User.Groups[0] != "Admins" || !slices.Contains(mr.Perms, "manage_settings") {
		t.Fatalf("first user is not an admin: %s", me.Body)
	}

	authWantStatus(t, e.do("POST", "/api/setup", body), http.StatusConflict)
	again := e.do("GET", "/api/setup/"+token, "")
	if !strings.Contains(again.Body.String(), `"valid":false`) {
		t.Fatalf("a used link still looks valid: %s", again.Body)
	}
}

func TestSetupWithAPasskeyReturnsRegistrationOptionsForAFreshSession(t *testing.T) {
	e := newAuthEnv(t)
	token, _, _ := e.auth.EnsureSetupLink(context.Background())
	rec := e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"passkey"}`, token))
	authWantStatus(t, rec, 200)
	authSameShape(t, rec, "enrol.json", 1)
	var out api.EnrolResponse
	authDecodeInto(t, rec, &out)
	if out.Passkey == nil || out.Passkey.Ceremony == "" || !strings.Contains(string(out.Passkey.Options), `"publicKey"`) {
		t.Fatalf("no registration options: %s", rec.Body)
	}
	c := authCookie(rec, SessionCookie)
	// The first passkey rides on the fresh sign-in; once there is one, another session needs proof.
	authWantStatus(t, e.do("POST", "/api/passkeys/begin", "", c), 200)
	old, err := e.auth.CreateSession(context.Background(), 1, auth.KindNormal, "192.0.2.1", "t", false)
	if err != nil {
		t.Fatal(err)
	}
	stale := &http.Cookie{Name: SessionCookie, Value: old}
	authWantStatus(t, e.do("POST", "/api/passkeys/begin", "", stale), 200)
	if _, err := e.db.W.Exec(`INSERT INTO passkeys (user_id, credential_id, public_key, created_at) VALUES (1, x'01', x'02', 0)`); err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.do("POST", "/api/passkeys/begin", "", stale), http.StatusForbidden)
}

func TestSetupRejectsBadInput(t *testing.T) {
	e := newAuthEnv(t)
	token, _, _ := e.auth.EnsureSetupLink(context.Background())
	for name, body := range map[string]string{
		"short password": fmt.Sprintf(`{"token":%q,"name":"A","email":"a@example.com","method":"password","password":"short"}`, token),
		"bad email":      fmt.Sprintf(`{"token":%q,"name":"A","email":"nope","method":"passkey"}`, token),
		"unknown method": fmt.Sprintf(`{"token":%q,"name":"A","email":"a@example.com","method":"sms"}`, token),
		"not json":       `nope`,
	} {
		if rec := e.do("POST", "/api/setup", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, rec.Code)
		}
	}
	authWantStatus(t, e.do("POST", "/api/setup", `{"token":"wrong","name":"A","email":"a@example.com","method":"passkey"}`), http.StatusNotFound)
}

func TestInviteIsAcceptedOnceAndSignsTheInviteeIn(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	token, err := e.auth.IssueInvite(ctx, "mia@example.com", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	info := e.do("GET", "/api/invites/"+token, "")
	authWantStatus(t, info, 200)
	authSameShape(t, info, "invite_info.json", 2)
	rec := e.do("POST", "/api/invites/"+token+"/accept", `{"method":"password","password":"correct horse battery"}`)
	authWantStatus(t, rec, 200)
	if authCookie(rec, SessionCookie) == nil {
		t.Fatal("not signed in")
	}
	authWantStatus(t, e.do("POST", "/api/invites/"+token+"/accept", `{"method":"passkey"}`), http.StatusNotFound)
	if !strings.Contains(e.do("GET", "/api/invites/"+token, "").Body.String(), `"valid":false`) {
		t.Fatal("a used invite still looks valid")
	}
}

func TestNextOnlyEverNamesAPathOnThisSite(t *testing.T) {
	good := "/oauth/authorize?client_id=c&redirect_uri=https%3A%2F%2Fapp.example%2Fcb"
	if SafeNext(good) != good {
		t.Fatal("the authorize path was refused")
	}
	for _, bad := range []string{
		"", "https://evil.example/", "//evil.example/", "/\\evil.example", "\\\\evil.example", "///evil.example",
		"javascript:alert(1)", "evil.example", "/ok\r\nSet-Cookie: x=1", "/%0d%0a", "http:evil.example", "/\t/evil.example",
	} {
		if got := SafeNext(bad); got != "" && bad != "/%0d%0a" {
			t.Errorf("SafeNext(%q) = %q", bad, got)
		}
	}
	e := newAuthEnv(t)
	for q, want := range map[string]string{"next=" + "%2F%2Fevil.example": "/", "next=https%3A%2F%2Fevil.example": "/", "": "/", "next=%2Fdocs": "/docs"} {
		var got map[string]any
		rec := e.do("GET", "/api/login/next?"+q, "")
		authDecodeInto(t, rec, &got)
		if got["next"] != want {
			t.Errorf("?%s -> %q, want %q", q, got["next"], want)
		}
	}
}

func TestPasskeysAreListedInTheContractShape(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	uid, _ := e.passwordUser(t, "mia@example.com", "correct horse battery")
	other, _ := e.auth.CreateUser(ctx, "sam@example.com", "Sam")
	err := e.db.Write(ctx, func(tx *sql.Tx) error {
		for i, row := range []struct {
			user int64
			name string
			used any
		}{{uid, "Laptop", 1700000000}, {uid, "Key", nil}, {other, "Sam's key", nil}} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO passkeys (user_id, credential_id, public_key, name, created_at, last_used) VALUES (?, ?, 'k', ?, 1700000000, ?)`,
				row.user, fmt.Sprintf("cred-%d", i), row.name, row.used); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := e.auth.CreateSession(ctx, uid, auth.KindNormal, "192.0.2.1", "t", true)
	c := &http.Cookie{Name: SessionCookie, Value: tok}
	rec := e.do("GET", "/api/passkeys", "", c)
	authWantStatus(t, rec, 200)
	authSameShape(t, rec, "passkeys.json", 3)
	var out api.PasskeysResponse
	authDecodeInto(t, rec, &out)
	if len(out.Passkeys) != 2 || out.Passkeys[0].AddedAt != "2023-11-14T22:13:20Z" || out.Passkeys[0].LastUsedAt == "" || out.Passkeys[1].LastUsedAt != "" {
		t.Fatalf("passkeys: %+v", out)
	}
	authWantStatus(t, e.do("DELETE", "/api/passkeys/3", "", c), http.StatusNotFound) // Sam's
	authWantStatus(t, e.do("DELETE", "/api/passkeys/1", "", c), http.StatusNoContent)
}

func TestStepUpNeedsAPasskeyAndABrowserThatBeganIt(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	uid, _ := e.passwordUser(t, "mia@example.com", "correct horse battery")
	tok, _ := e.auth.CreateSession(ctx, uid, auth.KindNormal, "192.0.2.1", "t", false)
	c := &http.Cookie{Name: SessionCookie, Value: tok}
	authWantStatus(t, e.do("POST", "/api/stepup/begin", `{"action":"empty_trash"}`, c), http.StatusConflict)
	authWantStatus(t, e.do("POST", "/api/stepup/begin", `{"action":"format_disk"}`, c), http.StatusBadRequest)
	// A finish with no matching nonce cookie never reaches the passkey check.
	authWantStatus(t, e.do("POST", "/api/stepup/finish", `{"ceremony":"abc","credential":{}}`, c), http.StatusBadRequest)
	authWantStatus(t, e.do("POST", "/api/stepup/finish", `{"ceremony":"abc","credential":{}}`, c, &http.Cookie{Name: StepupCookie, Value: "other"}), http.StatusBadRequest)
}

func TestSessionsAreListedAndOnlyTheOwnerCanEndThem(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	mia, _ := e.passwordUser(t, "mia@example.com", "correct horse battery")
	sam, _ := e.auth.CreateUser(ctx, "sam@example.com", "Sam")
	t1, _ := e.auth.CreateSession(ctx, mia, auth.KindNormal, "192.0.2.1", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Gecko/20100101 Firefox/120.0", false)
	t2, _ := e.auth.CreateSession(ctx, mia, auth.KindNormal, "192.0.2.2", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit Version/17.0 Safari/605.1.15", false)
	ts, _ := e.auth.CreateSession(ctx, sam, auth.KindNormal, "192.0.2.3", "t", false)
	c1 := &http.Cookie{Name: SessionCookie, Value: t1}
	rec := e.do("GET", "/api/sessions", "", c1)
	authWantStatus(t, rec, 200)
	authSameShape(t, rec, "sessions.json", 3)
	var out api.SessionsResponse
	authDecodeInto(t, rec, &out)
	if len(out.Sessions) != 2 || !out.Sessions[1].Current || out.Sessions[0].Current || out.Sessions[1].Device != "Firefox on macOS" || out.Sessions[0].Device != "Safari on iPhone" {
		t.Fatalf("sessions: %+v", out.Sessions)
	}
	sams, _ := e.auth.ListSessions(ctx, sam)
	authWantStatus(t, e.do("DELETE", fmt.Sprintf("/api/sessions/%d", sams[0].ID), "", c1), http.StatusNotFound)
	authWantStatus(t, e.do("DELETE", fmt.Sprintf("/api/sessions/%d", out.Sessions[0].ID), "", c1), http.StatusNoContent)
	authWantStatus(t, e.do("GET", "/api/me", "", &http.Cookie{Name: SessionCookie, Value: t2}), http.StatusUnauthorized)
	authWantStatus(t, e.do("GET", "/api/me", "", &http.Cookie{Name: SessionCookie, Value: ts}), 200)
}

func TestSignOutEndsTheSessionAndClearsTheCookie(t *testing.T) {
	e := newAuthEnv(t)
	uid, _ := e.passwordUser(t, "mia@example.com", "correct horse battery")
	tok, _ := e.auth.CreateSession(context.Background(), uid, auth.KindNormal, "192.0.2.1", "t", false)
	c := &http.Cookie{Name: SessionCookie, Value: tok}
	rec := e.do("POST", "/api/logout", "", c)
	authWantStatus(t, rec, http.StatusNoContent)
	if got := authCookie(rec, SessionCookie); got == nil || got.MaxAge >= 0 {
		t.Fatalf("cookie not cleared: %+v", got)
	}
	// Chrome holds an answer with this header back, for minutes if its cache is large.
	if got := rec.Header().Get("Clear-Site-Data"); got != "" {
		t.Fatalf("sign-out waits for the cache: Clear-Site-Data = %q", got)
	}
	authWantStatus(t, e.do("GET", "/api/me", "", c), http.StatusUnauthorized)
	authWantStatus(t, e.do("POST", "/api/logout", "", c), http.StatusUnauthorized)
	// The browser keeps page pictures on disk, where the next person at this computer could look.
	cleared := e.do("POST", "/api/logout/cache", "")
	authWantStatus(t, cleared, http.StatusNoContent)
	if got := cleared.Header().Get("Clear-Site-Data"); got != `"cache"` {
		t.Fatalf("Clear-Site-Data = %q", got)
	}
}

func TestMeCarriesWarningsOnlyForAdminsAndTheModeName(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	if _, err := e.db.W.ExecContext(ctx, `INSERT INTO collections (name) VALUES ('Household')`); err != nil {
		t.Fatal(err)
	}
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	rec := e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex Moreno","email":"alex@example.com","method":"passkey"}`, token))
	admin := authCookie(rec, SessionCookie)
	e.health.Set(health.Mail, false, "Can't connect")
	me := e.do("GET", "/api/me", "", admin)
	authSameShape(t, me, "me.json", 3)
	var mr api.MeResponse
	authDecodeInto(t, me, &mr)
	if mr.Mode != "own" || mr.ActivityCount != 3 || len(mr.Warnings) != 1 || mr.Warnings[0].Summary != "Email inbox can't connect" || mr.User.Initials != "AM" {
		t.Fatalf("me: %+v", mr)
	}

	guest, _ := e.auth.CreateUser(ctx, "sam@example.com", "Sam")
	tok, _ := e.auth.CreateSession(ctx, guest, auth.KindNormal, "192.0.2.1", "t", false)
	var gm api.MeResponse
	authDecodeInto(t, e.do("GET", "/api/me", "", &http.Cookie{Name: SessionCookie, Value: tok}), &gm)
	if len(gm.Warnings) != 0 {
		t.Fatalf("a non-admin sees warnings: %+v", gm.Warnings)
	}

	if err := e.st.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare}); err != nil {
		t.Fatal(err)
	}
	// Cloudflare mode: Access signs people in, so Archive's own sign-in is closed.
	authWantStatus(t, e.do("POST", "/api/login/password", `{"email":"a@example.com","password":"x"}`), http.StatusNotFound)
	authWantStatus(t, e.do("POST", "/api/login/passkey/begin", ""), http.StatusNotFound)
}

func TestRecoverySessionReachesOnlyTheRoutesThatRegainSignIn(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	authWantStatus(t, e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"passkey"}`, token)), 200)
	link, err := e.auth.IssueRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rec := e.do("POST", "/api/recovery/"+link, "")
	authWantStatus(t, rec, 200)
	c := authCookie(rec, SessionCookie)
	if c == nil {
		t.Fatal("no recovery session")
	}
	authWantStatus(t, e.do("POST", "/api/recovery/"+link, ""), http.StatusNotFound) // one use

	for _, ok := range []struct{ method, path, body string }{
		{"GET", "/api/me", ""},
		{"GET", "/api/passkeys", ""},
		{"GET", "/api/sessions", ""},
		{"POST", "/api/passkeys/begin", ""},
		{"POST", "/api/totp/begin", ""},
		{"PUT", "/api/password", `{"password":"a long enough password"}`},
	} {
		if r := e.do(ok.method, ok.path, ok.body, c); r.Code != 200 && r.Code != 204 {
			t.Errorf("%s %s: %d %s", ok.method, ok.path, r.Code, r.Body)
		}
	}
	for _, no := range []struct{ method, path, body string }{
		{"GET", "/api/other", ""},
		{"POST", "/api/stepup/begin", `{"action":"empty_trash"}`},
	} {
		if r := e.do(no.method, no.path, no.body, c); r.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d, want 403", no.method, no.path, r.Code)
		}
	}
	authWantStatus(t, e.do("POST", "/api/logout", "", c), http.StatusNoContent)
	authWantStatus(t, e.do("GET", "/api/me", "", c), http.StatusUnauthorized)
}

func TestPasswordChangeNeedsARecentSignIn(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	uid, _ := e.passwordUser(t, "mia@example.com", "correct horse battery")
	old, _ := e.auth.CreateSession(ctx, uid, auth.KindNormal, "192.0.2.1", "t", false)
	fresh, _ := e.auth.CreateSession(ctx, uid, auth.KindNormal, "192.0.2.1", "t", true)
	body := `{"password":"another long password"}`
	authWantStatus(t, e.do("PUT", "/api/password", body, &http.Cookie{Name: SessionCookie, Value: old}), http.StatusForbidden)
	authWantStatus(t, e.do("PUT", "/api/password", `{"password":"short"}`, &http.Cookie{Name: SessionCookie, Value: fresh}), http.StatusBadRequest)
	authWantStatus(t, e.do("PUT", "/api/password", body, &http.Cookie{Name: SessionCookie, Value: fresh}), http.StatusNoContent)
}

func TestANewPasswordSaysHowManyClaudeConnectionsStay(t *testing.T) {
	e := newAuthEnv(t)
	uid, _ := e.passwordUser(t, "mia@example.com", "correct horse battery")
	if _, err := e.auth.DB.W.Exec(`INSERT INTO oauth_clients (client_id, name, redirect_uris, created_at) VALUES ('c1', 'Claude', '[]', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.auth.DB.W.Exec(`INSERT INTO oauth_tokens (kind, token_hash, family_id, client_id, user_id, expires_at)
		VALUES ('refresh', 'h', 'f', 'c1', ?, ?)`, uid, int64(1)<<40); err != nil {
		t.Fatal(err)
	}
	fresh, _ := e.auth.CreateSession(context.Background(), uid, auth.KindNormal, "192.0.2.1", "t", true)
	rec := e.do("PUT", "/api/password", `{"password":"another long password"}`, &http.Cookie{Name: SessionCookie, Value: fresh})
	authWantStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"claude_connections":1}` {
		t.Errorf("answer = %s", got)
	}
}

// The sweep rows must run against the real routes, not name routes that are missing.
func TestAuthSweepRowsMatchTheRoutesAndHold(t *testing.T) {
	f := newSweepFixture(t)
	f.Auth.Sealer = authTestSealer{}
	deps := AuthDeps{Auth: f.Auth, Settings: f.Settings, Passkeys: &passkey.Service{DB: f.DB, Auth: f.Auth, PublicURL: f.Settings.PublicURL}}
	reg := Routes(Areas{Session: SessionArea(SessionDeps{AuthDeps: deps}), Auth: AuthArea(deps)})
	table := append(append([]sweepCase{}, sweepSession...), sweepAuth...)
	if missing, stale := uncovered(reg.Routes(), table); len(missing)+len(stale) > 0 {
		t.Fatalf("routes without a row: %v; rows without a route: %v", missing, stale)
	}
	if bad := runSweep(f, newSweepServer(f, reg), table); len(bad) > 0 {
		t.Fatal(strings.Join(bad, "\n"))
	}
}

func TestSetupWhosePasskeyCannotStartStillSignsTheNewAdminIn(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	if err := e.st.Put(ctx, settings.KeyPublicURL, "not an address"); err != nil {
		t.Fatal(err)
	}
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	rec := e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"passkey"}`, token))
	authWantStatus(t, rec, http.StatusConflict)
	c := authCookie(rec, SessionCookie)
	if c == nil {
		t.Fatal("the link is spent and the new admin has no session")
	}
	authWantStatus(t, e.do("GET", "/api/me", "", c), 200)
}

func TestSetupSavesThePublicAddressSoAPasskeyCanBegin(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	if err := e.st.Put(ctx, settings.KeyPublicURL, ""); err != nil {
		t.Fatal(err)
	}
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	rec := e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"passkey","public_url":"https://archive.example.com/"}`, token))
	authWantStatus(t, rec, 200)
	var out api.EnrolResponse
	authDecodeInto(t, rec, &out)
	if out.Passkey == nil {
		t.Fatalf("no passkey options: %s", rec.Body)
	}
	if u, _ := e.st.PublicURL(ctx); u != "https://archive.example.com" {
		t.Fatalf("saved address %q", u)
	}
	authWantStatus(t, e.do("POST", "/api/passkeys/begin", "", authCookie(rec, SessionCookie)), 200)
}

func TestSetupWithABadPublicAddressIsRefusedAndKeepsTheLink(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	if err := e.st.Put(ctx, settings.KeyPublicURL, ""); err != nil {
		t.Fatal(err)
	}
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	for _, bad := range []string{"", "archive.example.com", "http://archive.example.com", "https://archive.example.com/app", "ftp://example.com"} {
		body := fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"passkey","public_url":%q}`, token, bad)
		authWantStatus(t, e.do("POST", "/api/setup", body), http.StatusBadRequest)
	}
	if users, _ := e.auth.ListUsers(ctx); len(users) != 0 {
		t.Fatal("a refused setup created a user")
	}
	authWantStatus(t, e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"passkey","public_url":"http://localhost:8080"}`, token)), 200)
}

func TestPasswordSetupWithoutAPublicAddressSucceeds(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	if err := e.st.Put(ctx, settings.KeyPublicURL, ""); err != nil {
		t.Fatal(err)
	}
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	rec := e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"password","password":"correct horse battery"}`, token))
	authWantStatus(t, rec, 200)
	if authCookie(rec, SessionCookie) == nil {
		t.Fatal("no session")
	}
	if u, _ := e.st.PublicURL(ctx); u != "" {
		t.Fatalf("an address appeared: %q", u)
	}
}

func TestPasskeySetupWithoutAnyPublicAddressIsRefusedAndKeepsTheLink(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	if err := e.st.Put(ctx, settings.KeyPublicURL, ""); err != nil {
		t.Fatal(err)
	}
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	authWantStatus(t, e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"passkey"}`, token)), http.StatusBadRequest)
	authWantStatus(t, e.do("GET", "/api/setup/"+token, ""), 200)
	if users, _ := e.auth.ListUsers(ctx); len(users) != 0 {
		t.Fatal("a refused setup created a user")
	}
}

func TestSetupSignsTheAdminInWhenSavingTheAddressFails(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	if err := e.st.Put(ctx, settings.KeyPublicURL, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.ExecContext(ctx, `CREATE TRIGGER no_public_url BEFORE INSERT ON settings
		BEGIN SELECT RAISE(ABORT, 'refused'); END; 
		`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.ExecContext(ctx, `CREATE TRIGGER no_public_url_update BEFORE UPDATE ON settings
		BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	rec := e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"password","password":"correct horse battery","public_url":"https://archive.example.com"}`, token))
	authWantStatus(t, rec, 200)
	c := authCookie(rec, SessionCookie)
	if c == nil {
		t.Fatal("the link is spent and the new admin has no session")
	}
	authWantStatus(t, e.do("GET", "/api/me", "", c), 200)
}

func TestSetupOverPlainHTTPOffLoopbackIsRefusedAndKeepsTheLink(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	token, _, _ := e.auth.EnsureSetupLink(ctx)
	body := fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"password","password":"correct horse battery"}`, token)
	post := func(host string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://"+host+"/api/setup", strings.NewReader(body))
		r.Header.Set(CSRFHeader, "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		return rec
	}
	rec := post("192.168.1.20:8080")
	authWantStatus(t, rec, 400)
	if !strings.Contains(rec.Body.String(), "HTTPS or localhost") {
		t.Errorf("message: %s", rec.Body)
	}
	// The link was not spent: the same request from localhost goes through.
	authWantStatus(t, post("localhost:8080"), 200)
}

func TestSetupDecidesFromTheSchemeTheBrowserUsed(t *testing.T) {
	cases := []struct {
		name, host, origin, proto, publicURL string
		want                                 int
	}{
		{"http LAN origin with an https public address", "192.168.1.20:8080", "http://192.168.1.20:8080", "", "https://archive.example.com", 400},
		{"https origin behind a proxy that sends no proto", "archive:8080", "https://archive.example.com", "", "", 200},
		{"http localhost origin", "localhost:8080", "http://localhost:8080", "", "", 200},
		{"http loopback ip origin", "127.0.0.1:8080", "http://127.0.0.1:8080", "", "", 200},
		{"no origin, plain http on the LAN", "192.168.1.20:8080", "", "", "https://archive.example.com", 400},
		{"no origin, proxy says https", "192.168.1.20:8080", "", "https", "", 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newAuthEnv(t)
			token, _, _ := e.auth.EnsureSetupLink(context.Background())
			body := fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"password","password":"correct horse battery","public_url":%q}`, token, c.publicURL)
			r := httptest.NewRequest("POST", "http://"+c.host+"/api/setup", strings.NewReader(body))
			r.Header.Set(CSRFHeader, "1")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			if c.proto != "" {
				r.Header.Set("X-Forwarded-Proto", c.proto)
			}
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, r)
			authWantStatus(t, rec, c.want)
		})
	}
}

func TestInviteKeepsTheNameTheAdminTyped(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	token, err := e.auth.IssueNamedInvite(ctx, "Sam Jones", "sam@example.com", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if body := e.do("GET", "/api/invites/"+token, "").Body.String(); !strings.Contains(body, `"name":"Sam Jones"`) {
		t.Errorf("invite info = %s", body)
	}
	authWantStatus(t, e.do("POST", "/api/invites/"+token+"/accept", `{"method":"password","password":"correct horse battery"}`), 200)
	u, err := e.auth.GetUserByEmail(ctx, "sam@example.com")
	if err != nil || u.Name != "Sam Jones" {
		t.Errorf("stored name = %q, %v", u.Name, err)
	}
}

func TestSetupAndJoiningSignInThoughTheUsedLinkIsClearedAtOnce(t *testing.T) {
	e := newAuthEnv(t)
	ctx := context.Background()
	// As the clean-up of used links would, at the worst moment.
	if _, err := e.auth.DB.W.Exec(`CREATE TRIGGER clear_used AFTER UPDATE OF used_at ON links BEGIN DELETE FROM links WHERE id = NEW.id; END`); err != nil {
		t.Fatal(err)
	}
	setup, _, err := e.auth.EnsureSetupLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const password = `"method":"password","password":"correct horse battery"`
	rec := e.do("POST", "/api/setup", `{"token":"`+setup+`","name":"Robin","email":"robin@example.com",`+password+`}`)
	if rec.Code != 200 || authCookie(rec, SessionCookie) == nil {
		t.Errorf("setting up: %d %s", rec.Code, rec.Body)
	}
	invite, err := e.auth.IssueInvite(ctx, "mia@example.com", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rec = e.do("POST", "/api/invites/"+invite+"/accept", `{`+password+`}`)
	if rec.Code != 200 || authCookie(rec, SessionCookie) == nil {
		t.Errorf("joining: %d %s", rec.Code, rec.Body)
	}
}
