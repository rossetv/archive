package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/settings"
)

// Alex and Sam are both owners. Each change is refused while it would leave no owner able
// to sign in, and goes through once enough gives somebody a way in.
func TestAnOwnerWhoCanSignInAlwaysRemains(t *testing.T) {
	const elsewhere = "https://archive.example.com:8443"
	both := settings.SignIn{Mode: settings.ModeDirect, Passkeys: true, PasswordCode: true, SessionDays: 30}
	passkeys, passwords := both, both
	passkeys.PasswordCode, passwords.Passkeys = false, false
	gateway := settings.SignIn{Mode: settings.ModeCloudflare, CFTeamDomain: lockTeam, WebAudience: "web-aud", Passkeys: true, SessionDays: 30}

	type home struct {
		*settingsEnv
		alex, sam *http.Cookie
		group     map[int64]int64
		token     string // the gateway's, "" without one
		signs     func(email string) string
		origin    string
	}
	person := func(id int64) string { return "/api/users/" + itoa(id) }
	call := func(t *testing.T, h *home, who *http.Cookie, method, path, body string) (int, string) {
		t.Helper()
		r := h.f.as(h.f.Alex, method, path, strings.NewReader(body))
		r.Header.Del("Cookie")
		r.AddCookie(who)
		r.Header.Set("Origin", h.origin)
		if h.token != "" {
			r.Header.Set(cfaccess.Header, h.token)
		}
		rec := httptest.NewRecorder()
		h.h.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}
	leaves := func(t *testing.T, h *home, who *http.Cookie, id int64) (int, string) {
		t.Helper()
		return call(t, h, who, "PATCH", person(id), fmt.Sprintf(`{"version":%q,"name":"Alex","group_ids":[]}`, personVersion("Alex", []int64{h.group[id]})))
	}
	samRemovesAlex := func(t *testing.T, h *home) (int, string) { return call(t, h, h.sam, "DELETE", person(h.f.Alex), "") }
	alexRemovesSam := func(t *testing.T, h *home) (int, string) { return call(t, h, h.alex, "DELETE", person(h.f.Sam), "") }
	samGetsAPasskey := func(t *testing.T, h *home) { givePasskey(t, h.settingsEnv, h.f.Sam) }
	samGetsAPassword := func(t *testing.T, h *home) { givePassword(t, h.settingsEnv, h.f.Sam) }

	for name, c := range map[string]struct {
		cfg    settings.SignIn
		has    func(t *testing.T, h *home)
		change func(t *testing.T, h *home) (int, string)
		enough func(t *testing.T, h *home) // nil when the change is harmless as it is
	}{
		"removing the one with a passkey, passwords off": {passkeys, func(t *testing.T, h *home) {
			givePasskey(t, h.settingsEnv, h.f.Alex)
			givePassword(t, h.settingsEnv, h.f.Sam)
		}, samRemovesAlex, samGetsAPasskey},
		"taking out of the group the one with a password, passkeys off": {passwords, func(t *testing.T, h *home) {
			givePassword(t, h.settingsEnv, h.f.Alex)
			givePasskey(t, h.settingsEnv, h.f.Sam)
		}, func(t *testing.T, h *home) (int, string) { return leaves(t, h, h.sam, h.f.Alex) }, samGetsAPassword},
		"narrowing the group of the one with a password": {passwords, func(t *testing.T, h *home) {
			givePassword(t, h.settingsEnv, h.f.Alex)
		}, func(t *testing.T, h *home) (int, string) {
			g := h.group[h.f.Alex]
			return call(t, h, h.sam, "PATCH", "/api/groups/"+itoa(g), `{"version":"`+groupVersionNow(t, h.settingsEnv, g)+`","name":"Readers","perms":["view"],"collection_ids":[]}`)
		}, samGetsAPassword},
		"giving up ownership to somebody who never set anything up": {both, func(t *testing.T, h *home) {
			givePassword(t, h.settingsEnv, h.f.Alex)
		}, func(t *testing.T, h *home) (int, string) { return leaves(t, h, h.alex, h.f.Alex) }, samGetsAPasskey},
		"removing the other after one's own last passkey": {both, func(t *testing.T, h *home) {
			givePasskey(t, h.settingsEnv, h.f.Alex)
			givePassword(t, h.settingsEnv, h.f.Sam)
			var id int64
			if err := h.f.DB.R.QueryRow(`SELECT id FROM passkeys WHERE user_id = ?`, h.f.Alex).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if code, out := call(t, h, h.alex, "DELETE", "/api/passkeys/"+itoa(id), ""); code != http.StatusNoContent {
				t.Fatalf("removing the passkey: %d %s", code, out)
			}
		}, alexRemovesSam, func(t *testing.T, h *home) { givePassword(t, h.settingsEnv, h.f.Alex) }},
		"leaving a passkey that nothing shows to work": {both, func(t *testing.T, h *home) {
			givePassword(t, h.settingsEnv, h.f.Alex)
			givePasskeyFor(t, h.settingsEnv, h.f.Sam, "")
		}, samRemovesAlex, samGetsAPassword},
		"the only one the gateway is known to let in giving up ownership": {gateway, func(*testing.T, *home) {},
			func(t *testing.T, h *home) (int, string) { return leaves(t, h, h.alex, h.f.Alex) },
			func(_ *testing.T, h *home) { h.token = h.signs("sam@example.com") }},
		"behind the gateway, removing somebody else": {gateway, func(*testing.T, *home) {}, alexRemovesSam, nil},
		"with passkeys only, removing one of two from another address": {passkeys, func(t *testing.T, h *home) {
			givePasskey(t, h.settingsEnv, h.f.Alex)
			givePasskey(t, h.settingsEnv, h.f.Sam)
			h.origin = elsewhere
		}, samRemovesAlex, nil},
		"removing somebody while no owner has a way in": {both, func(*testing.T, *home) {}, alexRemovesSam, nil},
	} {
		t.Run(name, func(t *testing.T) {
			verifier, token := fakeAccess(t)
			fix := newFixEnv(t, nil, verifier)
			f := fix.sweepFixture
			ctx := context.Background()
			h := &home{settingsEnv: &settingsEnv{f: f, h: fix.h}, alex: fix.session(t, f.Alex, auth.KindNormal, true), sam: fix.session(t, f.Sam, auth.KindNormal, true),
				group: map[int64]int64{}, origin: authTestURL, signs: func(email string) string { return token(email, "web-aud") }}
			for _, id := range []int64{f.Alex, f.Sam} {
				g, err := f.Auth.CreateGroup(ctx, auth.Group{Name: "Owners " + itoa(id), Perms: everyPerm, AllCollections: true})
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Auth.SetUserGroups(ctx, id, []int64{g}); err != nil {
					t.Fatal(err)
				}
				h.group[id] = g
			}
			f.AlexCookie, f.SamCookie = h.alex, h.sam
			c.has(t, h)
			if err := f.Settings.Put(ctx, settings.KeySignIn, c.cfg); err != nil {
				t.Fatal(err)
			}
			if c.cfg.Mode == settings.ModeCloudflare {
				h.token = h.signs("alex@example.com")
			}
			if c.enough != nil {
				if code, out := c.change(t, h); code != http.StatusBadRequest || !strings.Contains(out, "Give another owner a way to sign in first") {
					t.Fatalf("with nobody left who can sign in: %d %s, want a refusal", code, out)
				}
				c.enough(t, h)
			}
			if code, out := c.change(t, h); code >= 300 {
				t.Errorf("with somebody who can sign in: %d %s", code, out)
			}
		})
	}
}

func TestAPasskeyIsNotRemovedOnTheStrengthOfAnotherOwnersUntriedOne(t *testing.T) {
	e := newFixEnv(t, nil, nil)
	s := &settingsEnv{f: e.sweepFixture}
	makeOwner(t, s)
	g, err := e.Auth.CreateGroup(context.Background(), auth.Group{Name: "More owners", Perms: everyPerm, AllCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Auth.SetUserGroups(context.Background(), e.Sam, []int64{g}); err != nil {
		t.Fatal(err)
	}
	givePasskey(t, s, e.Alex)
	givePasskeyFor(t, s, e.Sam, "")
	var id int64
	if err := e.DB.R.QueryRow(`SELECT id FROM passkeys WHERE user_id = ?`, e.Alex).Scan(&id); err != nil {
		t.Fatal(err)
	}
	rec := e.do("DELETE", "/api/passkeys/"+itoa(id), "", e.session(t, e.Alex, auth.KindNormal, true))
	if out := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(out, "have another owner sign in with theirs") {
		t.Errorf("%d %s", rec.Code, out)
	}
}
