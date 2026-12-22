package test

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/settings"
)

func TestDocumentsSentWhileTheProviderIsDownAreKeptAndFinishWhenItReturns(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	r.ai.set(func() { r.ai.status = 503 })

	id := web.upload(t, map[string][]byte{"bill.pdf": pdfOf("Electricity bill from Acme Energy for March 2026.")})[0]
	poll(t, "a failed attempt is recorded", func() bool { return r.retryError() != "" })

	// Nothing is lost: the document is stored, still in the Library, and a retry is scheduled.
	if got := r.retryError(); !strings.Contains(got, "AI provider unavailable, will retry") {
		t.Errorf("the pending retry says %q", got)
	}
	if lib := web.documents(t, ""); lib.Total != 1 || lib.Documents[0].ID != id {
		t.Fatalf("library during the outage = %+v", lib)
	}
	d := web.document(t, id)
	if d.Status != "needs" || d.Reason != "AI provider unavailable, will retry" {
		t.Fatalf("during the outage: status %q reason %q", d.Status, d.Reason)
	}
	if got := web.warnings(t); len(got) != 1 || got[0].State == "ok" {
		t.Errorf("warnings during the outage = %+v", got)
	}
	if _, err := r.app.Files.Open(r.sha(id)); err != nil {
		t.Errorf("the original is not stored: %v", err)
	}

	// The provider returns and the retry comes due: no one has to do anything.
	r.ai.set(func() { r.ai.status = 0 })
	r.exec(`UPDATE jobs SET run_after = 0 WHERE state = 'queued'`)
	r.app.Queue.Wake()
	var ready api.DocumentResponse
	poll(t, "the document is ready", func() bool { ready = web.document(t, id); return ready.Status == "ready" })
	if ready.Title != "Electricity bill" {
		t.Errorf("after the provider returned: title %q", ready.Title)
	}
	if ready.Reason != "" {
		t.Errorf("a finished document keeps the reason %q", ready.Reason)
	}
	if got := web.warnings(t); len(got) != 0 {
		t.Errorf("warnings after the provider returned = %+v", got)
	}
}

func (c *client) warnings(t *testing.T) []api.HealthPart {
	var me api.MeResponse
	c.get("/api/me").want(t, 200).into(t, &me)
	return me.Warnings
}

func (r *rig) retryError() string {
	var s string
	_ = r.app.DB.R.QueryRow(`SELECT COALESCE(MAX(last_error), '') FROM jobs WHERE state = 'queued'`).Scan(&s)
	return s
}

func (r *rig) sha(id int64) string {
	var s string
	must(r.t, r.app.DB.R.QueryRow(`SELECT sha256 FROM documents WHERE id = ?`, id).Scan(&s))
	return s
}

func TestWrongAudienceLocksOutTheAdminAndTheRecoveryLinkFixesIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)

	wrong := api.SigninSettings{Mode: "sso", Passkeys: true, PasswordCode: true,
		Gateway: api.Gateway{TeamName: "example.cloudflareaccess.com", Audiences: []string{"a-wrong-audience-tag"}}}
	// The screen saves no value the request itself cannot prove, so a wrong one is what a
	// change on the gateway's side leaves behind.
	web.send("PUT", "/api/settings/signin", wrong).want(t, 400)
	must(t, r.app.Settings.Put(context.Background(), settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare,
		CFTeamDomain: wrong.Gateway.TeamName, WebAudience: wrong.Gateway.Audiences[0], Passkeys: true, PasswordCode: true, SessionDays: 30}))
	web.get("/api/me").want(t, 401)

	// The recovery command, run in the container while the server runs.
	link, _, err := app.Recover(context.Background(), app.Config{Data: r.data})
	must(t, err)
	token, ok := strings.CutPrefix(link, publicURL+"/#/recover/")
	if !ok || token == "" {
		t.Fatalf("recovery link = %q", link)
	}
	rescue := r.browser()
	rescue.send("POST", "/api/recovery/"+token, nil).want(t, 200)
	if again := r.browser().send("POST", "/api/recovery/"+token, nil); again.Code == 200 {
		t.Error("the one-time link worked twice")
	}

	// A recovery session fixes sign-in and nothing else.
	rescue.get("/api/documents").want(t, 403)
	var cur api.SigninSettings
	rescue.get("/api/settings/signin").want(t, 200).into(t, &cur)
	if cur.Mode != "sso" {
		t.Fatalf("settings show mode %q", cur.Mode)
	}
	// The gateway's own values are put right through the gateway. Without it, the way out is to
	// leave it, which takes a way to sign in first.
	cur.Mode = "own"
	rescue.send("PUT", "/api/settings/signin", cur).want(t, 400)
	enrolPasskey(t, rescue)
	rescue.send("PUT", "/api/settings/signin", cur).want(t, 200)

	web.get("/api/me").want(t, 200)
}

func TestStrangerSetsUpDirectSignInPasskeyAIKeyAndConnectsTheirClaude(t *testing.T) {
	t.Parallel()
	r := newRig(t, rigOpts{bare: true})
	ctx := context.Background()
	link, err := r.app.SetupLink(ctx, app.Config{Addr: ":8080"})
	must(t, err)
	token, ok := strings.CutPrefix(link, "http://localhost:8080/#/setup/")
	if !ok {
		t.Fatalf("setup link from the log = %q", link)
	}

	web := r.browser()
	var info api.SetupInfoResponse
	web.get("/api/setup/"+token).want(t, 200).into(t, &info)
	if !info.Valid {
		t.Fatal("the setup link is not valid")
	}
	var enrol api.EnrolResponse
	web.send("POST", "/api/setup", api.SetupRequest{Token: token, Name: "Robin", Email: "robin@example.com",
		Method: "passkey", PublicURL: publicURL}).want(t, 200).into(t, &enrol)
	if enrol.Passkey == nil {
		t.Fatalf("setup asked for no passkey: %+v", enrol)
	}
	au := newAuthenticator(t)
	web.send("POST", "/api/passkeys/finish", api.PasskeyFinishRequest{Ceremony: enrol.Passkey.Ceremony, Name: "Phone",
		Credential: au.register(t, challengeOf(t, enrol.Passkey.Options))}).want(t, 204)
	web.get("/api/setup/"+token).want(t, 200).into(t, &info)
	if info.Valid {
		t.Error("the setup link can be used again")
	}

	web.send("PUT", "/api/settings/signin", api.SigninSettings{Mode: "own", Passkeys: true, PasswordCode: false}).want(t, 200)
	web.send("PUT", "/api/settings/ai", map[string]any{
		"openai_key": "sk-example-not-a-real-key",
		"read":       api.AIStep{Provider: "openai", Model: "fake-model"},
		"classify":   api.AIStep{Provider: "openai", Model: "fake-model"},
		"embed":      api.AIStep{Provider: "openai", Model: "fake-embedding"},
	}).want(t, 200)
	var ais api.AISettingsResponse
	raw := web.get("/api/settings/ai").want(t, 200)
	raw.into(t, &ais)
	if !ais.OpenAIKey.Set || strings.Contains(string(raw.Body), "sk-example-not-a-real-key") {
		t.Errorf("the saved key is shown again or missing: %s", raw.Body)
	}

	var robin api.MeResponse
	web.get("/api/me").want(t, 200).into(t, &robin)

	// Signing out and back in works with the passkey registered during setup.
	web.send("POST", "/api/logout", nil).want(t, 204)
	web.get("/api/me").want(t, 401)
	var begin api.PasskeyBeginResponse
	web.send("POST", "/api/login/passkey/begin", nil).want(t, 200).into(t, &begin)
	web.send("POST", "/api/login/passkey/finish", api.PasskeyFinishRequest{Ceremony: begin.Ceremony,
		Credential: au.assert(challengeOf(t, begin.Options), robin.User.ID)}).want(t, 200)

	cl := r.connectClaude(web)
	id := web.upload(t, map[string][]byte{"note.pdf": pdfOf("A note about the boiler service from Acme Energy.")})[0]
	web.settled(t, id)
	var found struct {
		Total int `json:"total"`
	}
	cl.ok("search_documents", map[string]any{"query": "boiler"}, &found)
	if found.Total != 1 {
		t.Errorf("Robin's own Claude found %d documents", found.Total)
	}
	if got := cl.tools(); !contains(strings.Join(got, ","), "search_documents") {
		t.Errorf("tools = %v", got)
	}
}
