package confirm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
)

const password = "made-up-password"

type env struct {
	t    *testing.T
	d    *db.DB
	svc  *Service
	smtp *fakes.SMTP
	now  time.Time
}

func newEnv(t *testing.T, security string) *env {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	srv, err := fakes.NewSMTP(security, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	sec, err := secrets.New(ctx, d, secrets.Key{})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, d: d, smtp: srv, now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	now := func() time.Time { return e.now }
	e.svc = &Service{DB: d, Settings: settings.New(d), Secrets: sec, Auth: &auth.Service{DB: d, Now: now}, Health: health.New(), Now: now}
	e.svc.dialer.Roots = srv.Roots
	// Alex sees Household only.
	e.sql(`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.org', 1), (2, 'sam@example.org', 1)`)
	e.sql(`INSERT INTO collections (id, name, is_default) VALUES (1, 'Household', 1), (2, 'Private of Sam', 0)`)
	e.sql(fmt.Sprintf(`INSERT INTO groups (id, name, perms, all_collections) VALUES (1, 'Everyone', %d, 0)`, int64(authz.View|authz.Upload)))
	e.sql(`INSERT INTO group_members (group_id, user_id) VALUES (1, 1)`)
	e.sql(`INSERT INTO group_collections (group_id, collection_id) VALUES (1, 1)`)
	e.put(settings.KeyPublicURL, "https://archive.example.com")
	e.put(settings.KeyMail, settings.Mail{AcceptAddresses: []string{"docs@inbox.example.com"}})
	e.configure(e.config(security))
	if err := sec.Set(ctx, secrets.SMTPPassword, "127.0.0.1", password); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) config(security string) settings.Confirmations {
	return settings.Confirmations{On: true, Host: "127.0.0.1", Port: e.smtp.Port(), Security: security, Username: "archive", From: "archive@example.com"}
}

func (e *env) sql(q string, args ...any) {
	e.t.Helper()
	if _, err := e.d.W.Exec(q, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) put(key string, v any) {
	e.t.Helper()
	if err := e.svc.Settings.Put(context.Background(), key, v); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) configure(cfg settings.Confirmations) { e.put(settings.KeyConfirmations, cfg) }

func (e *env) doc(id int, title, status, reason string, collection, owner int) {
	e.t.Helper()
	e.sql(`INSERT INTO documents (id, collection_id, owner_id, title, doc_date, status, reason, sha256, source, created_at, updated_at)
		VALUES (?, ?, ?, ?, '2026-02-03', ?, ?, ?, 'email', 1, 1)`,
		id, collection, owner, title, status, reason, fmt.Sprintf("%064d", id))
}

func (e *env) row(ref string, files ...letter.File) {
	e.t.Helper()
	b, err := json.Marshal(files)
	if err != nil {
		e.t.Fatal(err)
	}
	e.sql(`INSERT INTO confirmations (ref, user_id, subject, inbox_addr, files, at) VALUES (?, 1, 'Papers', 'docs@inbox.example.com', ?, 1)`, ref, string(b))
}

func (e *env) count() (n int) {
	e.t.Helper()
	if err := e.d.R.QueryRow(`SELECT COUNT(*) FROM confirmations`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) next(ref string) (at int64, tries int) {
	e.t.Helper()
	if err := e.d.R.QueryRow(`SELECT next_at, attempts FROM confirmations WHERE ref = ?`, ref).Scan(&at, &tries); err != nil {
		e.t.Fatal(err)
	}
	return at, tries
}

func (e *env) pass() bool { return e.svc.pass(context.Background()) }

func (e *env) problem() string {
	e.t.Helper()
	m, _, err := e.svc.Problem(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *env) healthy() (known, ok bool) {
	for _, s := range e.svc.Health.Snapshot() {
		if s.Part == health.Confirmations {
			return true, s.OK
		}
	}
	return false, false
}

func (e *env) mode(m fakes.SMTPMode) {
	e.t.Helper()
	if err := e.smtp.SetMode(m); err != nil {
		e.t.Fatal(err)
	}
}

var filed = letter.File{Name: "scan.pdf", Document: 1, Was: letter.Filed}

func TestOneEmailOnceEveryDocumentIsDone(t *testing.T) {
	e := newEnv(t, "tls")
	e.doc(1, "Electricity bill", "ready", "", 1, 1)
	e.doc(2, "", "processing", "", 1, 1)
	e.doc(3, "Water bill", "needs_look", store.ReasonProviderDown, 1, 1)
	e.doc(4, "Binned", "processing", "", 1, 1)
	e.sql(`UPDATE documents SET trashed_at = 1 WHERE id = 4`)
	e.row("m1", filed, letter.File{Name: "locked.pdf", Document: 2, Was: letter.Filed},
		letter.File{Name: "water.pdf", Document: 3, Was: letter.Filed}, letter.File{Name: "old.pdf", Document: 4, Was: letter.Filed})

	e.pass()
	e.sql(`UPDATE documents SET status = 'needs_look', reason = 'Password protected' WHERE id = 2`)
	e.pass()
	if n := len(e.smtp.Sent()); n != 0 {
		t.Fatalf("sent %d while a document waits for the provider", n)
	}
	e.sql(`UPDATE documents SET status = 'ready', reason = '' WHERE id = 3`)
	// The address is read as the email is sent.
	e.sql(`UPDATE users SET email = 'alex@example.net' WHERE id = 1`)
	e.pass()
	e.pass()

	sent := e.smtp.Sent()
	if len(sent) != 1 || e.count() != 0 {
		t.Fatalf("sent %d, rows left %d", len(sent), e.count())
	}
	m := sent[0]
	if len(m.To) != 1 || m.To[0] != "alex@example.net" || m.From != "archive@example.com" {
		t.Fatalf("from %q to %v", m.From, m.To)
	}
	if m.Subject != "Filed 2 of 3: one file waits for its password" {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{"Electricity bill", "Water bill", "locked.pdf", "3 February 2026 · Household",
		"https://archive.example.com/#/doc/1", "https://archive.example.com/#/doc/2", "to docs@inbox.example.com"} {
		if !strings.Contains(m.Text, want) || !strings.Contains(m.HTML, strings.Split(want, " · ")[0]) {
			t.Errorf("%q is not in both formats:\n%s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "Binned") || strings.Contains(m.Text, "old.pdf") {
		t.Errorf("a trashed document is listed:\n%s", m.Text)
	}
	if from, err := mail.ParseAddress(m.Header.Get("From")); err != nil || from.Name != "Archive" || from.Address != "archive@example.com" {
		t.Errorf("From header %q", m.Header.Get("From"))
	}
	if m.Header.Get("Auto-Submitted") != "auto-generated" || !strings.HasSuffix(m.Header.Get("Message-Id"), "@example.com>") {
		t.Errorf("headers %v", m.Header)
	}
}

func TestARepeatedEmailIsTheSameMessage(t *testing.T) {
	e := newEnv(t, "tls")
	e.row("m1")
	e.pass()
	e.now = e.now.Add(time.Hour)
	e.row("m1")
	e.pass()
	sent := e.smtp.Sent()
	if len(sent) != 2 || sent[0].Header.Get("Message-Id") != sent[1].Header.Get("Message-Id") {
		t.Fatalf("sent %d with differing ids", len(sent))
	}
}

func TestWhatTheRecipientMayNotSeeIsNotShown(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(e *env)
	}{
		{"another person's collection", func(e *env) { e.doc(1, "Secret payslip", "ready", "", 2, 2) }},
		{"no permission to view", func(e *env) {
			e.doc(1, "Secret payslip", "ready", "", 1, 1)
			e.sql(`UPDATE groups SET perms = ?`, int64(authz.Upload))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, "tls")
			c.setup(e)
			e.row("m1", letter.File{Name: "scan.pdf", Document: 1, Was: letter.Already})
			e.pass()
			e.sql(`UPDATE documents SET status = 'needs_look', reason = 'Password protected'`)
			e.row("m2", letter.File{Name: "scan.pdf", Document: 1, Was: letter.Filed})
			e.pass()
			sent := e.smtp.Sent()
			if len(sent) != 2 {
				t.Fatalf("sent %d", len(sent))
			}
			all := sent[0].Subject + sent[0].Text + sent[0].HTML + sent[1].Subject + sent[1].Text + sent[1].HTML
			for _, hidden := range []string{"Secret payslip", "Private of Sam", "Household", "February", "#/doc/"} {
				if strings.Contains(all, hidden) {
					t.Errorf("%q is shown:\n%s", hidden, sent[0].Text)
				}
			}
			if !strings.Contains(all, "scan.pdf") {
				t.Errorf("the file sent is not named:\n%s", sent[0].Text)
			}
		})
	}
}

func TestAFileSentAgainSaysWhetherItCouldBeRead(t *testing.T) {
	e := newEnv(t, "tls")
	e.doc(1, "", "needs_look", "Password protected", 1, 1)
	e.doc(2, "Water bill", "ready", "", 1, 1)
	e.row("m1", letter.File{Name: "locked.pdf", Document: 1, Was: letter.Already})
	e.pass()
	e.row("m2", letter.File{Name: "water.pdf", Document: 2, Was: letter.Already})
	e.pass()

	sent := e.smtp.Sent()
	if len(sent) != 2 {
		t.Fatalf("sent %d", len(sent))
	}
	locked, read := sent[0], sent[1]
	if locked.Subject != "Waiting for its password: Papers" || !strings.Contains(locked.Text, "https://archive.example.com/#/doc/1") {
		t.Errorf("locked file: %q\n%s", locked.Subject, locked.Text)
	}
	if read.Subject != "Already in Archive: Water bill" || !strings.Contains(read.Text, "https://archive.example.com/#/doc/2") {
		t.Errorf("readable file: %q\n%s", read.Subject, read.Text)
	}
}

func TestSomeMessagesGetNoEmail(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(e *env)
	}{
		{"user disabled", func(e *env) { e.sql(`UPDATE users SET disabled = 1 WHERE id = 1`) }},
		{"the inbox accepts the address", func(e *env) {
			e.put(settings.KeyMail, settings.Mail{AcceptAddresses: []string{"ALEX@example.org"}})
		}},
		{"switched off", func(e *env) {
			cfg := e.config("tls")
			cfg.On = false
			e.configure(cfg)
		}},
		{"no public address", func(e *env) { e.put(settings.KeyPublicURL, "") }},
		{"only trashed documents", func(e *env) { e.sql(`UPDATE documents SET trashed_at = 1`) }},
		{"only deleted documents", func(e *env) { e.sql(`DELETE FROM documents`) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, "tls")
			e.doc(1, "Bill", "ready", "", 1, 1)
			e.row("m1", filed)
			c.setup(e)
			e.pass()
			if len(e.smtp.Sent()) != 0 || e.count() != 0 {
				t.Fatalf("sent %d, rows left %d", len(e.smtp.Sent()), e.count())
			}
		})
	}
}

func TestAMessageWithNothingToListIsAnswered(t *testing.T) {
	e := newEnv(t, "tls")
	e.row("m1")
	e.pass()
	if sent := e.smtp.Sent(); len(sent) != 1 || !strings.HasPrefix(sent[0].Subject, "Nothing filed") {
		t.Fatalf("sent %v", sent)
	}
}

func TestSevenTriesThenGivenUp(t *testing.T) {
	e := newEnv(t, "tls")
	e.mode(fakes.SMTPBadLogin)
	e.row("m1")
	for try, wait := range []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour} {
		e.pass()
		at, tries := e.next("m1")
		if tries != try+1 || at != e.now.Add(wait).Unix() {
			t.Fatalf("after try %d: %d tries, next in %v", try+1, tries, time.Unix(at, 0).Sub(e.now))
		}
		if shown := e.problem() != ""; shown != (try >= 1) {
			t.Fatalf("after try %d the problem shown is %t", try+1, shown)
		}
		e.now = e.now.Add(wait - time.Second)
		e.pass()
		if _, again := e.next("m1"); again != try+1 {
			t.Fatalf("tried before it was due")
		}
		e.now = e.now.Add(time.Second)
	}
	e.pass()
	if e.count() != 0 {
		t.Fatal("not given up after the seventh try")
	}
	if n := e.smtp.Connections(); n != 7 {
		t.Fatalf("%d tries", n)
	}
}

func TestProblemStaysOverARestartUntilAnEmailGetsThrough(t *testing.T) {
	e := newEnv(t, "tls")
	e.mode(fakes.SMTPBadLogin)
	e.row("m1")
	e.pass()
	e.now = e.now.Add(time.Minute)
	e.pass()

	old := e.svc
	e.svc = &Service{DB: old.DB, Settings: old.Settings, Secrets: old.Secrets, Auth: old.Auth, Health: health.New(), Now: old.Now, dialer: old.dialer}
	e.pass()
	if known, ok := e.healthy(); !known || ok || e.problem() != sayLogin {
		t.Fatalf("after a restart: problem %q, health known %t ok %t", e.problem(), known, ok)
	}

	e.mode(fakes.SMTPOK)
	e.now = e.now.Add(5 * time.Minute)
	e.pass()
	if known, ok := e.healthy(); !known || !ok || e.problem() != "" {
		t.Fatalf("after a send: problem %q, health known %t ok %t", e.problem(), known, ok)
	}
}

func TestTheHealthReportSaysWhenSendingFailed(t *testing.T) {
	e := newEnv(t, "tls")
	e.mode(fakes.SMTPBadLogin)
	e.row("m1")
	e.sql(`UPDATE confirmations SET attempts = ?`, len(delays))
	e.pass()
	e.now = e.now.AddDate(0, 0, 3)
	e.pass()
	for _, s := range e.svc.Health.Snapshot() {
		if s.Part == health.Confirmations && strings.Contains(s.Detail, sayLogin) && strings.Contains(s.Detail, "1 March 2026") {
			return
		}
	}
	t.Fatalf("health %+v", e.svc.Health.Snapshot())
}

func TestHealthWithoutAPublicAddressAndWhileOff(t *testing.T) {
	e := newEnv(t, "tls")
	e.put(settings.KeyPublicURL, "")
	e.pass()
	if known, ok := e.healthy(); !known || ok {
		t.Fatalf("on without a public address: known %t ok %t", known, ok)
	}
	e.configure(settings.Confirmations{})
	e.pass()
	if known, _ := e.healthy(); known {
		t.Fatal("off is not unknown")
	}
}

func TestARefusedLoginIsTriedOnceAPass(t *testing.T) {
	e := newEnv(t, "tls")
	e.mode(fakes.SMTPBadLogin)
	e.row("m1")
	e.row("m2")
	e.row("m3")
	if !e.pass() {
		t.Error("the pass was not stopped, so the next would follow in seconds")
	}
	if n := e.smtp.Connections(); n != 1 {
		t.Fatalf("%d tries in one pass", n)
	}
	for _, ref := range []string{"m2", "m3"} {
		if at, tries := e.next(ref); at != 0 || tries != 0 {
			t.Errorf("%s: next %d after %d tries", ref, at, tries)
		}
	}
}

func TestARefusedRecipientDoesNotHoldTheOthers(t *testing.T) {
	e := newEnv(t, "tls")
	e.mode(fakes.SMTPBadRecipient)
	e.row("m1")
	e.row("m2")
	if e.pass() || e.smtp.Connections() != 2 {
		t.Fatalf("%d tries", e.smtp.Connections())
	}
}

func TestTheLogDoesNotNameARefusedRecipient(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	e := newEnv(t, "tls")
	e.mode(fakes.SMTPBadRecipient)
	e.row("m1")
	e.pass()
	if got := log.String(); !strings.Contains(got, "step=rcpt") || !strings.Contains(got, "code=550") || strings.Contains(got, "alex@example.org") {
		t.Fatalf("log: %s", got)
	}
}

func TestRetryMakesWaitingRowsDue(t *testing.T) {
	e := newEnv(t, "tls")
	e.row("m1")
	e.sql(`UPDATE confirmations SET next_at = ?`, e.now.Add(time.Hour).Unix())
	if err := e.svc.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.pass()
	if len(e.smtp.Sent()) != 1 {
		t.Fatal("not sent")
	}
}

func say(t *testing.T, err error) string {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) {
		t.Fatalf("got %v, want a sentence for the person", err)
	}
	if strings.Contains(f.Error(), password) {
		t.Fatalf("the password is in %q", f.Error())
	}
	return f.Error()
}

func TestEachFailureSaysWhatToDo(t *testing.T) {
	for _, c := range []struct {
		name   string
		server string
		mode   fakes.SMTPMode
		cfg    func(c *settings.Confirmations)
		want   string
	}{
		{"nothing filled in", "tls", fakes.SMTPOK, func(c *settings.Confirmations) { c.Host = "" }, "Fill in the server and the address first."},
		{"login", "tls", fakes.SMTPBadLogin, nil, sayLogin},
		{"sender", "tls", fakes.SMTPBadSender, nil, sayFrom("archive@example.com")},
		{"not verified", "tls", fakes.SMTPNotVerified, nil, sayVerify},
		{"recipient", "tls", fakes.SMTPBadRecipient, nil, "The server refused to send to alex@example.org."},
		{"down", "tls", fakes.SMTPDown, nil, sayNoAnswer},
		{"TLS to a plain server", "none", fakes.SMTPOK, func(c *settings.Confirmations) { c.Security = "tls" }, sayUnsafe},
		{"STARTTLS not offered", "none", fakes.SMTPOK, func(c *settings.Confirmations) { c.Security = "starttls" }, sayUnsafe},
		{"none where STARTTLS is demanded", "starttls", fakes.SMTPOK, func(c *settings.Confirmations) { c.Security = "none" }, sayUnsafe},
		{"nobody listening", "tls", fakes.SMTPOK, func(c *settings.Confirmations) { c.Port = 1 }, sayNoAnswer},
		{"line break", "tls", fakes.SMTPOK, func(c *settings.Confirmations) { c.From = "a@example.com\r\nBcc: b@example.com" }, sayOther},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.server)
			e.mode(c.mode)
			cfg := e.config(c.server)
			if c.cfg != nil {
				c.cfg(&cfg)
			}
			if got := say(t, e.svc.Test(context.Background(), cfg, nil, "alex@example.org")); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
			if len(e.smtp.Sent()) != 0 {
				t.Error("something was sent")
			}
		})
	}
}

func TestASenderRefusedAtTheRecipientIsTheSender(t *testing.T) {
	cfg := settings.Confirmations{From: "archive@example.com"}
	f := classify("rcpt", &textproto.Error{Code: 553, Msg: "5.7.1 <archive@example.com>: Sender address rejected: not owned by user"}, cfg, "alex@example.org")
	if f.Message != sayFrom(cfg.From) || f.oneRecipient {
		t.Fatalf("got %q, one recipient %t", f.Message, f.oneRecipient)
	}
}

func TestSendsAsChosen(t *testing.T) {
	for _, c := range []struct {
		security, mechanism, login string
	}{
		{"tls", "PLAIN", "archive"},
		{"starttls", "PLAIN", "archive"},
		{"none", "PLAIN", "archive"},
		{"tls", "LOGIN", "archive"},
		{"none", "PLAIN", ""},
	} {
		t.Run(c.security+" "+c.mechanism+" "+c.login, func(t *testing.T) {
			e := newEnv(t, c.security)
			e.smtp.SetMechanisms(c.mechanism)
			cfg := e.config(c.security)
			cfg.Username = c.login
			e.configure(cfg)
			if err := e.svc.Test(context.Background(), cfg, nil, "alex@example.org"); err != nil {
				t.Fatal(err)
			}
			m := e.smtp.Sent()[0]
			want := ""
			if c.login != "" {
				want = password
			}
			if m.TLS != (c.security != "none") || m.Login != c.login || m.Password != want {
				t.Errorf("TLS %t, login %q", m.TLS, m.Login)
			}
			if m.Subject != "Test from Archive" || !strings.Contains(m.Text, "Confirmation emails will come from this address.") {
				t.Errorf("subject %q, text %q", m.Subject, m.Text)
			}
		})
	}
}

func TestTheSavedPasswordGoesOnlyToItsServer(t *testing.T) {
	e := newEnv(t, "tls")
	cfg := e.config("tls")
	cfg.Host = "localhost"
	if got := say(t, e.svc.Test(context.Background(), cfg, nil, "alex@example.org")); got != "Enter the password again." {
		t.Errorf("got %q", got)
	}
	e.configure(cfg)
	e.row("m1")
	e.pass()
	if n := e.smtp.Connections(); n != 0 {
		t.Fatalf("%d connections to a server the password was not saved for", n)
	}
}

func TestOnlyATestOfTheSavedSettingsClearsTheProblem(t *testing.T) {
	e := newEnv(t, "tls")
	e.sql(`INSERT INTO confirmation_problem (id, at, message) VALUES (1, 1, 'old')`)
	e.row("m1")
	e.sql(`UPDATE confirmations SET next_at = ?`, e.now.Add(time.Hour).Unix())
	ctx, typed := context.Background(), password
	if err := e.svc.Test(ctx, e.config("tls"), &typed, "alex@example.org"); err != nil {
		t.Fatal(err)
	}
	other := e.config("tls")
	other.From = "other@example.com"
	if err := e.svc.Test(ctx, other, nil, "alex@example.org"); err != nil {
		t.Fatal(err)
	}
	if e.problem() == "" {
		t.Fatal("cleared by a test of other settings")
	}
	if err := e.svc.Test(ctx, e.config("tls"), nil, "alex@example.org"); err != nil {
		t.Fatal(err)
	}
	if at, _ := e.next("m1"); e.problem() != "" || at != 0 {
		t.Fatalf("problem %q, next %d", e.problem(), at)
	}
}

// proxy is an HTTP proxy that joins every CONNECT to target, or refuses it.
func proxy(t *testing.T, target string, refuse bool) (*url.URL, *atomic.Value) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var asked atomic.Value
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				asked.Store(req.Host)
				if refuse {
					_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\n\r\n")
					return
				}
				up, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer func() { _ = up.Close() }()
				_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
				go func() { _, _ = io.Copy(up, conn) }()
				_, _ = io.Copy(conn, up)
			}()
		}
	}()
	return &url.URL{Scheme: "http", Host: ln.Addr().String(), User: url.UserPassword("proxy", "proxy-word")}, &asked
}

func TestSendingGoesThroughTheProxy(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		for _, security := range []string{"tls", "starttls"} {
			t.Run(security+" refused "+strconv.FormatBool(refuse), func(t *testing.T) {
				e := newEnv(t, security)
				u, asked := proxy(t, e.smtp.Addr(), refuse)
				e.svc.dialer.Proxy = func(*http.Request) (*url.URL, error) { return u, nil }
				cfg := e.config(security)
				cfg.Host, cfg.Username = "smtp.example.com", ""
				err := e.svc.Test(context.Background(), cfg, nil, "alex@example.org")
				if refuse {
					if got := say(t, err); !strings.Contains(got, "HTTPS_PROXY refused") || strings.Contains(got, "proxy-word") {
						t.Errorf("got %q", got)
					}
				} else if err != nil || len(e.smtp.Sent()) != 1 {
					t.Fatalf("not sent: %v", err)
				}
				if want := net.JoinHostPort("smtp.example.com", strconv.Itoa(cfg.Port)); asked.Load() != want {
					t.Errorf("the proxy was asked for %v", asked.Load())
				}
			})
		}
	}
}

// refuse makes the database turn down one kind of change to the waiting rows, as a full disk would.
func (e *env) refuse(change string) {
	e.sql(`CREATE TRIGGER full_disk BEFORE ` + change + ` ON confirmations BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
}

func TestAnEmailIsNotRepeatedWhileItsRowCannotBeRemoved(t *testing.T) {
	e := newEnv(t, "tls")
	e.refuse("DELETE")
	e.row("m1")
	for range 5 {
		e.pass()
		e.now = e.now.Add(24 * time.Hour)
	}
	e.sql(`DROP TRIGGER full_disk`)
	e.pass()
	if n := len(e.smtp.Sent()); n != 1 || e.count() != 0 {
		t.Fatalf("sent %d, rows left %d", n, e.count())
	}
}

func TestNothingIsSentWhereTheTryCannotBeWrittenDown(t *testing.T) {
	e := newEnv(t, "tls")
	e.refuse("UPDATE")
	e.row("m1")
	e.pass()
	if n := e.smtp.Connections(); n != 0 {
		t.Fatalf("%d tries", n)
	}
}

func TestTheLastTryIsNotRepeatedAfterARestart(t *testing.T) {
	e := newEnv(t, "tls")
	e.refuse("DELETE")
	e.row("m1")
	e.sql(`UPDATE confirmations SET attempts = ?`, len(delays))
	e.pass()
	old := e.svc
	e.svc = &Service{DB: old.DB, Settings: old.Settings, Secrets: old.Secrets, Auth: old.Auth, Health: old.Health, Now: old.Now, dialer: old.dialer}
	e.now = e.now.Add(24 * time.Hour)
	e.pass()
	if n := len(e.smtp.Sent()); n != 1 {
		t.Fatalf("sent %d", n)
	}
}

// mute is a plain sending server that runs then on reading the command at, and
// says nothing more: it hangs up once then returns. "." stands for the end of
// the message's text.
func (e *env) mute(at string, then func()) settings.Confirmations {
	e.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				tp := textproto.NewConn(conn)
				_ = tp.PrintfLine("220 smtp.example.com ESMTP")
				for {
					line, err := tp.ReadLine()
					if err != nil {
						break
					}
					verb, _, _ := strings.Cut(line, " ")
					if verb == "DATA" {
						_ = tp.PrintfLine("354 Go on")
						if _, err := tp.ReadDotBytes(); err != nil {
							break
						}
						verb = "."
					}
					if verb == at {
						then()
						break
					}
					_ = tp.PrintfLine("250 Ok")
				}
				_ = conn.Close()
			}()
		}
	}()
	cfg := e.config("none")
	cfg.Port, cfg.Username = ln.Addr().(*net.TCPAddr).Port, ""
	e.configure(cfg)
	return cfg
}

func TestAnEmailTheServerMayHaveTakenIsNotRepeated(t *testing.T) {
	for _, stopping := range []bool{false, true} {
		t.Run("stopping "+strconv.FormatBool(stopping), func(t *testing.T) {
			e := newEnv(t, "none")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var taken atomic.Int32
			e.mute(".", func() {
				taken.Add(1)
				if stopping {
					cancel()
					<-t.Context().Done() // no answer: the app gives up first
				}
			})
			e.row("m1")
			e.svc.pass(ctx)
			e.now = e.now.Add(24 * time.Hour)
			e.pass()
			if n := taken.Load(); n != 1 || e.count() != 0 {
				t.Fatalf("taken %d times, rows left %d", n, e.count())
			}
		})
	}
}

func TestAnUnansweredEmailLeavesTheProblem(t *testing.T) {
	for _, stuck := range []bool{false, true} {
		t.Run("row stuck "+strconv.FormatBool(stuck), func(t *testing.T) {
			e := newEnv(t, "none")
			e.mute(".", func() {})
			e.sql(`INSERT INTO confirmation_problem (id, at, message) VALUES (1, 1, 'old')`)
			e.row("m1")
			if stuck {
				e.refuse("DELETE")
				e.pass()
				e.sql(`DROP TRIGGER full_disk`)
				e.now = e.now.Add(24 * time.Hour)
			}
			e.pass()
			if e.count() != 0 || e.problem() != "old" {
				t.Fatalf("rows left %d, problem %q", e.count(), e.problem())
			}
		})
	}
}

func TestATestEmailWithoutAnAnswerIsReported(t *testing.T) {
	e := newEnv(t, "none")
	cfg := e.mute(".", func() {})
	if got := say(t, e.svc.Test(context.Background(), cfg, nil, "alex@example.org")); got != sayNoAnswer {
		t.Errorf("got %q", got)
	}
}

func TestAMessageTheServerRefusesWaitsForAnotherTry(t *testing.T) {
	e := newEnv(t, "tls")
	e.mode(fakes.SMTPNotVerified)
	e.row("m1")
	e.pass()
	if at, tries := e.next("m1"); tries != 1 || at != e.now.Add(time.Minute).Unix() {
		t.Fatalf("%d tries, next in %v", tries, time.Unix(at, 0).Sub(e.now))
	}
}

func TestStoppingBeforeTheMessageIsGivenIsNoTry(t *testing.T) {
	e := newEnv(t, "none")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.mute("MAIL", func() {
		cancel()
		<-t.Context().Done()
	})
	e.row("m1")
	e.svc.pass(ctx)
	if at, tries := e.next("m1"); tries != 0 || at != 0 {
		t.Fatalf("%d tries, next %d", tries, at)
	}
}

func TestAPaperThatWaitsForAnAnswerIsToldAsFiled(t *testing.T) {
	e := newEnv(t, "tls")
	e.doc(1, "Electricity bill", "processing", "", 1, 1)
	e.sql(`UPDATE documents SET held = 1`)
	e.row("m1", letter.File{Name: "scan.pdf", Document: 1, Was: letter.Filed})
	e.pass()
	if n := len(e.smtp.Sent()); n != 0 {
		t.Fatalf("sent %d while it is still being read", n)
	}
	e.sql(`UPDATE documents SET status = 'needs_look', step = 'copy'`)
	e.pass()
	sent := e.smtp.Sent()
	if len(sent) != 1 {
		t.Fatalf("sent %d", len(sent))
	}
	all := sent[0].Subject + sent[0].Text + sent[0].HTML
	for _, hidden := range []string{"Electricity bill", "Household", "February", "#/doc/", "look"} {
		if strings.Contains(all, hidden) {
			t.Errorf("%q is shown:\n%s", hidden, sent[0].Text)
		}
	}
	if !strings.Contains(all, "scan.pdf") {
		t.Errorf("the file sent is not named:\n%s", sent[0].Text)
	}
}

// download is a one-page PDF as a website would serve it: n is in its date and
// ID alone.
func download(n int) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	const content = "BT (Due 1 March) Tj ET"
	var offs []int
	for i, o := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		fmt.Sprintf("<< /CreationDate (D:202401020304%02d) >>", n),
	} {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	at := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R /ID [<%032d> <%032d>] >>\nstartxref\n%d\n%%%%EOF\n",
		len(offs)+1, n, n, at)
	return b.Bytes()
}

func TestASecondDownloadIsToldAsAlreadyThere(t *testing.T) {
	e := newEnv(t, "tls")
	in := &ingest.Service{DB: e.d, Files: files.New(t.TempDir()), Queue: jobs.NewQueue(e.d), Now: e.svc.Now}
	p := authz.Principal{UserID: 1, Perms: authz.View | authz.Upload, Collections: []int64{1}}
	var res ingest.Result
	for n := 1; n <= 2; n++ {
		var err error
		res, err = in.Ingest(context.Background(), p, ingest.Input{Filename: "statement.pdf", Source: "email", Reader: bytes.NewReader(download(n))})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !res.Duplicate {
		t.Fatalf("the second download was added: %+v", res)
	}
	e.sql(`UPDATE documents SET status = 'ready'`)
	e.row("m1", letter.File{Name: "statement.pdf", Document: res.DocumentID, Was: letter.Already})
	e.pass()
	sent := e.smtp.Sent()
	if len(sent) != 1 || !strings.Contains(sent[0].Text, "Already in Archive, so not filed again.") {
		t.Fatalf("sent %v", sent)
	}
}

// drop leaves paper 1 in the Trash as Archive does when it keeps scan 2 of the
// same paper.
func (e *env) drop() {
	e.sql(`UPDATE documents SET trashed_at = 5 WHERE id = 1`)
	e.sql(`INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, answer, created_at) VALUES (1, 1, 2, 2, 'answered', 'new', 1)`)
	e.sql(`INSERT INTO history (document_id, at, field, new) VALUES (1, 5, 'copy', '{"pair":1,"answer":"new","this":"old"}')`)
}

func TestAScanThatWasNotKeptIsStillAnswered(t *testing.T) {
	const (
		asKept  = "the kept scan"
		asSent  = "the file as filed"
		asLive  = "the paper itself"
		leftOut = "nothing"
	)
	for _, c := range []struct {
		name  string
		setup func(e *env)
		want  string
	}{
		{"kept scan the person may see", func(*env) {}, asKept},
		{"kept scan in another person's collection", func(e *env) { e.sql(`UPDATE documents SET collection_id = 2, owner_id = 2 WHERE id = 2`) }, asSent},
		{"no permission to view", func(e *env) { e.sql(`UPDATE groups SET perms = ?`, int64(authz.Upload)) }, asSent},
		{"kept scan gone", func(e *env) { e.sql(`UPDATE documents SET trashed_at = 6 WHERE id = 2`) }, asSent},
		{"kept scan waits for an answer", func(e *env) { e.sql(`UPDATE documents SET held = 1 WHERE id = 2`) }, asSent},
		{"a person put it in the Trash", func(e *env) { e.sql(`UPDATE history SET user_id = 1`) }, leftOut},
		{"the choice was undone", func(e *env) {
			e.sql(`UPDATE documents SET trashed_at = NULL WHERE id = 1`)
			e.sql(`UPDATE history SET undone_at = 7`)
		}, asLive},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, "tls")
			e.doc(1, "Acme Energy photo", "ready", "", 1, 1)
			e.doc(2, "Borealis Grid bill", "ready", "", 1, 1)
			e.drop()
			c.setup(e)
			e.row("m1", letter.File{Name: "photo.jpg", Document: 1, Was: letter.Filed})
			e.pass()
			sent := e.smtp.Sent()
			if c.want == leftOut {
				if len(sent) != 0 || e.count() != 0 {
					t.Fatalf("sent %d, rows left %d", len(sent), e.count())
				}
				return
			}
			if len(sent) != 1 {
				t.Fatalf("sent %d", len(sent))
			}
			all := sent[0].Subject + sent[0].Text
			for s, want := range map[string]bool{
				"Already in Archive": c.want == asKept,
				"Borealis Grid bill": c.want == asKept,
				"/#/doc/2":           c.want == asKept,
				"photo.jpg":          c.want == asSent,
				"Acme Energy photo":  c.want == asLive,
				"/#/doc/1":           c.want == asLive,
			} {
				if strings.Contains(all, s) != want {
					t.Errorf("%q shown: %v, want %v:\n%s", s, !want, want, sent[0].Text)
				}
			}
		})
	}
}
