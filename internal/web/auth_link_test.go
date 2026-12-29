package web

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
	webstatic "github.com/rossetv/archive/web"
)

// linkSession starts a session the way an admin's passkey link does.
func (e *fixEnv) linkSession(t *testing.T, uid int64) (*http.Cookie, string) {
	t.Helper()
	link, err := e.Auth.IssueLink(context.Background(), auth.LinkPasskey, &uid, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rec := e.do("POST", "/api/passkey-link/"+link, "")
	authWantStatus(t, rec, 200)
	return authCookie(rec, SessionCookie), link
}

func TestAnAgedCLIRecoverySessionKeepsItsPowers(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	alexPasskey(e.sweepFixture)
	// Not fresh: it is past the five minutes a sign-in stays fresh.
	rc := e.session(t, e.Alex, auth.KindRecovery, false)
	var id int64
	if err := e.DB.R.QueryRow(`SELECT id FROM passkeys WHERE user_id = ?`, e.Alex).Scan(&id); err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.do("POST", "/api/totp/begin", "", rc), 200)
	authWantStatus(t, e.do("PUT", "/api/password", `{"password":"another long password"}`, rc), http.StatusNoContent)
	authWantStatus(t, e.do("DELETE", fmt.Sprintf("/api/passkeys/%d", id), "", rc), http.StatusNoContent)
	if body := e.do("GET", "/api/me", "", rc).Body.String(); strings.Contains(body, "link_session") {
		t.Errorf("a CLI recovery session reported as a link session: %s", body)
	}
}

func TestAPasskeyLinkSessionMayAddAPasskeyAndSetUpACodeAndNothingElse(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	alexPasskey(e.sweepFixture)
	c, spent := e.linkSession(t, e.Alex)
	if body := e.do("GET", "/api/me", "", c).Body.String(); !strings.Contains(body, `"link_session":true`) {
		t.Errorf("/api/me = %s", body)
	}
	var id int64
	if err := e.DB.R.QueryRow(`SELECT id FROM passkeys WHERE user_id = ?`, e.Alex).Scan(&id); err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.do("POST", "/api/totp/begin", "", c), 200)
	authWantStatus(t, e.do("DELETE", fmt.Sprintf("/api/passkeys/%d", id), "", c), http.StatusForbidden)
	authWantStatus(t, e.do("GET", "/api/settings/signin", "", c), http.StatusForbidden)
	authWantStatus(t, e.do("PUT", "/api/settings/signin", `{}`, c), http.StatusForbidden)
	authWantStatus(t, e.do("POST", "/api/settings/signin/test", "", c), http.StatusForbidden)

	// The web page sends the spent token along; the session still adds a passkey.
	rec := e.do("POST", "/api/passkeys/begin?link="+spent, "", c)
	authWantStatus(t, rec, 200)
}

func TestAPasskeyAddedWithNoNameGetsTheDefaultName(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	c, _ := e.linkSession(t, e.Sam)
	authWantStatus(t, e.addPasskey(t, newSoftKey(t), "  ", c), http.StatusNoContent)
	var stored string
	if err := e.DB.R.QueryRow(`SELECT name FROM passkeys WHERE user_id = ?`, e.Sam).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "Passkey" {
		t.Errorf("stored name = %q", stored)
	}
	rec := e.do("GET", "/api/passkeys", "", c)
	var out api.PasskeysResponse
	authDecodeInto(t, rec, &out)
	if len(out.Passkeys) != 1 || out.Passkeys[0].Name != stored {
		t.Errorf("listed = %+v, stored %q", out.Passkeys, stored)
	}
}

func TestLookingUpAPasskeyLinkDoesNotUseItUp(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	link, err := e.Auth.IssueLink(context.Background(), auth.LinkPasskey, &e.Sam, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.do("GET", "/api/passkey-link/nope", ""), http.StatusNotFound)
	authWantStatus(t, e.do("GET", "/api/passkey-link/"+link, ""), 200)
	authWantStatus(t, e.do("GET", "/api/passkey-link/"+link, ""), 200)
	authWantStatus(t, e.do("POST", "/api/passkey-link/"+link, ""), 200)
	authWantStatus(t, e.do("GET", "/api/passkey-link/"+link, ""), http.StatusNotFound)
}

func TestADefaultPasskeyNameNamesBrowserAndSystem(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	c, _ := e.linkSession(t, e.Sam)
	begin := e.do("POST", "/api/passkeys/begin", "", c)
	var b api.PasskeyBeginResponse
	authDecodeInto(t, begin, &b)
	body, _ := json.Marshal(api.PasskeyFinishRequest{Ceremony: b.Ceremony, Credential: newSoftKey(t).register(t, b.Options)})
	r := httptest.NewRequest("POST", "/api/passkeys/finish", strings.NewReader(string(body)))
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1")
	r.RemoteAddr = "198.51.100.7:4000"
	r.AddCookie(c)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	authWantStatus(t, rec, http.StatusNoContent)
	got := e.passkeyNames(t, c)
	if len(got) != 1 || got[0] != "Safari on iPhone" {
		t.Errorf("name = %q", got)
	}
}

// The Account page (web/static/js/settings/account.js) reads these when it opens
// in a passkey-link session; each must answer, or the page shows "didn't load".
func TestTheAccountPageLoadsInALinkSession(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	c, _ := e.linkSession(t, e.Sam)
	for _, path := range []string{"/api/me", "/api/passkeys"} {
		if rec := e.do("GET", path, "", c); rec.Code < 200 || rec.Code > 299 {
			t.Errorf("GET %s in a link session = %d", path, rec.Code)
		}
	}
}

func TestAMadeUpRecoveryLinkIsNotFound(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	authWantStatus(t, e.do("POST", "/api/recovery/not-a-real-link", ""), http.StatusNotFound)
}

// stepUpGrant stores a grant the way a passkey check does and returns the header and cookie that present it.
func (e *fixEnv) stepUpGrant(t *testing.T, uid int64, action string) (string, *http.Cookie) {
	t.Helper()
	hash := func(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }
	_, err := e.DB.W.Exec(`INSERT INTO stepup_grants (token_hash, user_id, nonce_hash, action, expires_at) VALUES (?, ?, ?, ?, ?)`,
		hash("grant-"+action), uid, hash("nonce"), action, time.Now().Add(time.Minute).Unix())
	if err != nil {
		t.Fatal(err)
	}
	return "grant-" + action, &http.Cookie{Name: StepupCookie, Value: "nonce"}
}

func (e *fixEnv) doWithGrant(method, path string, grant string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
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

func TestASignedInAdminCannotSetUpACodeThroughSamsLink(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	secret, _, _ := e.Auth.BeginTOTP(ctx, e.Alex)
	if err := e.Auth.ConfirmTOTP(ctx, e.Alex, secret, authTOTPCode(secret, 0), 0, ""); err != nil {
		t.Fatal(err)
	}
	link, err := e.Auth.IssueLink(ctx, auth.LinkPasskey, &e.Sam, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	alex := e.session(t, e.Alex, auth.KindNormal, true)
	rec := e.do("POST", "/api/totp/begin?link="+link, "", alex)
	authWantStatus(t, rec, http.StatusForbidden)
	if authCookie(rec, totpCookie) != nil {
		t.Error("a pending code was started for the admin")
	}
	authWantStatus(t, e.do("POST", "/api/passkeys/begin?link="+link, "", alex), http.StatusForbidden)
	// A CLI recovery session is no way round it.
	rc := e.session(t, e.Alex, auth.KindRecovery, false)
	authWantStatus(t, e.do("POST", "/api/totp/begin?link="+link, "", rc), http.StatusForbidden)
	authWantStatus(t, e.do("POST", "/api/passkeys/begin?link="+link, "", rc), http.StatusForbidden)

	if u, err := e.Auth.GetUser(ctx, e.Alex); err != nil || !u.HasTOTP {
		t.Errorf("the admin's code changed: %+v, %v", u, err)
	}
	if _, err := e.Auth.PeekLink(ctx, auth.LinkPasskey, link); err != nil {
		t.Errorf("Sam's link was used up: %v", err)
	}
	info := e.do("GET", "/api/passkey-link/"+link, "", alex)
	var got api.PasskeyLinkInfoResponse
	authDecodeInto(t, info, &got)
	if got.Name != "Sam" || !got.SignedInAsOther {
		t.Errorf("link info = %+v", got)
	}
}

func TestSamSignedInCanSpendHisOwnLinkOnACode(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	link, err := e.Auth.IssueLink(ctx, auth.LinkPasskey, &e.Sam, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	stale := e.session(t, e.Sam, auth.KindNormal, false)
	rec := e.do("POST", "/api/totp/begin?link="+link, "", stale)
	authWantStatus(t, rec, 200)
	var t0 api.TOTPBeginResponse
	authDecodeInto(t, rec, &t0)
	body := fmt.Sprintf(`{"code":%q}`, authTOTPCode(t0.Secret, 0))
	authWantStatus(t, e.do("POST", "/api/totp/confirm", body, stale, authCookie(rec, totpCookie)), http.StatusNoContent)
	if _, err := e.Auth.PeekLink(ctx, auth.LinkPasskey, link); err == nil {
		t.Error("the link is still live after it set the code")
	}
}

func TestChangingHowYouSignInNeedsAFreshSignInOrAStepUp(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	alexPasskey(e.sweepFixture)
	var kid int64
	if err := e.DB.R.QueryRow(`SELECT id FROM passkeys WHERE user_id = ?`, e.Alex).Scan(&kid); err != nil {
		t.Fatal(err)
	}
	del := fmt.Sprintf("/api/passkeys/%d", kid)
	stale := e.session(t, e.Alex, auth.KindNormal, false)

	authWantStatus(t, e.do("DELETE", del, "", stale), http.StatusForbidden)
	authWantStatus(t, e.do("POST", "/api/totp/begin", "", stale), http.StatusForbidden)
	if len(e.passkeyNames(t, stale)) != 1 {
		t.Fatal("a stale session removed the passkey")
	}

	// A grant for another action does not open these.
	g, nonce := e.stepUpGrant(t, e.Alex, "add_passkey")
	authWantStatus(t, e.doWithGrant("DELETE", del, g, stale, nonce), http.StatusForbidden)
	authWantStatus(t, e.doWithGrant("POST", "/api/totp/begin", g, stale, nonce), http.StatusForbidden)

	g, nonce = e.stepUpGrant(t, e.Alex, "reset_code")
	authWantStatus(t, e.doWithGrant("POST", "/api/totp/begin", g, stale, nonce), 200)
	authWantStatus(t, e.doWithGrant("POST", "/api/totp/begin", g, stale, nonce), http.StatusForbidden) // used once

	g, nonce = e.stepUpGrant(t, e.Alex, "remove_passkey")
	authWantStatus(t, e.doWithGrant("DELETE", del, g, stale, nonce), http.StatusNoContent)

	alexPasskey(e.sweepFixture)
	fresh := e.session(t, e.Alex, auth.KindNormal, true)
	authWantStatus(t, e.do("POST", "/api/totp/begin", "", fresh), 200)
	authWantStatus(t, e.do("DELETE", del, "", fresh), http.StatusNoContent)
}

func TestTheSignInLogSaysARecoveryLinkSignIn(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	e.linkSession(t, e.Sam)
	_, what := logWords(e.wantKind(t, seclog.SignIn))
	if what != "Signed in with a recovery link" {
		t.Errorf("link sign-in reads %q", what)
	}
	e.session(t, e.Sam, auth.KindNormal, true)
	if _, what := logWords(seclog.Entry{Kind: seclog.SignIn, Detail: map[string]any{"kind": auth.KindNormal}}); what != "Signed in" {
		t.Errorf("normal sign-in reads %q", what)
	}
}

// accountReads reads settings/account.js: the declared reads of the Account page, by session kind,
// and the body of the account function, which must reach the API only through them.
func accountReads(t *testing.T) (link, full []string, body string) {
	t.Helper()
	src, err := fs.ReadFile(webstatic.Static, "static/js/settings/account.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	decl := regexp.MustCompile(`(?s)const ACCOUNT_READS = \{\s*link: \[(.*?)\],\s*full: \[(.*?)\],\s*\};`).FindStringSubmatch(js)
	if decl == nil {
		t.Fatal("settings/account.js declares no ACCOUNT_READS")
	}
	pick := func(list string) (out []string) {
		for _, m := range regexp.MustCompile(`'(/api/[^']+)'`).FindAllStringSubmatch(list, -1) {
			out = append(out, m[1])
		}
		return out
	}
	start := strings.Index(js, "async function account(")
	if start < 0 {
		t.Fatal("settings/account.js has no account function")
	}
	return pick(decl[1]), pick(decl[2]), js[start:]
}

// A link session may only reach what its routes allow, so the Account page must read
// nothing else there: reads go through read(), which refuses a path the link list lacks.
func TestTheAccountPageReadsOnlyWhatALinkSessionMayReach(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	c, _ := e.linkSession(t, e.Sam)
	link, full, body := accountReads(t)
	if len(link) == 0 {
		t.Fatal("no link-session reads declared")
	}
	for _, path := range link {
		if rec := e.do("GET", path, "", c); rec.Code < 200 || rec.Code > 299 {
			t.Errorf("GET %s in a link session = %d", path, rec.Code)
		}
	}
	known := map[string]bool{}
	for _, p := range append(append([]string{}, link...), full...) {
		known[p] = true
	}
	for _, m := range regexp.MustCompile(`api\.get\(([^)]*)\)`).FindAllStringSubmatch(body, -1) {
		if !strings.HasPrefix(m[1], "path") {
			t.Errorf("the Account page reads %s without going through read()", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`read\('(/api/[^']+)'\)`).FindAllStringSubmatch(body, -1) {
		if !known[m[1]] {
			t.Errorf("the Account page reads %s, which ACCOUNT_READS does not declare", m[1])
		}
	}
	if !strings.Contains(body, "me.link_session && !ACCOUNT_READS.link.includes(path)) return Promise.resolve({})") {
		t.Error("read() no longer returns nothing for a path outside the link list in a link session")
	}
	// read() degrades the page, so the guards themselves are what keep the sessions
	// section and its fetch out of a link session.
	for _, guard := range []string{"const signedIn = [heading, devicesAt, list];", "if (!me.link_session) left.append(...signedIn);", "!me.link_session && drawSessions()"} {
		if !strings.Contains(body, guard) {
			t.Errorf("the Account page lost its link-session guard %q", guard)
		}
	}
	// Passed to anything but the guarded append, the group could reach the page.
	if n := len(regexp.MustCompile(`\bsignedIn\b\s*[,)\]}]`).FindAllString(body, -1)); n != 1 {
		t.Errorf("the Account page hands the sessions part on %d times, want only the guarded append", n)
	}
	// What only a full session reads is refused to a link session, which is why the lists differ.
	for _, path := range full {
		if rec := e.do("GET", path, "", c); rec.Code != http.StatusForbidden {
			t.Errorf("GET %s in a link session = %d, want 403: move it to the link list only if it answers", path, rec.Code)
		}
	}
}

func TestRemovingAPasskeyWithYourOwnLinkSpendsIt(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	if err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO passkeys (user_id, credential_id, public_key, name, created_at) VALUES (?, 'sam-cred', 'k', 'Sam key', 1)`, e.Sam)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var kid int64
	if err := e.DB.R.QueryRow(`SELECT id FROM passkeys WHERE user_id = ?`, e.Sam).Scan(&kid); err != nil {
		t.Fatal(err)
	}
	link, err := e.Auth.IssueLink(ctx, auth.LinkPasskey, &e.Sam, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	stale := e.session(t, e.Sam, auth.KindNormal, false)
	authWantStatus(t, e.do("DELETE", fmt.Sprintf("/api/passkeys/%d?link=%s", kid, link), "", stale), http.StatusNoContent)
	if _, err := e.Auth.PeekLink(ctx, auth.LinkPasskey, link); err == nil {
		t.Error("the link is still live after it removed a passkey")
	}
}

// A browser refuses a passkey for another address than its page's, and says only that it failed.
func TestAPasskeyAskedForAtAnotherAddressSaysWhereItWorks(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	at := func(c *http.Cookie, path, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(`{"action":"add_passkey"}`))
		r.Header.Set(CSRFHeader, "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Origin", origin)
		r.AddCookie(c)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		return rec
	}
	admin := e.session(t, e.Alex, auth.KindRecovery, true)
	link, _ := e.linkSession(t, e.Sam)
	// Who can change the address is sent to where it is changed; anyone else is not.
	for who, c := range map[string]struct {
		cookie *http.Cookie
		path   string
		says   string
	}{
		"admin": {admin, "/api/passkeys/begin", "Settings, Sign-in"},
		"link":  {link, "/api/passkeys/begin", "ask an admin"},
		// The check made before adding another passkey fails the same way.
		"signed in": {e.session(t, e.Sam, auth.KindNormal, true), "/api/stepup/begin", "ask an admin"},
	} {
		rec := at(c.cookie, c.path, "https://new.example.com")
		if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, authTestURL) || !strings.Contains(body, c.says) {
			t.Errorf("%s at another address: %d %s", who, rec.Code, body)
		}
	}
	authWantStatus(t, at(admin, "/api/passkeys/begin", authTestURL), http.StatusOK)
}

// postFrom posts as a page at origin would.
func (e *fixEnv) postFrom(origin, path, body string, c ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Origin", origin)
	for _, k := range c {
		r.AddCookie(k)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

func TestSigningInOrJoiningWithAPasskeyAtAnotherAddressSaysWhereItWorks(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	const elsewhere = "https://new.example.com"
	refused := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, authTestURL) {
			t.Errorf("at another address: %d %s", rec.Code, body)
		}
	}
	refused(e.postFrom(elsewhere, "/api/login/passkey/begin", ""))
	authWantStatus(t, e.postFrom(authTestURL, "/api/login/passkey/begin", ""), http.StatusOK)

	invite, err := e.Auth.IssueInvite(context.Background(), "robin@example.com", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	refused(e.postFrom(elsewhere, "/api/invites/"+invite+"/accept", `{"method":"passkey"}`))
	// The refusal costs nothing: the same link still makes the account at the right address.
	authWantStatus(t, e.postFrom(authTestURL, "/api/invites/"+invite+"/accept", `{"method":"passkey"}`), http.StatusOK)

	link, err := e.Auth.IssueLink(context.Background(), auth.LinkPasskey, &e.Sam, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	refused(e.postFrom(elsewhere, "/api/passkey-link/"+link+"?for=passkey", ""))
	// A password or a code can be set from there, so without a passkey in mind the link opens.
	authWantStatus(t, e.postFrom(elsewhere, "/api/passkey-link/"+link, ""), http.StatusOK)
}

// Someone with no way to sign in cannot go and sign in at the other address.
func TestAPasskeyAtAnotherAddressDoesNotSendSomeoneWithNoWayInToSignInThere(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	rec := e.postFrom("https://new.example.com", "/api/passkeys/begin", "", e.session(t, e.Sam, auth.KindNormal, true))
	if body := rec.Body.String(); rec.Code != http.StatusConflict || strings.Contains(body, "Open Archive there") || !strings.Contains(body, "recovery link") {
		t.Errorf("at another address: %d %s", rec.Code, body)
	}
}

func TestAPasskeyAtAnotherPortIsRefusedByName(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	rec := e.postFrom(authTestURL+":9443", "/api/login/passkey/begin", "")
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, authTestURL) || !strings.Contains(body, "archive recover") {
		t.Errorf("another port: %d %s", rec.Code, body)
	}
	// A browser never writes the default port.
	if err := e.Settings.Put(ctx, "public_url", authTestURL+":443"); err != nil {
		t.Fatal(err)
	}
	authWantStatus(t, e.postFrom(authTestURL, "/api/login/passkey/begin", ""), http.StatusOK)
}

// Changing the address is refused to an owner with passkeys only, so sending them there alone goes in circles.
func TestAnOwnerWithPasskeysOnlyIsToldHowToChangeTheAddress(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	makeOwner(t, &settingsEnv{f: e.sweepFixture})
	if err := e.Settings.Put(context.Background(), "signin", map[string]any{"mode": "direct", "passkeys": true, "password_code": false, "session_days": 30}); err != nil {
		t.Fatal(err)
	}
	says := func(c *http.Cookie, want bool) {
		t.Helper()
		rec := e.postFrom("https://new.example.com", "/api/passkeys/begin", "", c)
		if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, "Settings, Sign-in") || strings.Contains(body, "turn on “With a password and a code”") != want {
			t.Errorf("want the steps %v, got %d %s", want, rec.Code, body[strings.Index(body, "Settings"):])
		}
	}
	says(e.session(t, e.Alex, auth.KindNormal, true), true)
	// The recover command's session changes the address without them.
	says(e.session(t, e.Alex, auth.KindRecovery, true), false)
}

func TestAPasskeyThatIsTheOnlyWayInIsNotTakenFromTheOneWhoLetsOthersIn(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	ctx := context.Background()
	makeOwner(t, &settingsEnv{f: e.sweepFixture})
	passkey := func(uid int64, cred byte) string {
		res, err := e.DB.W.Exec(`INSERT INTO passkeys (user_id, credential_id, public_key, created_at, host) VALUES (?, ?, x'01', 1, 'archive.example.com')`, uid, []byte{byte(uid), cred})
		if err != nil {
			t.Fatal(err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		return "/api/passkeys/" + itoa(id)
	}
	owner, sam := e.session(t, e.Alex, auth.KindNormal, true), e.session(t, e.Sam, auth.KindNormal, true)
	listed := func(c *http.Cookie) []api.Passkey {
		var out api.PasskeysResponse
		authDecodeInto(t, e.do("GET", "/api/passkeys", "", c), &out)
		return out.Passkeys
	}

	first := passkey(e.Alex, 1)
	rec := e.do("DELETE", first, "", owner)
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, "only way") {
		t.Errorf("the only owner's last passkey: %d %s", rec.Code, body)
	}
	// Someone else can be let back in by the owner, so it is theirs to remove, once warned.
	theirs := passkey(e.Sam, 1)
	if got := listed(sam); len(got) != 1 || !got[0].OnlyWay {
		t.Errorf("sam's list: %+v", got)
	}
	authWantStatus(t, e.do("DELETE", theirs, "", sam), http.StatusNoContent)

	passkey(e.Alex, 2)
	if got := listed(owner); len(got) != 2 || got[0].OnlyWay || got[1].OnlyWay {
		t.Errorf("with two: %+v", got)
	}
	authWantStatus(t, e.do("DELETE", first, "", owner), http.StatusNoContent)
	if err := e.Auth.SetPassword(ctx, e.Alex, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	secret, _, err := e.Auth.BeginTOTP(ctx, e.Alex)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Auth.ConfirmTOTP(ctx, e.Alex, secret, authTOTPCode(secret, 0), 0, ""); err != nil {
		t.Fatal(err)
	}
	if got := listed(owner); len(got) != 1 || got[0].OnlyWay {
		t.Errorf("with a password and code: %+v", got)
	}
}

// With no address a passkey can be made for, the link must survive the choice of one.
func TestAPasskeyThatCannotBeMadeUsesNoLinkUp(t *testing.T) {
	ctx := context.Background()
	for name, address := range map[string]string{"no address": "", "a bare IP": "https://192.0.2.7"} {
		e := newFixEnv(t, nil, nil)
		if err := e.Settings.Put(ctx, settings.KeyPublicURL, address); err != nil {
			t.Fatal(err)
		}
		refused := func(rec *httptest.ResponseRecorder) {
			t.Helper()
			if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, "aren’t set up") || strings.Contains(body, "settings") {
				t.Errorf("%s: %d %s", name, rec.Code, body)
			}
		}
		here := "https://archive.example.com"
		refused(e.postFrom(here, "/api/login/passkey/begin", ""))
		invite, err := e.Auth.IssueInvite(ctx, "robin@example.com", nil, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		refused(e.postFrom(here, "/api/invites/"+invite+"/accept", `{"method":"passkey"}`))
		authWantStatus(t, e.postFrom(here, "/api/invites/"+invite+"/accept", `{"method":"password","password":"correct horse battery"}`), http.StatusOK)
		link, err := e.Auth.IssueLink(ctx, auth.LinkPasskey, &e.Sam, nil, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		refused(e.postFrom(here, "/api/passkey-link/"+link+"?for=passkey", ""))
		authWantStatus(t, e.postFrom(here, "/api/passkey-link/"+link, ""), http.StatusOK)
	}
}

func TestSetupAtABareIPKeepsItsLinkWhenAPasskeyIsChosen(t *testing.T) {
	e := newAuthEnv(t)
	token, _, err := e.auth.EnsureSetupLink(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	body := `{"token":"` + token + `","name":"Alex","email":"alex@example.com","method":"passkey","public_url":"https://192.0.2.7"}`
	authWantStatus(t, e.do("POST", "/api/setup", body), http.StatusBadRequest)
	authWantStatus(t, e.do("POST", "/api/setup", strings.Replace(body, "192.0.2.7", "archive.example.com", 1)), http.StatusOK)
}

// Without --base the recover command prints a link to the address Archive has left.
func TestTheRefusalAfterAMoveNamesTheCommandWithThisAddress(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	for origin, says := range map[string]string{
		"https://new.example.com:8443": "docker exec archive /archive recover --base https://new.example.com:8443”",
		// What could run as more than an address in a shell is not put on the command line.
		"https://$(id).example.com": "archive recover --base https://YOUR-ADDRESS”",
	} {
		rec := e.postFrom(origin, "/api/login/passkey/begin", "")
		if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, says) || strings.Contains(body, "$(") {
			t.Errorf("%s: %d %s", origin, rec.Code, body)
		}
	}
}
