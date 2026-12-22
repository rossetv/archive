package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

// mailTries keeps what the mail service was last asked to try.
type mailTries struct {
	*fakeMail
	tried    settings.Mail
	password *string
}

func (m *mailTries) TestConfig(_ context.Context, cfg settings.Mail, password *string) (string, error) {
	m.tried, m.password = cfg, password
	return "", nil
}

func newMailEnv(t *testing.T) (*settingsEnv, *mailTries) {
	t.Helper()
	e := newSettingsEnv(t)
	m := &mailTries{fakeMail: e.mail}
	e.deps.Mail = m
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	return e, m
}

func mailBody(t *testing.T, edit func(*api.MailSettingsRequest), e *settingsEnv, senders ...string) string {
	t.Helper()
	req := api.MailSettingsRequest{Server: "mail.example.net", Port: 993, Security: "tls", Login: "a@example.net", AcceptFor: "in@example.org", ReadFolder: "INBOX"}
	for _, a := range senders {
		req.Senders = append(req.Senders, api.AllowedSenderInput{Address: a, UserID: e.f.Alex})
	}
	if edit != nil {
		edit(&req)
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestASenderWrittenAsADomainCoversEveryoneThere(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	out := e.ok(t, 200, "PUT", "/api/settings/mail", mailBody(t, nil, e, "@Example.com"))
	if !strings.Contains(out, `"*@example.com"`) {
		t.Errorf("saved senders: %s", out)
	}
	for _, bad := range []string{"sam@", "@", "example.com"} {
		out := e.ok(t, 400, "PUT", "/api/settings/mail", mailBody(t, nil, e, "ok@example.com", bad))
		var got struct{ Error string }
		if err := json.Unmarshal([]byte(out), &got); err != nil || !strings.Contains(got.Error, `"`+bad+`"`) {
			t.Errorf("sender %q: the refusal does not name it: %s", bad, out)
		}
	}
}

func TestCheckNowIsRefusedUntilTheMailboxIsSetUp(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 409, "POST", "/api/settings/mail/poll", "")
	e.ok(t, 200, "PUT", "/api/settings/mail", mailBody(t, nil, e))
	// There is still no password to log in with.
	e.ok(t, 409, "POST", "/api/settings/mail/poll", "")
	if err := e.deps.Secrets.Set(t.Context(), secrets.MailPassword, "mail.example.net", "pw"); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 204, "POST", "/api/settings/mail/poll", "")
	// Under another installation key the saved password cannot be read.
	sec, err := secrets.New(t.Context(), e.f.DB, secrets.Key{9})
	if err != nil {
		t.Fatal(err)
	}
	e.deps.Secrets = sec
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	if out := e.ok(t, 409, "POST", "/api/settings/mail/poll", ""); !strings.Contains(out, "password again") {
		t.Errorf("refusal: %s", out)
	}
}

func TestTestingTypedValuesTriesWhatWasTypedAndSavesNothing(t *testing.T) {
	e, m := newMailEnv(t)
	typed := mailBody(t, func(r *api.MailSettingsRequest) {
		r.Server, r.Port, r.Security, r.ProcessedFolder = " imap.example.net ", 143, "", "Filed"
		pw := "typed"
		r.Password = api.SecretUpdate{Present: true, Value: &pw}
	}, e)
	out := e.ok(t, 200, "POST", "/api/settings/mail/test", typed)
	got := m.tried
	if got.Host != "imap.example.net" || got.Port != 143 || got.Security != "starttls" || got.ProcessedFolder != "Filed" || m.password == nil || *m.password != "typed" {
		t.Errorf("tried %+v with password %v", got, m.password)
	}
	if !strings.Contains(out, `"ok":true`) {
		t.Errorf("answer: %s", out)
	}
	if cfg, err := e.deps.Store.Mail(t.Context()); err != nil || cfg.Host != "" {
		t.Errorf("testing saved %+v, %v", cfg, err)
	}
	// Left out, the password is the saved one, which the mail service gives only to its own server.
	e.ok(t, 200, "POST", "/api/settings/mail/test", mailBody(t, nil, e))
	if m.password != nil {
		t.Errorf("a password was made up: %v", *m.password)
	}
}

// The pages send {} for a request with nothing to say.
func TestTestingAnUntouchedFormTriesTheSavedMailbox(t *testing.T) {
	e, m := newMailEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/mail", mailBody(t, nil, e))
	for _, body := range []string{"", "{}"} {
		m.tried.Host = ""
		e.ok(t, 200, "POST", "/api/settings/mail/test", body)
		if m.tried.Host != "mail.example.net" || m.password != nil {
			t.Errorf("body %q: tried %q", body, m.tried.Host)
		}
	}
}

func TestTryingTheSavedPasswordWithWeakerSecurityIsLogged(t *testing.T) {
	e, _ := newMailEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/mail", mailBody(t, nil, e))
	logged := func() (n int) {
		t.Helper()
		if err := e.f.DB.R.QueryRowContext(t.Context(), `SELECT count(*) FROM security_log WHERE detail LIKE '%"tested":true%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	try := func(security string) {
		t.Helper()
		e.ok(t, 200, "POST", "/api/settings/mail/test", mailBody(t, func(r *api.MailSettingsRequest) { r.Security = security }, e))
	}
	try("tls")
	if logged() != 0 {
		t.Error("an ordinary test was logged")
	}
	try("none")
	if logged() != 1 {
		t.Error("a weaker test left no line")
	}
}

func TestASaveOfTheEmailPageFromAnEarlierReadDropsNoSettingMadeSince(t *testing.T) {
	e := newSettingsEnv(t)
	body := func(version, accept string) string {
		return mailBody(t, func(r *api.MailSettingsRequest) { r.Version, r.AcceptFor = version, accept }, e)
	}
	read := func() api.MailSettingsResponse { return readAs[api.MailSettingsResponse](t, e, "/api/settings/mail") }
	opened := read().Version
	e.ok(t, 200, "PUT", "/api/settings/mail", body(opened, "docs@example.com"))
	opened = read().Version
	e.ok(t, 200, "PUT", "/api/settings/mail", body(opened, "docs@example.com, more@example.com"))
	e.ok(t, 409, "PUT", "/api/settings/mail", body(opened, "docs@example.com"))
	if got := read().AcceptFor; !strings.Contains(got, "more@example.com") {
		t.Errorf("accept for %q", got)
	}
}

func TestAWeakerTestIsLoggedAsATest(t *testing.T) {
	e, _ := newMailEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/mail", mailBody(t, nil, e))
	e.ok(t, 200, "POST", "/api/settings/mail/test", mailBody(t, func(r *api.MailSettingsRequest) { r.Security = "none" }, e))
	newest := readAs[api.SecurityLogResponse](t, e, "/api/security-log").Entries[0].What
	if !strings.HasPrefix(newest, "Tried") {
		t.Errorf("logged as %q", newest)
	}
}
