package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/mail"
)

func (e *settingsEnv) putMail(t *testing.T, extra string) (int, string) {
	t.Helper()
	rec := e.do(e.f.Alex, "PUT", "/api/settings/mail", `{"server":"mail.example.net","port":993,"login":"a","accept_for":"in@example.com","senders":[]`+extra+`}`)
	return rec.Code, rec.Body.String()
}

func TestMailIntervalAndSecurityAreSavedAndShown(t *testing.T) {
	e := newSettingsEnv(t)
	code, body := e.putMail(t, `,"security":"starttls","interval_minutes":30`)
	var out struct {
		Security string `json:"security"`
		Interval int    `json:"interval_minutes"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != 200 || out.Security != "starttls" || out.Interval != 30 {
		t.Fatalf("saved: %d %s", code, body)
	}
	cfg, _ := e.f.Settings.Mail(context.Background())
	if cfg.Security != "starttls" || cfg.IntervalMinutes != 30 {
		t.Errorf("stored: %+v", cfg)
	}
	// Leaving them out keeps both while the port is unchanged.
	e.putMail(t, ``)
	if cfg, _ = e.f.Settings.Mail(context.Background()); cfg.IntervalMinutes != 30 || cfg.Security != "starttls" {
		t.Errorf("after a save without them: %+v", cfg)
	}
}

func TestChangingThePortDoesNotKeepTheOldSecurity(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/mail", `{"server":"mail.example.net","port":143,"login":"a","accept_for":"in@example.com","senders":[]}`)
	if cfg, _ := e.f.Settings.Mail(context.Background()); cfg.Security != "starttls" {
		t.Fatalf("port 143: %+v", cfg)
	}
	if code, _ := e.putMail(t, ``); code != 200 {
		t.Fatal(code)
	}
	if cfg, _ := e.f.Settings.Mail(context.Background()); cfg.Security != "tls" {
		t.Errorf("port 993 kept the old security: %+v", cfg)
	}
}

func TestASaveWithoutSecurityKeepsTheChosenSecurityOnAnUnchangedPort(t *testing.T) {
	e := newSettingsEnv(t)
	body := func(extra string) string {
		return `{"server":"mail.example.net","port":2525,"login":"a","accept_for":"in@example.com","senders":[]` + extra + `}`
	}
	for _, sec := range []string{"none", "starttls"} {
		e.ok(t, 200, "PUT", "/api/settings/mail", body(`,"security":"`+sec+`"`))
		e.ok(t, 200, "PUT", "/api/settings/mail", body(``))
		if cfg, _ := e.f.Settings.Mail(context.Background()); cfg.Security != sec {
			t.Errorf("saved %s on port 2525, a save without it left %q", sec, cfg.Security)
		}
	}
}

func TestMailIntervalAndSecurityAreChecked(t *testing.T) {
	e := newSettingsEnv(t)
	for _, extra := range []string{`,"interval_minutes":4`, `,"interval_minutes":1441`, `,"interval_minutes":-1`, `,"security":"ssl"`} {
		if code, _ := e.putMail(t, extra); code != 400 {
			t.Errorf("%s: status %d, want 400", extra, code)
		}
	}
	if code, _ := e.putMail(t, `,"security":"none","interval_minutes":5`); code != 200 {
		t.Errorf("an explicit none was refused: %d", code)
	}
}

func TestMailSettingsShowTheLastCheckAndSkippedMail(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	at := time.Date(2026, 12, 21, 9, 44, 0, 0, time.UTC)
	e.mail.status = mail.Status{State: "error", Message: "x", CheckedAt: at, RecentSkipped: []mail.Skipped{{At: at, From: "bills@example.com", Subject: "Statement", Outcome: "Message too large"}}}
	var out struct {
		LastCheckAt   string                                        `json:"last_check_at"`
		RecentSkipped []struct{ At, From, Subject, Outcome string } `json:"recent_skipped"`
	}
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/settings/mail", "")), &out); err != nil {
		t.Fatal(err)
	}
	if out.LastCheckAt != "2026-12-21T09:44:00Z" || len(out.RecentSkipped) != 1 || out.RecentSkipped[0].Outcome != "Message too large" || out.RecentSkipped[0].From != "bills@example.com" {
		t.Errorf("response: %+v", out)
	}
}

func TestHowManyDocumentsWereFiledIsForThoseWhoSeeEveryCollection(t *testing.T) {
	e := newSettingsEnv(t)
	e.mail.status = mail.Status{RecentSkipped: []mail.Skipped{{Outcome: "Dropped by Alex. Partly filed: 2 documents are in the archive"}}}
	if got := e.ok(t, 200, "GET", "/api/settings/mail", ""); strings.Contains(got, "Dropped by Alex") {
		t.Errorf("some collections: %s", got)
	}
	grantEverything(t, e.f, e.f.Alex)
	if got := e.ok(t, 200, "GET", "/api/settings/mail", ""); !strings.Contains(got, "2 documents are in the archive") {
		t.Errorf("every collection: %s", got)
	}
}
