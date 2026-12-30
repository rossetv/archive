package web

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/settings"
)

const lockTeam = "team.cloudflareaccess.com"

// lockEnv is a settings env behind a made-up Cloudflare.
func lockEnv(t *testing.T) (e *settingsEnv, token func(email, aud string) string) {
	t.Helper()
	verifier, token := fakeAccess(t)
	e = newSettingsEnv(t)
	e.deps.Verifier = verifier
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	return e, token
}

// fakeAccess is a Cloudflare whose key list is served locally; token signs one for an email.
func fakeAccess(t *testing.T) (verifier *cfaccess.Verifier, token func(email, aud string) string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	certs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kid": "k1", "kty": "RSA", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
	}))
	t.Cleanup(certs.Close)
	return cfaccess.NewVerifierFrom(func(string) string { return certs.URL }), func(email, aud string) string {
		body, _ := json.Marshal(map[string]any{"iss": "https://" + lockTeam, "aud": aud, "email": email, "exp": time.Now().Add(time.Hour).Unix()})
		signed := b64([]byte(`{"alg":"RS256","kid":"k1"}`)) + "." + b64(body)
		sum := sha256.Sum256([]byte(signed))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		return signed + "." + b64(sig)
	}
}

// call sends body as the session in cookie, through the gateway when token is set.
func (e *settingsEnv) call(cookie *http.Cookie, token, method, path, body string) (int, string) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(cookie)
	if token != "" {
		r.Header.Set(cfaccess.Header, token)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	out, _ := io.ReadAll(rec.Body)
	return rec.Code, string(out)
}

func givePassword(t *testing.T, e *settingsEnv, user int64) {
	t.Helper()
	ctx := context.Background()
	if err := e.f.Auth.SetPassword(ctx, user, "a long enough password"); err != nil {
		t.Fatal(err)
	}
	secret, _, err := e.f.Auth.BeginTOTP(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.ConfirmTOTP(ctx, user, secret, authTOTPCode(secret, 0), 0, ""); err != nil {
		t.Fatal(err)
	}
}

// givePasskey adds a passkey made for the public address as saved now.
func givePasskey(t *testing.T, e *settingsEnv, user int64) {
	t.Helper()
	pub, err := e.f.Settings.PublicURL(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	givePasskeyFor(t, e, user, hostname(pub))
}

func givePasskeyFor(t *testing.T, e *settingsEnv, user int64, host string) {
	t.Helper()
	if _, err := e.f.DB.W.Exec(`INSERT INTO passkeys (user_id, credential_id, public_key, created_at, host) VALUES (?, ?, x'01', 1, ?)`, user, "cred"+itoa(user), host); err != nil {
		t.Fatal(err)
	}
}

func ssoBody(team, web, mcp string) string {
	return `{"mode":"sso","gateway":{"team_name":"` + team + `","audiences":["` + web + `","` + mcp + `"]}}`
}

func TestAGatewayIsSavedOnlyWhenItWouldLetTheSaverBackIn(t *testing.T) {
	e, token := lockEnv(t)
	makeOwner(t, e)
	c := e.f.AlexCookie
	good := ssoBody(lockTeam, "web-aud", "mcp-aud")
	for name, tok := range map[string]string{
		"no token":             "",
		"swapped audiences":    token("alex@example.com", "mcp-aud"),
		"stranger":             token("robin@example.com", "web-aud"),
		"someone not an owner": token("sam@example.com", "web-aud"),
	} {
		if code, out := e.call(c, tok, "PUT", "/api/settings/signin", good); code != 400 {
			t.Errorf("%s: %d %s, want 400", name, code, out)
		}
		code, out := e.call(c, tok, "POST", "/api/settings/signin/test", good)
		if code != 200 || !strings.Contains(out, `"ok":false`) {
			t.Errorf("%s, checking: %d %s", name, code, out)
		}
	}
	tok := token("alex@example.com", "web-aud")
	if code, out := e.call(c, tok, "POST", "/api/settings/signin/test", good); code != 200 || !strings.Contains(out, `"ok":true`) {
		t.Errorf("checking good values: %d %s", code, out)
	}
	if cfg, _ := e.f.Settings.SignIn(context.Background()); cfg.Mode != settings.ModeDirect {
		t.Fatalf("checking or refusing saved something: %+v", cfg)
	}
	// A bare team name is as good as its host.
	if code, out := e.call(c, tok, "PUT", "/api/settings/signin", ssoBody("team", "web-aud", "mcp-aud")); code != 200 {
		t.Fatalf("good values: %d %s", code, out)
	}
	if cfg, _ := e.f.Settings.SignIn(context.Background()); cfg.CFTeamDomain != lockTeam || cfg.WebAudience != "web-aud" || cfg.MCPAudience != "mcp-aud" {
		t.Errorf("stored: %+v", cfg)
	}
}

func TestOnlyAnOwnerMayCheckAGatewayThatIsNotTheSavedOne(t *testing.T) {
	e, _ := lockEnv(t)
	if code, out := e.call(e.f.AlexCookie, "", "POST", "/api/settings/signin/test", ssoBody(lockTeam, "web-aud", "")); code != 403 {
		t.Errorf("%d %s, want 403", code, out)
	}
}

func TestLeavingTheGatewayNeedsAWayToSignIn(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	if err := e.f.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web-aud", Passkeys: true, PasswordCode: true, SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	tok, err := e.f.Auth.CreateSession(ctx, e.f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	rc := &http.Cookie{Name: SessionCookie, Value: tok}
	own := `{"mode":"own","passkeys":true,"password_code":true}`
	if code, out := e.call(rc, "", "PUT", "/api/settings/signin", own); code != 400 {
		t.Fatalf("with no method: %d %s, want 400", code, out)
	}
	givePassword(t, e, e.f.Alex)
	if code, out := e.call(rc, "", "PUT", "/api/settings/signin", own); code != 200 {
		t.Errorf("with a password and code: %d %s", code, out)
	}
}

func TestAMethodIsNotTurnedOffUnderTheSaver(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	if err := e.f.Settings.Put(context.Background(), settings.KeyPublicURL, "https://docs.example.com"); err != nil {
		t.Fatal(err)
	}
	givePasskey(t, e, e.f.Alex)
	e.ok(t, 400, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":false,"password_code":true}`)
	wantAt(t, e, 200, "https://docs.example.com", "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":false}`)
}

func TestAMethodEveryOwnerDependsOnStaysOn(t *testing.T) {
	e, _ := lockEnv(t)
	ctx := context.Background()
	owner, err := e.f.Auth.CreateUser(ctx, "robin@example.com", "Robin")
	if err != nil {
		t.Fatal(err)
	}
	makeOwner(t, &settingsEnv{f: &sweepFixture{Auth: e.f.Auth, Alex: owner}})
	if err := e.f.Settings.Put(ctx, settings.KeyPublicURL, "https://docs.example.com"); err != nil {
		t.Fatal(err)
	}
	givePasskey(t, e, owner)
	givePassword(t, e, e.f.Alex) // Alex changes settings but is no owner.
	off := `{"mode":"own","passkeys":false,"password_code":true}`
	e.ok(t, 400, "PUT", "/api/settings/signin", off)
	givePassword(t, e, owner)
	e.ok(t, 200, "PUT", "/api/settings/signin", off)
}

func TestTheHostNameMovesOnlyWithAPasswordAndCode(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	if err := e.f.Settings.Put(context.Background(), settings.KeyPublicURL, "http://localhost:8080"); err != nil {
		t.Fatal(err)
	}
	givePasskey(t, e, e.f.Alex)
	move := `{"mode":"own","passkeys":true,"password_code":true,"public_url":"https://docs.example.com"}`
	e.ok(t, 400, "PUT", "/api/settings/signin", move)
	// Another port keeps the host name, and the passkey with it.
	if code, out := e.from("http://localhost:9090", "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":true,"public_url":"http://localhost:9090"}`); code != 200 {
		t.Errorf("another port: %d %s", code, out)
	}
	givePassword(t, e, e.f.Alex)
	e.ok(t, 200, "PUT", "/api/settings/signin", move)
}

func TestCheckingWithNoValuesChecksWhatIsSaved(t *testing.T) {
	e, _ := lockEnv(t)
	for _, body := range []string{"", "{}"} {
		if out := e.ok(t, 200, "POST", "/api/settings/signin/test", body); !strings.Contains(out, `"ok":true`) {
			t.Errorf("body %q: %s", body, out)
		}
	}
}

func TestAPasskeyMadeForAnotherAddressIsNoWayIn(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	if err := e.f.Settings.Put(context.Background(), settings.KeyPublicURL, "https://docs.example.com"); err != nil {
		t.Fatal(err)
	}
	givePasskeyFor(t, e, e.f.Alex, "old.example.com")
	givePassword(t, e, e.f.Alex)
	off := `{"mode":"own","passkeys":true,"password_code":false}`
	if out := e.ok(t, 400, "PUT", "/api/settings/signin", off); !strings.Contains(out, "another address") {
		t.Errorf("refusal does not say why: %s", out)
	}
	// Back at its own address, the passkey is a way in again.
	if code, out := e.from("https://old.example.com", "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":false,"public_url":"https://old.example.com"}`); code != 200 {
		t.Errorf("back at the old address: %d %s", code, out)
	}
}

func TestCheckingTheSavedGatewayStillChecksTheRequest(t *testing.T) {
	e, token := lockEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	if err := e.f.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web-aud", SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	tok, err := e.f.Auth.CreateSession(ctx, e.f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	rc := &http.Cookie{Name: SessionCookie, Value: tok}
	same := ssoBody(lockTeam, "web-aud", "")
	for name, gw := range map[string]string{"no token": "", "another application's": token("alex@example.com", "other-aud")} {
		if code, out := e.call(rc, gw, "POST", "/api/settings/signin/test", same); code != 200 || !strings.Contains(out, `"ok":false`) {
			t.Errorf("%s: %d %s", name, code, out)
		}
	}
	// Saving what is already saved takes nothing away, so it still needs no token.
	if code, out := e.call(rc, "", "PUT", "/api/settings/signin", same); code != 200 {
		t.Errorf("saving: %d %s", code, out)
	}
	// A token on a change to the connector's audience is held to the saved values all the same.
	other := token("alex@example.com", "other-aud")
	if code, out := e.call(rc, other, "PUT", "/api/settings/signin", ssoBody(lockTeam, "web-aud", "mcp-aud")); code != 400 || !strings.Contains(out, "move to a new gateway application") {
		t.Errorf("another application's token: %d %s", code, out)
	}
}

func TestAPasskeyNotYetUsedAtAnyAddressIsNotCountedAndRefusesOnlyALoss(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	if err := e.f.Settings.Put(context.Background(), settings.KeyPublicURL, "https://docs.example.com"); err != nil {
		t.Fatal(err)
	}
	givePasskeyFor(t, e, e.f.Alex, "")
	off := `{"mode":"own","passkeys":true,"password_code":false}`
	// With no password, turning password sign-in off takes nothing from Alex.
	wantAt(t, e, 200, "https://docs.example.com", "PUT", "/api/settings/signin", off)
	e.ok(t, 200, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":true}`)
	givePassword(t, e, e.f.Alex)
	if out := e.ok(t, 400, "PUT", "/api/settings/signin", off); !strings.Contains(out, "sign in once with your passkey") {
		t.Errorf("refusal: %s", out)
	}
}

func TestTheRefusalForAPasskeyOfUnknownHostSaysHowToShowItWorks(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	if err := e.f.Settings.Put(ctx, settings.KeyPublicURL, "https://docs.example.com"); err != nil {
		t.Fatal(err)
	}
	givePasskeyFor(t, e, e.f.Alex, "")
	// Behind a gateway nobody signs in with a passkey; the check before adding one still records it.
	if err := e.f.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web-aud", SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	tok, err := e.f.Auth.CreateSession(ctx, e.f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	_, out := e.call(&http.Cookie{Name: SessionCookie, Value: tok}, "", "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":false}`)
	if !strings.Contains(out, "Add a passkey") || strings.Contains(out, "remove it") {
		t.Errorf("leaving the gateway: %s", out)
	}
	// With passkeys off there is no signing in with one yet.
	if err := e.f.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeDirect, PasswordCode: true, SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	givePassword(t, e, e.f.Alex)
	if out := e.ok(t, 400, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":false}`); !strings.Contains(out, "both on first") {
		t.Errorf("turning passkeys on: %s", out)
	}
}

func TestARecoverySessionThroughTheGatewayPutsAWrongAudienceRight(t *testing.T) {
	e, token := lockEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	if err := e.f.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "stale-aud", SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	tok, err := e.f.Auth.CreateSession(ctx, e.f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	rc := &http.Cookie{Name: SessionCookie, Value: tok}
	code, out := e.call(rc, token("alex@example.com", "web-aud"), "PUT", "/api/settings/signin", ssoBody(lockTeam, "web-aud", ""))
	if cfg, _ := e.f.Settings.SignIn(ctx); code != 200 || cfg.WebAudience != "web-aud" {
		t.Errorf("%d %s, saved %q", code, out, cfg.WebAudience)
	}
}

// from calls as Alex on a page at origin.
func (e *settingsEnv) from(origin, method, path, body string) (int, string) {
	r := e.f.as(e.f.Alex, method, path, strings.NewReader(body))
	r.Header.Set("Origin", origin)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

// A wrong port keeps every passkey and has each one refused.
func TestWithPasskeysOnlyAnotherPortOrSchemeIsSavedFromThereOnly(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	const saved, moved = "https://docs.example.com:8443", "https://docs.example.com:9443"
	if err := e.f.Settings.Put(context.Background(), settings.KeyPublicURL, saved); err != nil {
		t.Fatal(err)
	}
	givePasskey(t, e, e.f.Alex)
	to := func(address string) string {
		return `{"mode":"own","passkeys":true,"password_code":false,"session_days":7,"public_url":"` + address + `"}`
	}
	// Leaving the address and the methods as they are asks for no proof, from anywhere.
	if err := e.f.Settings.Put(context.Background(), settings.KeySignIn, settings.SignIn{Mode: settings.ModeDirect, Passkeys: true, SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	if code, out := e.from("http://192.168.1.20:8080", "PUT", "/api/settings/signin", to(saved)); code != 200 {
		t.Errorf("saving something else: %d %s", code, out)
	}
	if code, out := e.from(saved, "PUT", "/api/settings/signin", to(moved)); code != 400 || !strings.Contains(out, moved) {
		t.Errorf("another port, saved from the old one: %d %s", code, out)
	}
	if code, out := e.from(moved, "PUT", "/api/settings/signin", to(moved)); code != 200 {
		t.Errorf("another port, saved from there: %d %s", code, out)
	}
}

// With passkeys only and a moved Archive, the old passkeys work nowhere: the
// link the server prints has to be able to move the address in one step.
func TestARecoverySessionAtTheNewAddressMovesArchiveThere(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	if err := e.f.Settings.Put(ctx, settings.KeyPublicURL, "https://old.example.com"); err != nil {
		t.Fatal(err)
	}
	givePasskey(t, e, e.f.Alex)
	if err := e.f.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeDirect, Passkeys: true, SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	move := `{"mode":"own","passkeys":true,"password_code":false,"public_url":"https://docs.example.com"}`
	code, out := e.from("https://docs.example.com", "PUT", "/api/settings/signin", move)
	if code != 400 || !strings.Contains(out, "turn on “With a password and a code”") || !strings.Contains(out, "archive recover --base https://docs.example.com") {
		t.Errorf("an ordinary session: %d %s", code, out)
	}
	tok, err := e.f.Auth.CreateSession(ctx, e.f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	e.f.AlexCookie = &http.Cookie{Name: SessionCookie, Value: tok}
	// From anywhere else nothing shows that the typed address is right.
	if code, out := e.from("https://old.example.com", "PUT", "/api/settings/signin", move); code != 400 {
		t.Errorf("recovery elsewhere: %d %s", code, out)
	}
	// An address that no passkey can be made for would leave nothing.
	if code, out := e.from("https://192.0.2.7", "PUT", "/api/settings/signin", strings.Replace(move, "docs.example.com", "192.0.2.7", 1)); code != 400 {
		t.Errorf("recovery to a bare IP: %d %s", code, out)
	}
	if code, out := e.from("https://docs.example.com", "PUT", "/api/settings/signin", move); code != 200 {
		t.Errorf("recovery at the new address: %d %s", code, out)
	}
}

// meddlingSealer changes the database the first time a code's secret is read, as
// another request could while a change to sign-in is being judged.
type meddlingSealer struct {
	auth.SecretSealer
	meddle *func()
}

func (s meddlingSealer) Open(name string, sealed []byte) ([]byte, error) {
	if f := *s.meddle; f != nil {
		*s.meddle = nil
		f()
	}
	return s.SecretSealer.Open(name, sealed)
}

func TestASigninChangeIsSavedOnlyOnWhatStillHolds(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	ctx := context.Background()
	if err := e.f.Settings.Put(ctx, settings.KeyPublicURL, "https://docs.example.com"); err != nil {
		t.Fatal(err)
	}
	givePassword(t, e, e.f.Alex)
	meddle := func() {
		if _, err := e.f.DB.W.Exec(`UPDATE users SET password_hash = NULL WHERE id = ?`, e.f.Alex); err != nil {
			t.Error(err)
		}
	}
	e.f.Auth.Sealer = meddlingSealer{e.f.Auth.Sealer, &meddle}
	e.ok(t, 400, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":false,"password_code":true}`)
	if cfg, err := e.f.Settings.SignIn(ctx); err != nil || !cfg.Passkeys {
		t.Errorf("passkeys were turned off all the same: %+v %v", cfg, err)
	}
}

// Keys that cannot be fetched say nothing about the values typed.
func TestAGatewayWhoseKeysCannotBeFetchedSaysSo(t *testing.T) {
	_, token := fakeAccess(t)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer down.Close()
	// Nothing listens there: a port that a closed server gives back can be another test's a moment later.
	for name, keys := range map[string]string{"an error from Cloudflare": down.URL, "no connection": "http://127.0.0.1:1"} {
		e := newSettingsEnv(t)
		e.deps.Verifier = cfaccess.NewVerifierFrom(func(string) string { return keys })
		e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
		makeOwner(t, e)
		code, out := e.call(e.f.AlexCookie, token("alex@example.com", "web-aud"), "PUT", "/api/settings/signin", ssoBody(lockTeam, "web-aud", ""))
		if code != 400 || !strings.Contains(out, "could not be reached") || !strings.Contains(out, "try again") {
			t.Errorf("%s: %d %s", name, code, out)
		}
	}
}

// ownerAt makes Alex an owner whose passkey works at address, saved as the public address.
func ownerAt(t *testing.T, e *settingsEnv, address string) {
	t.Helper()
	makeOwner(t, e)
	if err := e.f.Settings.Put(context.Background(), settings.KeyPublicURL, address); err != nil {
		t.Fatal(err)
	}
	givePasskey(t, e, e.f.Alex)
}

func ownSigninBody(passwords bool, address string) string {
	return `{"mode":"own","passkeys":true,"password_code":` + strconv.FormatBool(passwords) + `,"public_url":"` + address + `"}`
}

// wantAt saves body on a page at origin and wants the status.
func wantAt(t *testing.T, e *settingsEnv, want int, origin, method, path, body string) string {
	t.Helper()
	code, out := e.from(origin, method, path, body)
	if code != want {
		t.Errorf("%s %s from %s: status %d (%s), want %d", method, path, origin, code, strings.TrimSpace(out), want)
	}
	return out
}

func TestAWrongPortSavedFirstDoesNotSurviveTurningPasswordsOff(t *testing.T) {
	e, _ := lockEnv(t)
	const right, wrong = "https://docs.example.com:8443", "https://docs.example.com:9443"
	ownerAt(t, e, right)
	givePassword(t, e, e.f.Alex)
	wantAt(t, e, 200, right, "PUT", "/api/settings/signin", ownSigninBody(true, wrong))
	if out := wantAt(t, e, 400, right, "PUT", "/api/settings/signin", ownSigninBody(false, wrong)); !strings.Contains(out, wrong) || !strings.Contains(out, "Public address") {
		t.Errorf("the refusal does not say which address, or that it can be put right: %s", out)
	}
	// Putting the address right, from there, leaves passwords free to go.
	wantAt(t, e, 200, right, "PUT", "/api/settings/signin", ownSigninBody(true, right))
	wantAt(t, e, 200, right, "PUT", "/api/settings/signin", ownSigninBody(false, right))
}

func TestAWrongPortSavedBehindTheGatewayDoesNotSurviveLeavingIt(t *testing.T) {
	e, _ := lockEnv(t)
	const right, wrong = "https://docs.example.com", "https://docs.example.com:9443"
	ownerAt(t, e, wrong)
	ctx := context.Background()
	if err := e.f.Settings.Put(ctx, settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web-aud", PasswordCode: true, SessionDays: 30}); err != nil {
		t.Fatal(err)
	}
	givePassword(t, e, e.f.Alex)
	// The stand-in gateway signs nobody in here; the recover command's session works behind it too.
	tok, err := e.f.Auth.CreateSession(ctx, e.f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	e.f.AlexCookie = &http.Cookie{Name: SessionCookie, Value: tok}
	leave := func(want int, origin, body string) {
		t.Helper()
		r := e.f.as(e.f.Alex, "PUT", "/api/settings/signin", strings.NewReader(body))
		r.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Errorf("leaving the gateway from %s: status %d (%s), want %d", origin, rec.Code, strings.TrimSpace(rec.Body.String()), want)
		}
	}
	// With passwords off, and with them on for someone who has none, passkeys are all there is.
	leave(400, right, ownSigninBody(false, wrong))
	if _, err := e.f.DB.W.Exec(`UPDATE users SET password_hash = NULL WHERE id = ?`, e.f.Alex); err != nil {
		t.Fatal(err)
	}
	leave(400, right, ownSigninBody(true, wrong))
	leave(200, wrong, ownSigninBody(false, wrong))
}

// Archive may have moved since a passkey was last checked, so only being there shows that
// the address is right. With no password to lose, nothing hangs on it.
func TestPasswordsAreTurnedOffFromAnotherAddressOnlyWhenNobodyHasOne(t *testing.T) {
	const public, elsewhere = "https://docs.example.com", "https://docs.example.com:8443"
	for name, someone := range map[string]func(e *settingsEnv) int64{
		"the person saving": func(e *settingsEnv) int64 { return e.f.Alex },
		"somebody else":     func(e *settingsEnv) int64 { return e.f.Sam },
	} {
		e, _ := lockEnv(t)
		ownerAt(t, e, public)
		off, on := ownSigninBody(false, public), ownSigninBody(true, public)
		wantAt(t, e, 200, elsewhere, "PUT", "/api/settings/signin", off)
		wantAt(t, e, 200, elsewhere, "PUT", "/api/settings/signin", on)
		givePassword(t, e, someone(e))
		if _, err := e.f.DB.W.Exec(`UPDATE passkeys SET last_used = 1`); err != nil {
			t.Fatal(err)
		}
		if out := wantAt(t, e, 400, elsewhere, "PUT", "/api/settings/signin", off); !strings.Contains(out, public) {
			t.Errorf("%s: %s", name, out)
		}
		wantAt(t, e, 200, public, "PUT", "/api/settings/signin", off)
	}
}

// The recover command's session may move Archive to where its passkeys are no use, but not
// take the passwords of others away in the same save.
func TestARecoverySessionThatMovesArchiveLeavesPasswordsOn(t *testing.T) {
	e, _ := lockEnv(t)
	const old, moved = "https://old.example.com", "https://docs.example.com"
	ownerAt(t, e, old)
	givePassword(t, e, e.f.Alex)
	tok, err := e.f.Auth.CreateSession(context.Background(), e.f.Alex, auth.KindRecovery, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	e.f.AlexCookie = &http.Cookie{Name: SessionCookie, Value: tok}
	wantAt(t, e, 400, moved, "PUT", "/api/settings/signin", ownSigninBody(false, moved))
	wantAt(t, e, 200, moved, "PUT", "/api/settings/signin", ownSigninBody(true, moved))
}

// The password of the last other owner is as much a way in as the password setting.
func TestTheLastPasswordIsNotTakenAwayWhileTheAddressIsUnproven(t *testing.T) {
	const right, wrong = "https://docs.example.com", "https://docs.example.com:9443"
	for name, change := range map[string]func(e *settingsEnv, robin, owners int64) (method, path, body string){
		"removing the person": func(_ *settingsEnv, robin, _ int64) (string, string, string) {
			return "DELETE", "/api/users/" + itoa(robin), ""
		},
		"taking them out of the group": func(_ *settingsEnv, robin, owners int64) (string, string, string) {
			return "PATCH", "/api/users/" + itoa(robin), `{"version":"` + personVersion("Robin", []int64{owners}) + `","name":"Robin","group_ids":[]}`
		},
		"narrowing their group": func(_ *settingsEnv, _, owners int64) (string, string, string) {
			return "PATCH", "/api/groups/" + itoa(owners), `{"name":"Second owners","perms":["view"],"all_collections":true,"collection_ids":[]}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := lockEnv(t)
			ownerAt(t, e, wrong)
			ctx := context.Background()
			owners, err := e.f.Auth.CreateGroup(ctx, auth.Group{Name: "Second owners", Perms: everyPerm, AllCollections: true})
			if err != nil {
				t.Fatal(err)
			}
			robin, err := e.f.Auth.AddUser(ctx, "robin@example.com", "Robin", []int64{owners})
			if err != nil {
				t.Fatal(err)
			}
			givePassword(t, e, robin)
			method, path, body := change(e, robin, owners)
			if out := wantAt(t, e, 400, right, method, path, body); !strings.Contains(out, wrong) {
				t.Errorf("the refusal does not say which address: %s", out)
			}
			code, out := e.from(wrong, method, path, body)
			if code >= 300 {
				t.Errorf("from the address itself: %d %s", code, out)
			}
		})
	}
}

// A page opened before someone tightened a setting must not loosen it again.
func TestASigninOrProxySaveFromAnEarlierReadIsRefused(t *testing.T) {
	e, _ := lockEnv(t)
	makeOwner(t, e)
	givePassword(t, e, e.f.Alex)
	signin := func() api.SigninSettings { return readAs[api.SigninSettings](t, e, "/api/settings/signin") }
	proxies := func() api.ProxySettings { return readAs[api.ProxySettings](t, e, "/api/settings/proxies") }
	body := func(version string, days int) string {
		return `{"mode":"own","passkeys":true,"password_code":true,"session_days":` + itoa(int64(days)) + `,"version":"` + version + `"}`
	}
	proxy := func(version, cidrs string) string {
		return `{"cidrs":[` + cidrs + `],"header":"X-Forwarded-For","version":"` + version + `"}`
	}
	stale := func(method, path, body string) {
		t.Helper()
		if out := e.ok(t, 409, method, path, body); !strings.Contains(out, `"stale":true`) {
			t.Errorf("%s %s: %s", method, path, out)
		}
	}

	opened := signin().Version
	e.ok(t, 200, "PUT", "/api/settings/signin", body(opened, 1))
	// The same person saves again from what that save answered.
	e.ok(t, 200, "PUT", "/api/settings/signin", body(signin().Version, 7))
	stale("PUT", "/api/settings/signin", body(opened, 30))
	stale("POST", "/api/settings/signin/test", body(opened, 30))
	// It is said to be out of date before anything is said about who it would lock out.
	stale("PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":false,"version":"`+opened+`"}`)
	if got := signin().SessionDays; got != 7 {
		t.Errorf("sessions last %d days", got)
	}
	// A client that sends no version is served as before.
	e.ok(t, 200, "PUT", "/api/settings/signin", body("", 30))

	read := proxies().Version
	e.ok(t, 200, "PUT", "/api/settings/proxies", proxy(read, `"192.0.2.10"`))
	e.ok(t, 200, "PUT", "/api/settings/proxies", proxy(proxies().Version, `"192.0.2.11"`))
	stale("PUT", "/api/settings/proxies", proxy(read, ``))
	if got := proxies().CIDRs; len(got) != 1 {
		t.Errorf("proxies: %v", got)
	}
}
