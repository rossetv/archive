package web

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

// lostKeySealer opens nothing once lost is set, like a key file that is gone.
type lostKeySealer struct {
	authTestSealer
	lost *atomic.Bool
}

func (s lostKeySealer) Open(n string, c []byte) ([]byte, error) {
	if s.lost.Load() && n == "totp" {
		return nil, errors.New("wrong key")
	}
	return s.authTestSealer.Open(n, c)
}

// fixEnv is the sign-in routes over the two-user fixture, with a security log.
type fixEnv struct {
	*sweepFixture
	log  *seclog.Log
	lost *atomic.Bool
	h    http.Handler
}

func newFixEnv(t *testing.T, rate func(http.Handler) http.Handler, v Verifier) *fixEnv {
	t.Helper()
	f := newSweepFixture(t)
	e := &fixEnv{sweepFixture: f, log: seclog.New(f.DB), lost: new(atomic.Bool)}
	f.Auth.Sealer = lostKeySealer{lost: e.lost}
	if err := f.Settings.Put(context.Background(), settings.KeyPublicURL, authTestURL); err != nil {
		t.Fatal(err)
	}
	deps := AuthDeps{Auth: f.Auth, Settings: f.Settings, SecLog: e.log, RateLimit: rate,
		Passkeys: &passkey.Service{DB: f.DB, Auth: f.Auth, PublicURL: f.Settings.PublicURL}}
	reg := Routes(Areas{
		Session:  SessionArea(SessionDeps{AuthDeps: deps}),
		Auth:     AuthArea(deps),
		Settings: SettingsArea(SettingsDeps{DB: f.DB, Auth: f.Auth, Store: f.Settings, Log: e.log, OAuth: &fakeClaude{}}),
	})
	if v == nil {
		v = noVerifier{}
	}
	e.h = New(Deps{Auth: f.Auth, Settings: f.Settings, Verifier: v, SecLog: e.log, Static: testShell()}, reg)
	return e
}

func (e *fixEnv) do(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.RemoteAddr = "198.51.100.7:4000"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

// kinds returns the kind of every log entry, newest first.
func (e *fixEnv) kinds(t *testing.T) []string {
	t.Helper()
	es, _, err := e.log.List(context.Background(), 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(es))
	for i, x := range es {
		out[i] = x.Kind
	}
	return out
}

func (e *fixEnv) wantKind(t *testing.T, kind string) seclog.Entry {
	t.Helper()
	es, _, _ := e.log.List(context.Background(), 0, 200)
	for _, x := range es {
		if x.Kind == kind {
			return x
		}
	}
	t.Fatalf("no %q entry in the log: %v", kind, e.kinds(t))
	return seclog.Entry{}
}

func (e *fixEnv) session(t *testing.T, uid int64, kind string, fresh bool) *http.Cookie {
	t.Helper()
	tok, err := e.Auth.CreateSession(context.Background(), uid, kind, "192.0.2.1", "test", fresh)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: SessionCookie, Value: tok}
}

// softKey is a software passkey that can make a registration response.
type softKey struct {
	key    *ecdsa.PrivateKey
	credID []byte
}

func newSoftKey(t *testing.T) *softKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &softKey{key: k, credID: id}
}

func (k *softKey) register(t *testing.T, options json.RawMessage) json.RawMessage {
	t.Helper()
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &o); err != nil || o.PublicKey.Challenge == "" {
		t.Fatalf("options carry no challenge: %s", options)
	}
	b64 := base64.RawURLEncoding
	pub, _ := k.key.PublicKey.Bytes()
	cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: pub[1:33], -3: pub[33:]})
	rp := sha256.Sum256([]byte("archive.example.com"))
	ad := append([]byte{}, rp[:]...)
	ad = append(ad, 0x01|0x04|0x40)
	ad = binary.BigEndian.AppendUint32(ad, 0)
	ad = append(ad, make([]byte, 16)...)
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(k.credID)))
	ad = append(ad, k.credID...)
	ad = append(ad, cose...)
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad})
	cd, _ := json.Marshal(map[string]any{"type": "webauthn.create", "challenge": o.PublicKey.Challenge, "origin": authTestURL})
	out, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.credID), "rawId": b64.EncodeToString(k.credID), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64.EncodeToString(cd), "attestationObject": b64.EncodeToString(att)},
	})
	return out
}

// addPasskey runs begin and finish with the cookie and returns the finish answer.
func (e *fixEnv) addPasskey(t *testing.T, k *softKey, name string, c *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	rec := e.do("POST", "/api/passkeys/begin", "", c)
	if rec.Code != 200 {
		return rec
	}
	var begin api.PasskeyBeginResponse
	authDecodeInto(t, rec, &begin)
	body, _ := json.Marshal(api.PasskeyFinishRequest{Ceremony: begin.Ceremony, Credential: k.register(t, begin.Options), Name: name})
	return e.do("POST", "/api/passkeys/finish", string(body), c)
}

func (e *fixEnv) passkeyNames(t *testing.T, c *http.Cookie) []string {
	t.Helper()
	rec := e.do("GET", "/api/passkeys", "", c)
	var out api.PasskeysResponse
	authDecodeInto(t, rec, &out)
	var names []string
	for _, p := range out.Passkeys {
		names = append(names, p.Name)
	}
	return names
}

func TestRecoverySessionReplacesALostPasskeyWithoutAStepUp(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	// Alex already has a passkey, so a normal session would need a step-up to add another.
	alexPasskey(e.sweepFixture)
	normal := e.session(t, e.Alex, auth.KindNormal, true)
	authWantStatus(t, e.do("POST", "/api/passkeys/begin", "", normal), http.StatusForbidden)

	link, err := e.Auth.IssueRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rec := e.do("POST", "/api/recovery/"+link, "")
	authWantStatus(t, rec, 200)
	rc := authCookie(rec, SessionCookie)
	authWantStatus(t, e.do("GET", "/api/sessions", "", rc), 200) // the Account page loads
	if body := e.do("GET", "/api/me", "", rc).Body.String(); !strings.Contains(body, `"recovery":true`) {
		t.Errorf("recovery /api/me = %s", body)
	}
	if body := e.do("GET", "/api/me", "", normal).Body.String(); strings.Contains(body, `"recovery"`) {
		t.Errorf("normal /api/me = %s", body)
	}

	authWantStatus(t, e.addPasskey(t, newSoftKey(t), "New laptop", rc), http.StatusNoContent)
	if got := strings.Join(e.passkeyNames(t, rc), ","); got != "Alex security key,New laptop" {
		t.Fatalf("passkeys = %q", got)
	}
	added := e.wantKind(t, seclog.PasskeyAdded)
	if added.Detail["first"] != false {
		t.Errorf("detail = %v, want first=false", added.Detail)
	}

	var old int64
	if err := e.DB.R.QueryRowContext(ctx, `SELECT id FROM passkeys WHERE name = 'Alex security key'`).Scan(&old); err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.do("DELETE", fmt.Sprintf("/api/passkeys/%d", old), "", rc), http.StatusNoContent)
	if got := strings.Join(e.passkeyNames(t, rc), ","); got != "New laptop" {
		t.Fatalf("passkeys after removal = %q", got)
	}
	e.wantKind(t, seclog.PasskeyRemoved)
}

func TestLostKeyFileAnswersLikeAnyFailedSignInAndTheUsersPageFlagsIt(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	uid, err := e.Auth.CreateUser(ctx, "jo@example.com", "Jo")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Auth.SetPassword(ctx, uid, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	secret, _, _ := e.Auth.BeginTOTP(ctx, uid)
	if err := e.Auth.ConfirmTOTP(ctx, uid, secret, authTOTPCode(secret, 0), 0, ""); err != nil {
		t.Fatal(err)
	}
	listed := func() string {
		var out api.UsersResponse
		authDecodeInto(t, e.do("GET", "/api/users", "", e.AlexCookie), &out)
		for _, u := range out.Users {
			if u.ID == uid {
				return u.Signin
			}
		}
		return ""
	}
	if got := listed(); got != "password" {
		t.Fatalf("signin before = %q", got)
	}

	e.lost.Store(true)
	first := e.do("POST", "/api/login/password", `{"email":"jo@example.com","password":"correct horse battery"}`)
	var lr api.LoginResponse
	authDecodeInto(t, first, &lr)
	rec := e.do("POST", "/api/login/code", fmt.Sprintf(`{"ticket":%q,"code":"123456"}`, lr.Ticket))
	authWantStatus(t, rec, http.StatusUnauthorized)
	e.lost.Store(false)
	var wr api.LoginResponse
	authDecodeInto(t, e.do("POST", "/api/login/password", `{"email":"jo@example.com","password":"correct horse battery"}`), &wr)
	wrong := e.do("POST", "/api/login/code", fmt.Sprintf(`{"ticket":%q,"code":"000000"}`, wr.Ticket))
	authWantStatus(t, wrong, http.StatusUnauthorized)
	if rec.Body.String() != wrong.Body.String() {
		t.Errorf("lost secret answered %q, a wrong code answered %q", rec.Body, wrong.Body)
	}
	e.lost.Store(true)
	if got := listed(); got != "needs_setup" {
		t.Errorf("users page says %q, want needs_setup", got)
	}

	// A recovery session sets the code up again and the person signs in.
	e.lost.Store(false)
	rc := e.session(t, uid, auth.KindRecovery, true)
	var tb api.TOTPBeginResponse
	rec = e.do("POST", "/api/totp/begin", "", rc)
	authDecodeInto(t, rec, &tb)
	body := fmt.Sprintf(`{"code":%q}`, authTOTPCode(tb.Secret, 0))
	authWantStatus(t, e.do("POST", "/api/totp/confirm", body, rc, authCookie(rec, totpCookie)), http.StatusNoContent)
	if e.wantKind(t, seclog.AuthenticatorSet).Detail["replaced"] != true {
		t.Error("a replaced code should say so")
	}
}

func TestCloudflareLogsEachNewTokenOnceAndEachRefusedEmailOncePerHour(t *testing.T) {
	var iat atomic.Int64
	iat.Store(time.Now().Add(-time.Minute).Unix())
	verifier := claimsVerifier(func(tok string) cfaccess.Claims {
		return cfaccess.Claims{Email: tok, Subject: "sub-" + tok, IssuedAt: time.Unix(iat.Load(), 0), ExpiresAt: time.Now().Add(time.Hour)}
	})
	e := newFixEnv(t, nil, verifier)
	if err := e.Settings.Put(context.Background(), settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: "acme.cloudflareaccess.com", WebAudience: "aud"}); err != nil {
		t.Fatal(err)
	}
	call := func(email string) int {
		r := httptest.NewRequest("GET", "/api/me", nil)
		r.Header.Set(cfaccess.Header, email)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		return rec.Code
	}
	for range 5 {
		if got := call("sam@example.com"); got != 200 {
			t.Fatalf("known email: %d", got)
		}
		if got := call("stranger@example.com"); got != 401 {
			t.Fatalf("unknown email: %d", got)
		}
	}
	count := func(kind string) (n int) {
		for _, k := range e.kinds(t) {
			if k == kind {
				n++
			}
		}
		return n
	}
	if count(seclog.SignIn) != 1 || count(seclog.SignInFailed) != 1 {
		t.Fatalf("log = %v, want one sign-in and one refusal", e.kinds(t))
	}
	iat.Add(10) // a new Access token for the same person
	call("sam@example.com")
	if count(seclog.SignIn) != 2 {
		t.Fatalf("log = %v, want a second sign-in for the new token", e.kinds(t))
	}
}

// claimsVerifier turns the token text into claims.
type claimsVerifier func(tok string) cfaccess.Claims

func (v claimsVerifier) Verify(_ context.Context, tok, _, _ string) (cfaccess.Claims, error) {
	return v(tok), nil
}

func TestSignInRoutesAreRateLimitedAndAFloodOfFailuresIsOneEntry(t *testing.T) {
	var limited atomic.Int32
	rate := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limited.Add(1)
			h.ServeHTTP(w, r)
		})
	}
	e := newFixEnv(t, rate, nil)
	for _, p := range []string{"/api/login/password", "/api/login/code", "/api/login/passkey/begin", "/api/login/passkey/finish", "/api/passkey-link/x"} {
		e.do("POST", p, "{}")
	}
	e.do("GET", "/api/login/next", "")
	e.do("GET", "/api/passkey-link/x", "")
	if limited.Load() != 7 {
		t.Fatalf("%d sign-in routes went through the limiter, want 7", limited.Load())
	}

	ctx := context.Background()
	uid, _ := e.Auth.CreateUser(ctx, "jo@example.com", "Jo")
	_ = e.Auth.SetPassword(ctx, uid, "correct horse battery")
	secret, _, _ := e.Auth.BeginTOTP(ctx, uid)
	_ = e.Auth.ConfirmTOTP(ctx, uid, secret, authTOTPCode(secret, 0), 0, "")
	for range 40 {
		first := e.do("POST", "/api/login/password", `{"email":"nobody@example.com","password":"whatever it is"}`)
		var lr api.LoginResponse
		authDecodeInto(t, first, &lr)
		authWantStatus(t, e.do("POST", "/api/login/code", fmt.Sprintf(`{"ticket":%q,"code":"000000"}`, lr.Ticket)), http.StatusUnauthorized)
	}
	es, _, _ := e.log.List(ctx, 0, 200)
	var counts []any
	for _, x := range es {
		if x.Detail["method"] == "password" {
			counts = append(counts, x.Detail["count"])
		}
	}
	if len(counts) != 1 || counts[0] != float64(40) {
		t.Fatalf("log = %+v, want one password entry counting 40", es)
	}
}

func TestSigningOutIsLoggedAsOwnSessionEnded(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	sam := e.session(t, e.Sam, auth.KindNormal, true)
	authWantStatus(t, e.do("POST", "/api/logout", "", sam), http.StatusNoContent)
	if got := e.wantKind(t, seclog.SessionEnded).Detail["own"]; got != true {
		t.Fatalf("session_ended detail own = %v, want true", got)
	}
	authWantStatus(t, e.do("GET", "/api/me", "", sam), http.StatusUnauthorized)
}

func TestSecurityLogRecordsPasswordsCodesSessionsAndTheFirstAdmin(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	sam := e.session(t, e.Sam, auth.KindNormal, true)

	authWantStatus(t, e.do("PUT", "/api/password", `{"password":"another long password"}`, sam), http.StatusNoContent)
	e.wantKind(t, seclog.PasswordChanged)

	e.session(t, e.Sam, auth.KindNormal, false)
	ss, _ := e.Auth.ListSessions(ctx, e.Sam)
	otherID := ss[0].ID // newest first: the one just made
	authWantStatus(t, e.do("DELETE", fmt.Sprintf("/api/sessions/%d", otherID), "", sam), http.StatusNoContent)
	e.wantKind(t, seclog.SessionEnded)

	authWantStatus(t, e.do("POST", "/api/logout", "", sam), http.StatusNoContent)

	// A first passkey is marked as the first one.
	jo, _ := e.Auth.CreateUser(ctx, "jo@example.com", "Jo")
	authWantStatus(t, e.addPasskey(t, newSoftKey(t), "Phone", e.session(t, jo, auth.KindNormal, true)), http.StatusNoContent)
	if e.wantKind(t, seclog.PasskeyAdded).Detail["first"] != true {
		t.Error("first passkey should be marked")
	}
}

func TestSetupLogsTheFirstAdmin(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	a := &auth.Service{DB: d, Sealer: authTestSealer{}}
	st := settings.New(d)
	log := seclog.New(d)
	deps := AuthDeps{Auth: a, Settings: st, SecLog: log, Passkeys: &passkey.Service{DB: d, Auth: a, PublicURL: st.PublicURL}}
	h := New(Deps{Auth: a, Settings: st, Verifier: noVerifier{}, Static: testShell()}, Routes(Areas{Auth: AuthArea(deps)}))
	token, _, _ := a.EnsureSetupLink(ctx)
	r := httptest.NewRequest("POST", "/api/setup", strings.NewReader(fmt.Sprintf(`{"token":%q,"name":"Alex","email":"alex@example.com","method":"password","password":"a long enough password"}`, token)))
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	authWantStatus(t, rec, 200)
	es, _, _ := log.List(ctx, 0, 10)
	var kinds []string
	for _, e := range es {
		kinds = append(kinds, e.Kind)
	}
	if !slices.Contains(kinds, seclog.FirstAdmin) {
		t.Fatalf("log = %v, want the first admin recorded", kinds)
	}
}

func TestAPasskeyLinkLetsSomeoneNotSignedInAddAPasskey(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	link, err := e.Auth.IssueLink(ctx, auth.LinkPasskey, &e.Sam, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.do("POST", "/api/passkey-link/nope", ""), http.StatusNotFound)
	rec := e.do("POST", "/api/passkey-link/"+link, "")
	authWantStatus(t, rec, 200)
	c := authCookie(rec, SessionCookie)
	if c == nil {
		t.Fatal("the link started no session")
	}
	// The session is a short recovery one: it reaches nothing but sign-in fixes.
	authWantStatus(t, e.do("GET", "/api/users", "", c), http.StatusForbidden)
	// The link is used up as the session starts, and the session can do nothing but set up sign-in.
	authWantStatus(t, e.do("POST", "/api/passkey-link/"+link, ""), http.StatusNotFound)
	authWantStatus(t, e.addPasskey(t, newSoftKey(t), "Tablet", c), http.StatusNoContent)
	authWantStatus(t, e.addPasskey(t, newSoftKey(t), "", c), http.StatusNoContent)
	if got := strings.Join(e.passkeyNames(t, c), ","); got != "Tablet,Passkey" {
		t.Fatalf("passkeys = %q", got)
	}

	// A removed person's link opens nothing.
	gone, _ := e.Auth.CreateUser(ctx, "gone@example.com", "Gone")
	l2, _ := e.Auth.IssueLink(ctx, auth.LinkPasskey, &gone, nil, time.Hour)
	if _, err := e.DB.W.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, gone); err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.do("POST", "/api/passkey-link/"+l2, ""), http.StatusNotFound)
}

func TestSigninSettingChangeIsNamedInTheLogRevokesClaudeAndTestsInRecovery(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	claude := &fakeClaude{}
	verifier, token := fakeAccess(t)
	reg := Routes(Areas{Settings: SettingsArea(SettingsDeps{DB: e.DB, Auth: e.Auth, Store: e.Settings, Log: e.log, OAuth: claude, Verifier: verifier})})
	h := New(Deps{Auth: e.Auth, Settings: e.Settings, Verifier: noVerifier{}, Static: testShell()}, reg)
	do := func(c *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set(CSRFHeader, "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.AddCookie(c)
		r.Header.Set(cfaccess.Header, token("alex@example.com", "aud"))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	body := `{"mode":"sso","passkeys":true,"password_code":true,"session_days":7,"gateway":{"team_name":"team.cloudflareaccess.com","audiences":["aud"]}}`
	makeOwner(t, &settingsEnv{f: e.sweepFixture})
	rc := e.session(t, e.Alex, auth.KindRecovery, true) // the only kind of session that still works in the new mode
	authWantStatus(t, do(e.AlexCookie, "PUT", "/api/settings/signin", body), 200)
	if claude.revokedAll != 1 {
		t.Errorf("Claude connections revoked %d times, want 1 for a mode change", claude.revokedAll)
	}
	if st, _ := e.Settings.SignIn(context.Background()); st.AllowLoopbackRedirects {
		t.Error("loopback redirects should stay off when not asked for")
	}
	authWantStatus(t, do(rc, "PUT", "/api/settings/signin", strings.Replace(body, `"session_days":7`, `"session_days":7,"allow_loopback_redirects":true`, 1)), 200)
	if st, _ := e.Settings.SignIn(context.Background()); !st.AllowLoopbackRedirects {
		t.Error("the loopback toggle was not saved")
	}
	if claude.revokedAll != 1 {
		t.Errorf("a save that keeps the mode revoked Claude again")
	}
	authWantStatus(t, do(rc, "POST", "/api/settings/signin/test", ""), 200)
}

func TestLogWordsNameTheSettingAndTheCount(t *testing.T) {
	for _, c := range []struct {
		e    seclog.Entry
		want string
	}{
		{seclog.Entry{Kind: seclog.SettingChanged, Detail: map[string]any{"setting": "mail"}}, "Changed the email inbox settings"},
		{seclog.Entry{Kind: seclog.SettingChanged, Detail: map[string]any{"setting": "ai"}}, "Changed the AI settings"},
		{seclog.Entry{Kind: seclog.SettingChanged, Detail: map[string]any{"setting": "other"}}, "Changed a setting"},
		{seclog.Entry{Kind: seclog.UserChanged, Detail: map[string]any{"action": "invited"}}, "Invited someone"},
		{seclog.Entry{Kind: seclog.SignInFailed, Detail: map[string]any{"count": float64(40)}}, "A sign-in failed (40 times)"},
		{seclog.Entry{Kind: seclog.DeletedForever}, "Deleted a document forever"},
	} {
		if _, got := logWords(c.e); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.e.Kind, c.e.Detail, got, c.want)
		}
	}
}

func TestTheLogSaysWhatWasDoneToWhichAttribute(t *testing.T) {
	for _, c := range []struct {
		setting, action, key, name, what, subject string
	}{
		{"attribute", "add", "a3", "Colour", "Added an attribute", "Colour"},
		{"attribute", "edit", "a3", "Colour", "Changed an attribute", "Colour"},
		{"attributes", "delete", "a3", "Colour", "Deleted an attribute", "Colour"},
		{"attributes", "merge", "a3", "Colour", "Merged an attribute", "Colour"},
		{"attribute", "put_back", "sender", "Sender", "Put back an attribute", "Sender"},
		{"attributes", "undo", "a3", "Colour", "Undid a change to an attribute", "Colour"},
		{"attribute", "fill", "a3", "Colour", "Filled in an attribute", "Colour"},
		{"attribute", "setup", "", "", "Chose which attributes are on", ""},
	} {
		entry := seclog.Entry{Kind: seclog.SettingChanged, Detail: map[string]any{"setting": c.setting, "action": c.action, "key": c.key, "name": c.name}}
		_, what := logWords(entry)
		if subject := logSubject(entry, authz.Principal{}); what != c.what || subject != c.subject {
			t.Errorf("%s %s: %q %q, want %q %q", c.setting, c.action, what, subject, c.what, c.subject)
		}
	}
}

func TestTheLogSaysAnUploadedFileWasNotTheOnePromised(t *testing.T) {
	for reason, want := range map[string]string{
		"wrong size":                         "the file is not the size the link was made for",
		"not the file the link was made for": "not the file the link was made for",
	} {
		e := seclog.Entry{Kind: seclog.UploadRefused, Detail: map[string]any{"reason": reason}}
		if got := logSubject(e, authz.Principal{}); got != want {
			t.Errorf("%s: subject %q, want %q", reason, got, want)
		}
	}
}

func TestTheLogSaysAnUploadsCollectionWasNotThere(t *testing.T) {
	e := seclog.Entry{Kind: seclog.UploadRefused, Detail: map[string]any{"reason": "collection gone or not theirs"}}
	if got, want := logSubject(e, authz.Principal{}), "the collection is gone or not theirs"; got != want {
		t.Errorf("subject %q, want %q", got, want)
	}
}

func TestTheLogNamesWhatWasAgreedToOnlyToThoseWhoSeeEverything(t *testing.T) {
	ids := make([]any, 22)
	for i := range ids {
		ids[i] = float64(i + 4)
	}
	all := authz.Principal{AllCollections: true, Perms: authz.View}
	part := authz.Principal{Collections: []int64{1}, Perms: authz.View}
	for _, kind := range []string{seclog.TrashAgreed, seclog.TrashAskedAgain} {
		few := seclog.Entry{Kind: kind, Detail: map[string]any{"count": float64(3), "ids": ids[:3]}}
		many := seclog.Entry{Kind: kind, Detail: map[string]any{"count": float64(22), "ids": ids}}
		if got := logSubject(few, all); got != "3 documents: 4, 5, 6" {
			t.Errorf("%s: %q", kind, got)
		}
		if got := logSubject(many, all); got != "22 documents: 4, 5, 6, 7, 8, 9, 10, 11, 12, 13 and 12 more" {
			t.Errorf("%s: %q", kind, got)
		}
		if got := logSubject(many, part); got != "" {
			t.Errorf("%s told someone who does not see everything %q", kind, got)
		}
		if group, what := logWords(few); group != "trash" || what == kind {
			t.Errorf("%s: %s %q", kind, group, what)
		}
	}
}

func TestMeTellsHowLongTheTrashKeeps(t *testing.T) {
	e := newAuthEnv(t)
	token, _, _ := e.auth.EnsureSetupLink(context.Background())
	rec := e.do("POST", "/api/setup", fmt.Sprintf(`{"token":%q,"name":"Alex Moreno","email":"alex@example.com","method":"passkey"}`, token))
	var me api.MeResponse
	authDecodeInto(t, e.do("GET", "/api/me", "", authCookie(rec, SessionCookie)), &me)
	if me.TrashDays != 30 {
		t.Errorf("trash_days = %d", me.TrashDays)
	}
}
