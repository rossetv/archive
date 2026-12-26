package web

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

const (
	smtpPass  = "example-smtp-password"
	bucketKey = "example-secret-access-key"
)

// sesBody is an Amazon SES inbox as the page sends it; extra is more JSON members.
func sesBody(bucket, extra string) string {
	return `{"kind":"ses","region":"eu-west-1","bucket":"` + bucket + `","folder":"inbox","access_key_id":"AKIAIOSFODNN7EXAMPLE",` +
		`"accept_for":"docs@inbox.example.com","senders":[]` + extra + `}`
}

const mailboxBody = `{"server":"imap.example.com","port":993,"login":"docs","password":"example-mail-password","accept_for":"docs@example.com","senders":[]}`

// sendingBody is the confirmation page as sent; extra is more JSON members.
func sendingBody(port int, extra string) string {
	return fmt.Sprintf(`{"on":true,"server":"127.0.0.1","port":%d,"security":"none","login":"archive@example.com","from":"archive@example.com"%s}`, port, extra)
}

func sendingServer(t *testing.T) *fakes.SMTP {
	t.Helper()
	s, err := fakes.NewSMTP("none", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func decoded[T any](t *testing.T, raw string) (out T) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNoMailOrConfirmationAnswerHoldsASavedSecret(t *testing.T) {
	e := newSettingsEnv(t)
	smtp := sendingServer(t)
	var all strings.Builder
	call := func() {
		for _, c := range [][3]string{
			{"GET", "/api/settings/mail", ""}, {"POST", "/api/settings/mail/test", ""}, {"POST", "/api/settings/mail/poll", ""},
			{"GET", "/api/settings/confirmations", ""}, {"POST", "/api/settings/confirmations/test", ""},
			{"GET", "/api/health", ""}, {"GET", "/api/security-log", ""},
		} {
			all.WriteString(e.do(e.f.Alex, c[0], c[1], c[2]).Body.String())
		}
	}
	put := func(path, body string) { all.WriteString(e.ok(t, 200, "PUT", path, body)) }
	put("/api/settings/mail", mailboxBody)
	put("/api/settings/mail", sesBody("example-archive-inbox", `,"secret_key":"`+bucketKey+`"`))
	put("/api/settings/confirmations", sendingBody(smtp.Port(), `,"password":"`+smtpPass+`"`))
	call()
	// The fake refuses the login now: the failure is worded and stored.
	if err := smtp.SetMode(fakes.SMTPBadLogin); err != nil {
		t.Fatal(err)
	}
	call()
	// Under another installation key nothing saved can be read.
	sec, err := secrets.New(t.Context(), e.f.DB, secrets.Key{9})
	if err != nil {
		t.Fatal(err)
	}
	e.deps.Secrets = sec
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	call()
	put("/api/settings/mail", sesBody("example-archive-inbox", `,"secret_key":null`))
	put("/api/settings/confirmations", sendingBody(smtp.Port(), `,"password":null`))
	call()
	for _, secret := range []string{bucketKey, smtpPass, "example-mail-password"} {
		if strings.Contains(all.String(), secret) {
			t.Errorf("an answer holds the secret %q", secret)
		}
	}
}

func TestAChangeOfMailKindKeepsTheOtherInboxAndItsSecret(t *testing.T) {
	e := newSettingsEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/mail", mailboxBody)
	// What the page still holds of the mailbox, password included, is not this kind's to save.
	out := e.ok(t, 200, "PUT", "/api/settings/mail", sesBody("example-archive-inbox",
		`,"secret_key":"`+bucketKey+`","server":"other.example.net","password":null`))
	got := decoded[api.MailSettingsResponse](t, out)
	if got.Kind != "ses" || got.Server != "imap.example.com" || got.Folder != "inbox/" || !got.Password.Set || !got.SecretKey.Set {
		t.Errorf("after choosing Amazon SES: %+v", got)
	}
	out = e.ok(t, 200, "PUT", "/api/settings/mail", strings.Replace(mailboxBody, `,"password":"example-mail-password"`, `,"bucket":"elsewhere","secret_key":null`, 1))
	got = decoded[api.MailSettingsResponse](t, out)
	if got.Kind != "imap" || got.Bucket != "example-archive-inbox" || got.AccessKeyID == "" || !got.Password.Set || !got.SecretKey.Set {
		t.Errorf("after going back to a mailbox: %+v", got)
	}
	// Another bucket is another place: the key is not for it.
	out = e.ok(t, 200, "PUT", "/api/settings/mail", sesBody("example-other-bucket", ""))
	if got = decoded[api.MailSettingsResponse](t, out); got.SecretKey.Set || !got.Password.Set {
		t.Errorf("after a change of bucket: %+v", got)
	}
}

func TestAMailboxSavedWithoutAKindReadsAndSavesAsOne(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO settings (key, value) VALUES ('mail',
		'{"host":"imap.example.com","port":993,"security":"tls","username":"docs","accept_addresses":["docs@example.com"],"read_folder":"Scans","interval_minutes":15}')`); err != nil {
		t.Fatal(err)
	}
	got := decoded[api.MailSettingsResponse](t, e.ok(t, 200, "GET", "/api/settings/mail", ""))
	if got.Kind != "imap" || got.Server != "imap.example.com" {
		t.Fatalf("read as %+v", got)
	}
	e.ok(t, 200, "PUT", "/api/settings/mail", `{"server":"imap.example.com","port":993,"login":"docs","accept_for":"docs@example.com","read_folder":"Scans","senders":[]}`)
	cfg, err := e.f.Settings.Mail(t.Context())
	if err != nil || cfg.IsSES() || cfg.Host != "imap.example.com" || cfg.ReadFolder != "Scans" || cfg.IntervalMinutes != 15 || cfg.Security != "tls" {
		t.Errorf("saved as %+v, %v", cfg, err)
	}
}

func TestConfirmationsSendFromIsNeverAnAcceptedAddress(t *testing.T) {
	e := newSettingsEnv(t)
	accepting := strings.Replace(mailboxBody, `"accept_for":"docs@example.com"`, `"accept_for":"Archive@example.com"`, 1)
	e.ok(t, 200, "PUT", "/api/settings/mail", accepting)
	// Refused whether switched on or not.
	for _, on := range []string{"true", "false"} {
		out := e.ok(t, 400, "PUT", "/api/settings/confirmations", strings.Replace(sendingBody(25, ""), "true", on, 1))
		if !strings.Contains(out, "The inbox accepts this address") {
			t.Errorf("on %s: %s", on, out)
		}
	}
	e.ok(t, 200, "PUT", "/api/settings/mail", mailboxBody)
	e.ok(t, 200, "PUT", "/api/settings/confirmations", sendingBody(25, ""))
	for _, body := range []string{accepting, strings.Replace(sesBody("example-archive-inbox", ""), "docs@inbox.example.com", "archive@example.com", 1)} {
		if out := e.ok(t, 400, "PUT", "/api/settings/mail", body); !strings.Contains(out, "Confirmation emails are sent from archive@example.com") {
			t.Errorf("mail page: %s", out)
		}
	}
}

func TestTheTestConfirmationGoesOnlyToTheSignedInPerson(t *testing.T) {
	e := newSettingsEnv(t)
	smtp := sendingServer(t)
	typed := sendingBody(smtp.Port(), `,"password":"`+smtpPass+`","to":"stranger@example.net"`)
	out := e.ok(t, 200, "POST", "/api/settings/confirmations/test", typed)
	me, err := e.f.Auth.GetUser(t.Context(), e.f.Alex)
	if err != nil {
		t.Fatal(err)
	}
	if sent := smtp.Sent(); len(sent) != 1 || len(sent[0].To) != 1 || sent[0].To[0] != me.Email {
		t.Fatalf("answer %s; sent %+v", out, sent)
	}
	if cfg, err := e.f.Settings.Confirmations(t.Context()); err != nil || cfg.Host != "" {
		t.Errorf("testing saved %+v, %v", cfg, err)
	}
	// The saved password is for the server it was saved for and no other.
	e.ok(t, 200, "PUT", "/api/settings/confirmations", sendingBody(smtp.Port(), `,"password":"`+smtpPass+`"`))
	out = e.ok(t, 200, "POST", "/api/settings/confirmations/test", strings.Replace(sendingBody(smtp.Port(), ""), "127.0.0.1", "localhost", 1))
	if got := decoded[api.TestResult](t, out); got.OK || got.Message != "Enter the password again." || len(smtp.Sent()) != 1 {
		t.Errorf("another server: %+v, %d sent", got, len(smtp.Sent()))
	}
}

func TestARemovedConfirmationPasswordIsAskedForOnlyWithALogin(t *testing.T) {
	e := newSettingsEnv(t)
	smtp := sendingServer(t)
	e.ok(t, 200, "PUT", "/api/settings/confirmations", sendingBody(smtp.Port(), `,"password":"`+smtpPass+`"`))
	removed := sendingBody(smtp.Port(), `,"password":null`)
	out := e.ok(t, 400, "POST", "/api/settings/confirmations/test", removed)
	if !strings.Contains(out, "enter the password") || len(smtp.Sent()) != 0 {
		t.Errorf("with a login: %s, %d sent", out, len(smtp.Sent()))
	}
	out = e.ok(t, 200, "POST", "/api/settings/confirmations/test", strings.Replace(removed, `"login":"archive@example.com"`, `"login":""`, 1))
	if got := decoded[api.TestResult](t, out); !got.OK || len(smtp.Sent()) != 1 || smtp.Sent()[0].Password != "" {
		t.Errorf("without a login: %+v, %d sent", got, len(smtp.Sent()))
	}
}

func TestSavingConfirmationsNeedsAServerAndMakesWaitingEmailsDue(t *testing.T) {
	e := newSettingsEnv(t)
	out := e.ok(t, 400, "PUT", "/api/settings/confirmations", `{"on":true,"from":"archive@example.com"}`)
	if !strings.Contains(out, "Enter the server and the address to send from.") {
		t.Errorf("refusal: %s", out)
	}
	if _, err := e.f.DB.W.Exec(`INSERT INTO confirmations (ref, user_id, subject, inbox_addr, files, at, attempts, next_at)
		VALUES ('one', ?, 'Your bill', 'docs@example.com', '[]', 1, 2, 9999999999)`, e.f.Alex); err != nil {
		t.Fatal(err)
	}
	got := decoded[api.ConfirmationSettingsResponse](t, e.ok(t, 200, "PUT", "/api/settings/confirmations", `{"on":true,"server":"smtp.example.com","security":"starttls","from":"archive@example.com"}`))
	if got.Port != 587 || !got.On {
		t.Errorf("saved %+v", got)
	}
	var due int
	if err := e.f.DB.R.QueryRow(`SELECT count(*) FROM confirmations WHERE next_at = 0`).Scan(&due); err != nil || due != 1 {
		t.Errorf("%d emails due after the save, %v", due, err)
	}
	e.ok(t, 409, "PUT", "/api/settings/confirmations", `{"on":false,"version":"stale"}`)
}

func TestTryingTheSavedSendingPasswordWithWeakerSecurityIsLogged(t *testing.T) {
	e := newSettingsEnv(t)
	smtp := sendingServer(t)
	e.ok(t, 200, "PUT", "/api/settings/confirmations", strings.Replace(sendingBody(smtp.Port(), `,"password":"`+smtpPass+`"`), `"none"`, `"tls"`, 1))
	e.ok(t, 200, "POST", "/api/settings/confirmations/test", sendingBody(smtp.Port(), ""))
	var n int
	if err := e.f.DB.R.QueryRow(`SELECT count(*) FROM security_log WHERE detail LIKE '%"tested":true%'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d lines, %v", n, err)
	}
}

func TestAnAmazonMailInboxIsTriedAndCheckedInItsOwnWords(t *testing.T) {
	e, m := newMailEnv(t)
	for body, want := range map[string]string{
		`{"kind":"ses","region":"eu west","bucket":"example-archive-inbox","senders":[]}`: "check the AWS region",
		`{"kind":"ses","region":"eu-west-1","bucket":"Not/A.Name","senders":[]}`:          "check the bucket name",
		`{"kind":"ses","interval_minutes":1,"senders":[]}`:                                "check the inbox every",
	} {
		if out := e.ok(t, 400, "PUT", "/api/settings/mail", body); !strings.Contains(out, want) {
			t.Errorf("%s: %s", body, out)
		}
	}
	if out := e.ok(t, 409, "POST", "/api/settings/mail/poll", ""); strings.Contains(out, "bucket") {
		t.Errorf("a new install: %s", out)
	}
	out := e.ok(t, 200, "POST", "/api/settings/mail/test", sesBody("example-archive-inbox", ""))
	if got := decoded[api.TestResult](t, out); got.Message != "Archive can open the bucket." {
		t.Errorf("test: %+v", got)
	}
	if m.tried.Kind != settings.KindSES || m.tried.SESFolder != "inbox/" || m.password != nil {
		t.Errorf("tried %+v with key %v", m.tried, m.password)
	}
	e.ok(t, 200, "PUT", "/api/settings/mail", sesBody("example-archive-inbox", ""))
	if out := e.ok(t, 409, "POST", "/api/settings/mail/poll", ""); !strings.Contains(out, "Fill in the region, the bucket and the key first.") {
		t.Errorf("no key yet: %s", out)
	}
	email := func() string {
		for _, p := range decoded[api.HealthResponse](t, e.ok(t, 200, "GET", "/api/health", "")).Parts {
			if p.Key == "email" {
				return p.Summary
			}
		}
		return ""
	}
	if got := email(); got != "Enter the secret access key again." {
		t.Errorf("email card: %q", got)
	}
	if err := e.deps.Secrets.Set(context.Background(), secrets.SESSecretKey, "eu-west-1/example-archive-inbox", bucketKey); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 204, "POST", "/api/settings/mail/poll", "")
	noAddress := strings.Replace(sesBody("example-archive-inbox", ""), "docs@inbox.example.com", "", 1)
	e.ok(t, 200, "PUT", "/api/settings/mail", noAddress)
	if out := e.ok(t, 409, "POST", "/api/settings/mail/poll", ""); !strings.Contains(out, "Enter the address to accept mail for, then save.") {
		t.Errorf("no address: %s", out)
	}
	e.ok(t, 200, "PUT", "/api/settings/mail", sesBody("example-archive-inbox", ""))
	todo := e.ok(t, 200, "GET", "/api/health", "")
	if strings.Contains(todo, "Set up the email inbox") {
		t.Errorf("a set-up bucket is still to do: %s", todo)
	}
}
