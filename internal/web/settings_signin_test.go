package web

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/settings"
)

func TestSigninMethodsAndSessionDaysAreSavedAndReturned(t *testing.T) {
	e := newSettingsEnv(t)
	out := e.ok(t, 200, "GET", "/api/settings/signin", "")
	if !strings.Contains(out, `"passkeys":true`) || !strings.Contains(out, `"password_code":true`) || !strings.Contains(out, `"session_days":30`) {
		t.Fatalf("defaults: %s", out)
	}
	if err := e.f.Settings.Put(context.Background(), settings.KeyPublicURL, "https://archive.example.com"); err != nil {
		t.Fatal(err)
	}
	makeOwner(t, e)
	givePasskey(t, e, e.f.Alex)
	out = e.ok(t, 200, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":false,"session_days":7}`)
	if !strings.Contains(out, `"password_code":false`) || !strings.Contains(out, `"session_days":7`) {
		t.Errorf("saved: %s", out)
	}
	cfg, _ := e.f.Settings.SignIn(context.Background())
	if !cfg.Passkeys || cfg.PasswordCode || cfg.SessionDays != 7 {
		t.Errorf("stored: %+v", cfg)
	}
	// Leaving the length out keeps it.
	e.ok(t, 200, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":true}`)
	if cfg, _ := e.f.Settings.SignIn(context.Background()); cfg.SessionDays != 7 {
		t.Errorf("a missing length changed it to %d", cfg.SessionDays)
	}
	for _, bad := range []string{
		`{"mode":"own","passkeys":false,"password_code":false,"session_days":7}`,
		`{"mode":"own","passkeys":true,"password_code":true,"session_days":400}`,
		`{"mode":"own","passkeys":true,"password_code":true,"session_days":-1}`,
	} {
		e.ok(t, 400, "PUT", "/api/settings/signin", bad)
	}
}

func TestDeletingAPersonWhoOwnsDocumentsDisablesThemAndKeepsTheDocuments(t *testing.T) {
	e := newSettingsEnv(t)
	sam := "/api/users/" + itoa(e.f.Sam)
	makeOwner(t, e) // removing someone needs everything they hold
	e.ok(t, 204, "DELETE", sam, "")
	if got := e.do(e.f.Sam, "GET", "/api/collections", "").Code; got != 401 {
		t.Errorf("the removed person's session: %d, want 401", got)
	}
	var docs int
	if err := e.f.DB.R.QueryRow(`SELECT count(*) FROM documents WHERE owner_id = ?`, e.f.Sam).Scan(&docs); err != nil || docs == 0 {
		t.Errorf("documents kept: %d %v", docs, err)
	}
	if list := e.ok(t, 200, "GET", "/api/users", ""); strings.Contains(list, `"Sam"`) {
		t.Errorf("the removed person is still listed: %s", list)
	}
	e.ok(t, 404, "PATCH", sam, `{"name":"Sam","email":"","group_ids":[]}`)
	e.ok(t, 404, "POST", sam+"/passkey-link", "")
	e.ok(t, 404, "DELETE", sam, "")
}

func TestSigninPublicAddressRoundTripsAndRefusesBadOnes(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	out := e.ok(t, 200, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":true,"public_url":"https://docs.example.com/"}`)
	if !strings.Contains(out, `"public_url":"https://docs.example.com"`) {
		t.Fatalf("saved: %s", out)
	}
	// Leaving it out keeps it.
	e.ok(t, 200, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":true}`)
	if u, _ := e.f.Settings.PublicURL(context.Background()); u != "https://docs.example.com" {
		t.Errorf("a missing address changed it to %q", u)
	}
	for _, bad := range []string{"docs.example.com", "http://docs.example.com", "https://docs.example.com/x", "https://u:p@docs.example.com"} {
		e.ok(t, 400, "PUT", "/api/settings/signin", `{"mode":"own","passkeys":true,"password_code":true,"public_url":"`+bad+`"}`)
	}
}
