package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

const (
	acceptAddr = "inbox@example.com"
	goodAuth   = "mx.example.com; dmarc=pass header.from=example.org"
)

type env struct {
	t    *testing.T
	svc  *Service
	d    *db.DB
	addr string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}})
}

func newEnvCaps(t *testing.T, caps imap.CapSet) *env {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.org', 1), (2, 'sam@example.org', 1)`,
		`INSERT INTO collections (id, name, is_default) VALUES (1, 'Household', 1)`,
		`INSERT INTO groups (id, name, perms, all_collections) VALUES (1, 'Everyone', ` + fmt.Sprint(int64(authz.View|authz.Upload)) + `, 1)`,
		`INSERT INTO group_members (group_id, user_id) VALUES (1, 1), (1, 2)`,
		`INSERT INTO mail_senders (address, user_id) VALUES ('alex@example.org', 1)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	srv := imapmemserver.New()
	u := imapmemserver.NewUser("bot", "hunter2")
	_ = u.Create("INBOX", nil)
	srv.AddUser(u)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	is := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return srv.NewSession(), nil, nil
		},
		Caps:         caps,
		InsecureAuth: true,
	})
	go func() { _ = is.Serve(ln) }()
	t.Cleanup(func() { _ = is.Close() })

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	_, _ = fmt.Sscan(portStr, &port)
	sec, err := secrets.New(ctx, d, secrets.Key{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sec.Set(ctx, secrets.MailPassword, host, "hunter2"); err != nil {
		t.Fatal(err)
	}
	st := settings.New(d)
	if err := st.Put(ctx, settings.KeyMail, settings.Mail{
		Host: host, Port: port, Security: "none", Username: "bot",
		AcceptAddresses: []string{acceptAddr}, ReadFolder: "INBOX", ProcessedFolder: "Processed",
		RequireAuthenticated: true, TrustedAuthservID: "mx.example.com", IntervalMinutes: 10,
	}); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC) }
	fs := files.New(t.TempDir())
	return &env{t: t, d: d, addr: ln.Addr().String(), svc: &Service{
		DB: d, Files: fs, Secrets: sec, Settings: st, Now: now, Auth: &auth.Service{DB: d, Now: now}, SecLog: seclog.New(d),
		Ingest: &ingest.Service{DB: d, Files: fs, Queue: jobs.NewQueue(d), Now: now, IndexMeta: search.IndexMeta},
	}}
}

func (e *env) client() *imapclient.Client {
	e.t.Helper()
	c, err := imapclient.DialInsecure(e.addr, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = c.Close() })
	if err := c.Login("bot", "hunter2").Wait(); err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *env) deliver(raw []byte) {
	e.t.Helper()
	c := e.client()
	cmd := c.Append("INBOX", int64(len(raw)), nil)
	if _, err := cmd.Write(raw); err != nil {
		e.t.Fatal(err)
	}
	if err := cmd.Close(); err != nil {
		e.t.Fatal(err)
	}
	if _, err := cmd.Wait(); err != nil {
		e.t.Fatal(err)
	}
}

// count returns how many messages a folder holds.
func (e *env) count(folder string) int {
	e.t.Helper()
	c := e.client()
	sel, err := c.Select(folder, nil).Wait()
	if err != nil {
		return 0
	}
	return int(sel.NumMessages)
}

// claim does what starting up does with records kept without a mailbox.
func (e *env) claim() {
	e.t.Helper()
	if err := e.svc.Claim(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) poll() {
	e.t.Helper()
	if err := e.svc.Poll(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) n(q string, args ...any) (n int) {
	e.t.Helper()
	if err := e.d.R.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

type att struct {
	name, mime string
	body       []byte
	inline     bool
}

func pdf(tag string) []byte { return []byte("%PDF-1.4\n" + tag + "\n%%EOF") }

func big(tag string) []byte {
	return append(append([]byte("\x89PNG\r\n\x1a\n"), tag...), make([]byte, 30<<10)...)
}

func msg(from, to, id, auth string, atts ...att) []byte {
	var b bytes.Buffer
	if auth != "" {
		fmt.Fprintf(&b, "Authentication-Results: %s\r\n", auth)
	}
	fmt.Fprintf(&b, "From: Alex <%s>\r\nTo: %s\r\nSubject: Water bill\r\nMessage-ID: <%s>\r\n", from, to, id)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=XX\r\n\r\n")
	b.WriteString("--XX\r\nContent-Type: text/plain\r\n\r\nhello\r\n")
	for i, a := range atts {
		disp := "attachment"
		extra := ""
		if a.inline {
			disp = "inline"
			extra = fmt.Sprintf("Content-ID: <cid%d>\r\n", i)
		}
		fmt.Fprintf(&b, "--XX\r\nContent-Type: %s; name=%q\r\nContent-Disposition: %s; filename=%q\r\n%sContent-Transfer-Encoding: base64\r\n\r\n%s\r\n",
			a.mime, a.name, disp, a.name, extra, base64.StdEncoding.EncodeToString(a.body))
	}
	b.WriteString("--XX--\r\n")
	return b.Bytes()
}

func TestGoodMessageBecomesDocumentAndMoves(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("alex@example.org", acceptAddr, "m1@example.org", goodAuth, att{name: "bill.pdf", mime: "application/pdf", body: pdf("a")}))
	e.poll()

	var owner int64
	var source, detail, to, key string
	if err := e.d.R.QueryRow(`SELECT owner_id, source, source_detail, received_at_address, ingest_key FROM documents`).Scan(&owner, &source, &detail, &to, &key); err != nil {
		t.Fatal(err)
	}
	if owner != 1 || source != "email" || detail != "alex@example.org\nWater bill" || to != acceptAddr || key != "mail:m1@example.org:1" {
		t.Fatalf("document = %d %q %q %q %q", owner, source, detail, to, key)
	}
	if e.count("INBOX") != 0 || e.count("Processed") != 1 {
		t.Fatal("message was not moved to the processed folder")
	}
	if e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done'`) != 1 {
		t.Fatal("message not marked done")
	}
	st, err := e.svc.Status(context.Background())
	if err != nil || st.State != "ok" || st.MessagesToday != 1 {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestUnknownSenderIsHeldAndNoDocumentMade(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("stranger@example.net", acceptAddr, "m2@example.net", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x")}))
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 0 || e.n(`SELECT count(*) FROM held_mail WHERE from_addr = 'stranger@example.net'`) != 1 {
		t.Fatal("unknown sender not held")
	}
	if e.count("INBOX") != 0 || e.count("Processed") != 1 {
		t.Fatal("held message not moved")
	}
}

func TestFailedAuthenticationResultsAreHeld(t *testing.T) {
	for name, auth := range map[string]string{
		"missing":       "",
		"other server":  "evil.example.net; dmarc=pass header.from=example.org",
		"dmarc failing": "mx.example.com; dmarc=fail header.from=example.org",
		"forged below":  "mx.example.com; dmarc=fail\r\nAuthentication-Results: mx.example.com; dmarc=pass",
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.deliver(msg("alex@example.org", acceptAddr, "m3@example.org", auth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x")}))
			e.poll()
			if e.n(`SELECT count(*) FROM documents`) != 0 || e.n(`SELECT count(*) FROM held_mail`) != 1 {
				t.Fatal("message with failed authentication was not held")
			}
		})
	}
}

func TestAuthenticatedRules(t *testing.T) {
	cases := []struct {
		auth string
		want bool
	}{
		{"mx.example.com; dmarc=pass", true},
		{"MX.example.com/1; spf=pass; dkim=pass header.d=example.org; dmarc=fail", true},
		{"mx.example.com; dkim=pass (good) header.d=mail.example.org", true},
		{"mx.example.com; dkim=pass header.d=example.net", false},
		{"mx.example.com; spf=pass", false},
		{"mx.example.com; dmarc=fail (dmarc=pass)", false},
		{"", false},
	}
	for _, c := range cases {
		e, err := readEntity([]byte("Authentication-Results: " + c.auth + "\r\nFrom: a@example.org\r\n\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		if got := authenticated(e.Header, "mx.example.com", "a@example.org"); got != c.want {
			t.Errorf("%q = %v, want %v", c.auth, got, c.want)
		}
	}
}

const icloud = "Authentication-Results: bimi.icloud.com; bimi=pass header.d=example.org\r\nBIMI-Location: v=BIMI1\r\nAuthentication-Results: arc.icloud.com; arc=none\r\n"

func TestTheTopmostSenderCheckDecides(t *testing.T) {
	for name, tc := range map[string]struct {
		headers string
		cfg     settings.Mail
		want    bool
	}{
		"icloud, nothing set":            {icloud + "Authentication-Results: dmarc.icloud.com; dmarc=pass header.from=example.org\r\n", settings.Mail{Host: "imap.mail.me.com"}, true},
		"icloud, a parent domain set":    {icloud + "Authentication-Results: dmarc.icloud.com; dmarc=pass header.from=example.org\r\n", settings.Mail{TrustedAuthservID: " iCloud.com "}, true},
		"icloud, forged pass below fail": {icloud + "Authentication-Results: dmarc.icloud.com; dmarc=fail\r\nAuthentication-Results: dmarc.icloud.com; dmarc=pass\r\n", settings.Mail{Host: "imap.mail.me.com"}, false},
		"icloud, only the sender's own":  {icloud + "Authentication-Results: mx.example.net; dmarc=pass\r\n", settings.Mail{Host: "imap.mail.me.com"}, false},
		"icloud, a lookalike id":         {"Authentication-Results: noticloud.com; dmarc=pass\r\n", settings.Mail{Host: "imap.mail.me.com"}, false},
		"icloud, no sender check at all": {icloud, settings.Mail{Host: "imap.mail.me.com"}, false},
		"elsewhere, nothing set":         {"Authentication-Results: mx.example.com; dmarc=pass\r\n", settings.Mail{Host: "imap.example.com"}, true},
		"elsewhere, spf on top decides":  {"Authentication-Results: mx.example.com; spf=pass\r\nAuthentication-Results: mx.example.com; dmarc=pass\r\n", settings.Mail{Host: "imap.example.com"}, false},
		"elsewhere, no header":           {"", settings.Mail{Host: "imap.example.com"}, false},
		"another server set":             {"Authentication-Results: mx.example.net; dmarc=pass\r\nAuthentication-Results: mx.example.com; dmarc=pass\r\n", settings.Mail{TrustedAuthservID: "mx.example.com"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			e, err := readEntity([]byte(tc.headers + "From: a@example.org\r\n\r\n"))
			if err != nil {
				t.Fatal(err)
			}
			if got := authenticated(e.Header, trustedAuthserv(tc.cfg), "a@example.org"); got != tc.want {
				t.Errorf("authenticated = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMailIsFiledWithoutATrustedAuthservID(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg, err := e.svc.Settings.Mail(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.TrustedAuthservID = ""
	if err := e.svc.Settings.Put(ctx, settings.KeyMail, cfg); err != nil {
		t.Fatal(err)
	}
	e.deliver(msg("alex@example.org", acceptAddr, "o1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 1 || e.n(`SELECT count(*) FROM held_mail`) != 0 {
		t.Fatal("mail was held because no authserv-id is set")
	}
}

func TestMessageNotForAcceptedAddressIsLeftAlone(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("alex@example.org", "someone@example.com", "m4@example.org", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x")}))
	e.poll()
	if e.count("INBOX") != 1 || e.n(`SELECT count(*) FROM mail_seen`) != 0 || e.n(`SELECT count(*) FROM documents`) != 0 {
		t.Fatal("a message for another address was touched")
	}
}

func TestResumeAfterCrashMakesNoDuplicates(t *testing.T) {
	e := newEnv(t)
	raw := msg("alex@example.org", acceptAddr, "m5@example.org", goodAuth, att{name: "bill.pdf", mime: "application/pdf", body: pdf("a")})
	e.deliver(raw)
	// The crash: the document exists and the row is pending, but nothing was moved.
	p, err := e.svc.principal(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	entity, err := readEntity(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.file(context.Background(), p, entity, settings.Mail{AcceptAddresses: []string{acceptAddr}}, proof{}, "x", nil); err != nil {
		t.Fatal(err)
	}
	c := e.client()
	sel, err := c.Select("INBOX", nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.W.Exec(`INSERT INTO mail_seen (uidvalidity, uid, message_id, state, at) VALUES (?, 1, 'm5@example.org', 'pending', ?)`, sel.UIDValidity, e.svc.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	e.confirmations()
	e.claim()
	e.poll()
	e.poll()
	// The earlier try's own document is filed by this message, not already there.
	if was := e.text(`SELECT files ->> '$[0].was' FROM confirmations`); was != string(letter.Filed) {
		t.Errorf("the confirmation says %q", was)
	}
	if e.n(`SELECT count(*) FROM documents`) != 1 {
		t.Fatalf("documents = %d, want 1", e.n(`SELECT count(*) FROM documents`))
	}
	if e.count("INBOX") != 0 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done'`) != 1 {
		t.Fatal("resumed message not finished")
	}
}

func TestResumeAfterHoldDoesNotHoldTwice(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("stranger@example.net", acceptAddr, "m6@example.net", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x")}))
	c := e.client()
	sel, err := c.Select("INBOX", nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	// The crash came after the hold was recorded.
	if _, err := e.d.W.Exec(`INSERT INTO mail_seen (uidvalidity, uid, message_id, state, outcome, at) VALUES (?, 1, 'm6@example.net', 'pending', 'held', 1)`, sel.UIDValidity); err != nil {
		t.Fatal(err)
	}
	e.claim()
	e.poll()
	if e.n(`SELECT count(*) FROM held_mail`) != 0 || e.count("Processed") != 1 {
		t.Fatal("a recorded hold was redone")
	}
}

func TestDuplicateAndNonDocumentAttachments(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("alex@example.org", acceptAddr, "m7@example.org", goodAuth,
		att{name: "a.pdf", mime: "application/pdf", body: pdf("same")},
		att{name: "copy.pdf", mime: "application/pdf", body: pdf("same")},
		att{name: "notes.zip", mime: "application/zip", body: []byte("PK\x03\x04 nothing")},
		att{name: "logo2.png", mime: "image/png", body: []byte("\x89PNG\r\n\x1a\n tiny"), inline: true},
		att{name: "sig.png", mime: "image/png", body: big("sig"), inline: true},
		att{name: "photo.png", mime: "image/png", body: big("photo")},
	))
	e.poll()
	var names []string
	rows, err := e.d.R.Query(`SELECT filename FROM documents ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		names = append(names, n)
	}
	_ = rows.Close()
	if strings.Join(names, ",") != "a.pdf,sig.png,photo.png" {
		t.Fatalf("documents = %v, want the pdf once and both photos, not the logos", names)
	}
}

func TestAcceptAndDropHeld(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("stranger@example.net", acceptAddr, "m8@example.net", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x")}))
	e.deliver(msg("other@example.net", acceptAddr, "m9@example.net", goodAuth, att{name: "y.pdf", mime: "application/pdf", body: pdf("y")}))
	e.poll()
	ctx := context.Background()
	held, err := e.svc.ListHeld(ctx)
	if err != nil || len(held) != 2 || held[0].Files != 1 {
		t.Fatalf("held = %+v, %v", held, err)
	}
	n, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 2)
	if err != nil || n != 1 {
		t.Fatalf("accept = %d, %v", n, err)
	}
	if e.n(`SELECT count(*) FROM documents WHERE owner_id = 2 AND source = 'email'`) != 1 {
		t.Fatal("accepted message not filed for the chosen user")
	}
	if err := e.svc.DropHeld(ctx, held[1].ID, 1); err != nil {
		t.Fatal(err)
	}
	if left, err := e.svc.ListHeld(ctx); err != nil || len(left) != 0 {
		t.Fatalf("held list not empty: %+v, %v", left, err)
	}
	if err := e.svc.DropHeld(ctx, held[1].ID, 1); err != ErrNotFound {
		t.Fatalf("second drop = %v, want ErrNotFound", err)
	}
}

// brokenMsg is a message whose attachment has base64 that cannot be decoded.
func brokenMsg(from, id string) []byte {
	raw := msg(from, acceptAddr, id, goodAuth, att{name: "bad.pdf", mime: "application/pdf", body: pdf("bad")})
	return bytes.Replace(raw, []byte(base64.StdEncoding.EncodeToString(pdf("bad"))), []byte("@@@@!!!!@@@@!!!!"), 1)
}

func TestUndecodableAttachmentDoesNotStopIntake(t *testing.T) {
	e := newEnv(t)
	e.deliver(brokenMsg("alex@example.org", "b1@example.org"))
	e.deliver(brokenMsg("stranger@example.net", "b2@example.net"))
	e.deliver(msg("alex@example.org", acceptAddr, "g1@example.org", goodAuth, att{name: "ok.pdf", mime: "application/pdf", body: pdf("ok")}))
	e.poll()
	if e.count("INBOX") != 0 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done'`) != 3 {
		t.Fatal("a broken message was left in the inbox")
	}
	if e.n(`SELECT count(*) FROM documents`) != 1 || e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatalf("documents = %d, held = %d", e.n(`SELECT count(*) FROM documents`), e.n(`SELECT count(*) FROM held_mail`))
	}
}

func (e *env) failingSetup() {
	e.t.Helper()
	// Filing fails for every message: there is no default collection.
	if _, err := e.d.W.Exec(`DELETE FROM collections`); err != nil {
		e.t.Fatal(err)
	}
	e.deliver(msg("alex@example.org", acceptAddr, "f1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
}

func TestTransientFailureIsRetriedAndFiledOnceFixed(t *testing.T) {
	e := newEnv(t)
	clock := e.svc.Now()
	e.svc.Now = func() time.Time { return clock }
	e.failingSetup()
	if err := e.svc.Poll(context.Background()); err == nil {
		t.Fatal("poll reported no failure")
	}
	if e.count("INBOX") != 1 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'pending' AND attempts = 1`) != 1 {
		t.Fatal("failed message was not left pending in the inbox")
	}
	if st, err := e.svc.Status(context.Background()); err != nil || st.Failing != 1 || st.State != "error" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if _, err := e.d.W.Exec(`INSERT INTO collections (id, name, is_default) VALUES (1, 'Household', 1)`); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(2 * time.Minute)
	e.poll()
	if e.count("INBOX") != 0 || e.n(`SELECT count(*) FROM documents`) != 1 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done'`) != 1 {
		t.Fatal("message was not filed after the fault cleared")
	}
	if st, _ := e.svc.Status(context.Background()); st.Failing != 0 {
		t.Fatalf("failing = %d after success", st.Failing)
	}
}

func TestPersistentFailureIsHeldAfterTheBound(t *testing.T) {
	e := newEnv(t)
	e.failingSetup()
	clock := e.svc.Now()
	e.svc.Now = func() time.Time { return clock }
	_ = e.svc.Poll(context.Background())
	if e.n(`SELECT count(*) FROM held_mail`) != 0 {
		t.Fatal("held before the bound")
	}
	clock = clock.Add(giveUpAfter + time.Minute)
	_ = e.svc.Poll(context.Background())
	if e.count("INBOX") != 0 || e.n(`SELECT count(*) FROM held_mail`) != 1 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done'`) != 1 {
		t.Fatal("message was not held and moved after the bound")
	}
}

func TestOneFailingMessageDoesNotBlockOthers(t *testing.T) {
	e := newEnv(t)
	// The first message cannot be filed; a stranger's is only held, which needs no collection.
	e.failingSetup()
	e.deliver(msg("stranger@example.net", acceptAddr, "f2@example.net", goodAuth, att{name: "b.pdf", mime: "application/pdf", body: pdf("b")}))
	_ = e.svc.Poll(context.Background())
	if e.n(`SELECT count(*) FROM held_mail`) != 1 || e.count("INBOX") != 1 {
		t.Fatal("a failing message blocked the next one")
	}
}

func TestGoneMessagesAreForgotten(t *testing.T) {
	e := newEnv(t)
	for _, q := range []string{
		`INSERT INTO mail_seen (uidvalidity, uid, state, at) VALUES (1, 99, 'pending', 1)`,
		`INSERT INTO mail_seen (uidvalidity, uid, state, outcome, at) VALUES (1, 98, 'done', 'skipped: not addressed to the mailbox', 1)`,
		`INSERT INTO mail_seen (uidvalidity, uid, state, outcome, at) VALUES (1, 97, 'done', 'imported 1', 1798000000)`,
	} {
		if _, err := e.d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	e.deliver(msg("alex@example.org", acceptAddr, "g1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
	e.claim()
	e.poll()
	if e.n(`SELECT count(*) FROM mail_seen WHERE uid IN (98, 99)`) != 0 || e.n(`SELECT count(*) FROM mail_seen WHERE uid = 97`) != 1 {
		t.Fatal("stale rows were not pruned, or a finished one was")
	}
}

func TestProcessedMessageIsNotCopiedAgainWithoutMove(t *testing.T) {
	e := newEnvCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}})
	e.deliver(msg("alex@example.org", acceptAddr, "n1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
	e.poll()
	e.poll()
	if e.count("Processed") != 1 {
		t.Fatalf("processed folder holds %d, want 1", e.count("Processed"))
	}
}

func TestAllowListedSenderWhoIsDisabledIsHeld(t *testing.T) {
	e := newEnv(t)
	if _, err := e.d.W.Exec(`UPDATE users SET disabled = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	e.deliver(msg("alex@example.org", acceptAddr, "d1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 0 || e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatal("mail of a disabled user was filed")
	}
}

func TestRejectedSearchMatchIsRecordedAndLeftInPlace(t *testing.T) {
	e := newEnv(t)
	// A substring match for the server, but not the accepted address.
	e.deliver(msg("alex@example.org", "x"+acceptAddr, "s1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
	e.poll()
	if e.count("INBOX") != 1 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done' AND outcome LIKE 'skipped:%'`) != 1 {
		t.Fatal("a rejected match was not recorded as seen")
	}
}

func TestOldRecordsOfMovedMessagesAreForgotten(t *testing.T) {
	e := newEnv(t)
	now := e.svc.Now()
	old, recent := now.Add(-limits.MailSeenRetention-time.Hour).Unix(), now.Add(-time.Hour).Unix()
	if _, err := e.d.W.Exec(`INSERT INTO mail_seen (uidvalidity, uid, state, outcome, at) VALUES
		(1, 900, 'done', 'imported 1', ?), (1, 901, 'done', 'imported 1', ?)`, old, recent); err != nil {
		t.Fatal(err)
	}
	e.claim()
	e.poll()
	if e.n(`SELECT count(*) FROM mail_seen WHERE uid = 900`) != 0 || e.n(`SELECT count(*) FROM mail_seen WHERE uid = 901`) != 1 {
		t.Fatal("want only the old record forgotten")
	}
}

// folders changes where the mailbox is read and processed mail goes.
func (e *env) folders(read, processed string) {
	e.t.Helper()
	ctx := context.Background()
	cfg, err := e.svc.Settings.Mail(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	cfg.ReadFolder, cfg.ProcessedFolder = read, processed
	if err := e.svc.Settings.Put(ctx, settings.KeyMail, cfg); err != nil {
		e.t.Fatal(err)
	}
}

func TestProcessedMailIsLeftInTheReadFolderAndReadOnce(t *testing.T) {
	for name, f := range map[string][2]string{
		"no folder":               {"INBOX", ""},
		"the read folder":         {"INBOX", "inbox"},
		"the default read folder": {"", "INBOX"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.folders(f[0], f[1])
			e.deliver(msg("alex@example.org", acceptAddr, "k1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
			e.deliver(msg("stranger@example.net", acceptAddr, "k2@example.net", goodAuth, att{name: "b.pdf", mime: "application/pdf", body: pdf("b")}))
			e.poll()
			if e.count("INBOX") != 2 || e.n(`SELECT count(*) FROM documents`) != 1 || e.n(`SELECT count(*) FROM held_mail`) != 1 {
				t.Fatalf("inbox %d, want both messages read and left there", e.count("INBOX"))
			}
			// Dropped by the admin, then polled long after the records would have been forgotten.
			if _, err := e.d.W.Exec(`DELETE FROM held_mail`); err != nil {
				t.Fatal(err)
			}
			if _, err := e.d.W.Exec(`UPDATE mail_seen SET at = 1`); err != nil {
				t.Fatal(err)
			}
			e.poll()
			e.poll()
			if e.count("INBOX") != 2 || e.n(`SELECT count(*) FROM documents`) != 1 || e.n(`SELECT count(*) FROM held_mail`) != 0 {
				t.Fatal("a message left in the folder was read again")
			}
		})
	}
}

func TestADomainRowAllowsEveryoneThere(t *testing.T) {
	const pass = "mx.example.com; dkim=pass header.d="
	for name, tc := range map[string]struct {
		from, auth string
		disableSam bool
		owner      int
	}{
		"anyone at the domain":          {from: "New.Person@example.com", auth: pass + "example.com", owner: 1},
		"a listed address wins":         {from: "sam@example.com", auth: pass + "example.com", owner: 2},
		"a disabled listed address":     {from: "sam@example.com", auth: pass + "example.com", disableSam: true},
		"a subdomain":                   {from: "x@mail.example.com", auth: pass + "example.com"},
		"a domain that only ends in it": {from: "x@badexample.com", auth: pass + "badexample.com"},
		"not vouched for by the server": {from: "x@example.com", auth: "mx.example.com; dkim=fail header.d=example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if _, err := e.d.W.Exec(`INSERT INTO mail_senders (address, user_id) VALUES ('*@example.com', 1), ('sam@example.com', 2)`); err != nil {
				t.Fatal(err)
			}
			if tc.disableSam {
				if _, err := e.d.W.Exec(`UPDATE users SET disabled = 1 WHERE id = 2`); err != nil {
					t.Fatal(err)
				}
			}
			e.deliver(msg(tc.from, acceptAddr, "w1@example.com", tc.auth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
			e.poll()
			held := 0
			if tc.owner == 0 {
				held = 1
			}
			if e.n(`SELECT count(*) FROM documents WHERE owner_id = ?`, tc.owner) != 1-held || e.n(`SELECT count(*) FROM documents`) != 1-held || e.n(`SELECT count(*) FROM held_mail`) != held {
				t.Fatalf("documents %d, held %d", e.n(`SELECT count(*) FROM documents`), e.n(`SELECT count(*) FROM held_mail`))
			}
		})
	}
}

func TestAnAllowedSendersLargeMessageThatKeepsFailingIsHeldAndNotFetchedAgain(t *testing.T) {
	e := newEnv(t)
	if _, err := e.d.W.Exec(`DELETE FROM collections`); err != nil {
		t.Fatal(err)
	}
	e.deliver(msg("alex@example.org", acceptAddr, "big@example.org", goodAuth,
		att{name: "a.pdf", mime: "application/pdf", body: append(pdf("big"), make([]byte, limits.HeldMailMaxBytes+(1<<20))...)}))
	clock := e.svc.Now()
	e.svc.Now = func() time.Time { return clock }
	_ = e.svc.Poll(context.Background())
	clock = clock.Add(giveUpAfter + time.Minute)
	_ = e.svc.Poll(context.Background())
	if e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done' AND outcome = 'held'`) != 1 || e.count("INBOX") != 0 {
		t.Fatal("large failing message was not held and moved")
	}
	if e.n(`SELECT count(*) FROM held_mail WHERE reason = 'failed'`) != 1 {
		t.Fatal("large message is not waiting for an admin")
	}
}

func TestPendingRowFromEarlyFailureBecomesSkippedWhenNotAddressed(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("alex@example.org", "notinbox@example.com", "m9@example.org", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x")}))
	e.poll()
	if _, err := e.d.W.Exec(`UPDATE mail_seen SET state = 'pending', outcome = '', attempts = 1`); err != nil {
		t.Fatal(err)
	}
	e.poll()
	if e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done' AND outcome LIKE 'skipped: not addressed%'`) != 1 {
		t.Fatal("stale pending row was not turned into a skipped row")
	}
	if st, _ := e.svc.Status(context.Background()); st.Failing != 0 {
		t.Fatalf("failing = %d", st.Failing)
	}
}

func TestFailingMessageBacksOffAndNewMailIsStillHandled(t *testing.T) {
	e := newEnv(t)
	e.failingSetup()
	clock := e.svc.Now()
	e.svc.Now = func() time.Time { return clock }
	attempts := func() int { return e.n(`SELECT attempts FROM mail_seen WHERE state = 'pending'`) }
	_ = e.svc.Poll(context.Background())
	if attempts() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts())
	}
	e.deliver(msg("stranger@example.net", acceptAddr, "f2@example.net", goodAuth, att{name: "b.pdf", mime: "application/pdf", body: pdf("b")}))
	clock = clock.Add(time.Minute)
	_ = e.svc.Poll(context.Background())
	if attempts() != 1 {
		t.Fatalf("retried inside the backoff: attempts = %d", attempts())
	}
	if e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatal("new mail was not handled while another message backed off")
	}
	clock = clock.Add(2 * time.Minute)
	_ = e.svc.Poll(context.Background())
	if attempts() != 2 {
		t.Fatalf("attempts = %d after the backoff, want 2", attempts())
	}
}

func TestMessagesBeingRetriedAreNotReportedAsAConnectionFault(t *testing.T) {
	e := newEnv(t)
	e.svc.Health = health.New()
	e.failingSetup()
	if err := e.svc.Poll(context.Background()); err == nil {
		t.Fatal("poll reported no failure")
	}
	for _, h := range e.svc.Health.Snapshot() {
		if h.Part == health.Mail && !h.OK {
			t.Fatalf("a filing failure marked the mailbox as unable to connect: %+v", h)
		}
	}
	st, err := e.svc.Status(context.Background())
	if err != nil || st.State != "error" || st.Message != "1 email couldn't be filed and will be tried again" {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestAPasswordToEnterAgainIsShownAsASentence(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.svc.Secrets.Remove(ctx, secrets.MailPassword); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Poll(ctx); err == nil {
		t.Fatal("poll without a password succeeded")
	}
	if st, _ := e.svc.Status(ctx); st.Message != "Enter the mail password again." {
		t.Fatalf("message = %q", st.Message)
	}
}

func TestAMissingPasswordIsReportedToHealthAsASentence(t *testing.T) {
	e := newEnv(t)
	e.svc.Health = health.New()
	ctx := context.Background()
	if err := e.svc.Secrets.Remove(ctx, secrets.MailPassword); err != nil {
		t.Fatal(err)
	}
	_ = e.svc.Poll(ctx)
	found := false
	for _, h := range e.svc.Health.Snapshot() {
		if h.Part != health.Mail {
			continue
		}
		found = true
		if h.OK || h.Message != "Enter the mail password again." || h.Fault != health.FaultPassword {
			t.Fatalf("health = %+v", h)
		}
	}
	if !found {
		t.Fatal("the mail part was not reported to health")
	}
}

func TestStatusSaysWhenACheckHasFinishedAndHowManyMessagesItHandled(t *testing.T) {
	e := newEnv(t)
	check := func(begun, read int) {
		t.Helper()
		st, err := e.svc.Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if st.ChecksBegun != begun || st.ChecksDone != begun || st.Read != read {
			t.Errorf("begun %d done %d read %d, want %d checks and %d read", st.ChecksBegun, st.ChecksDone, st.Read, begun, read)
		}
	}
	check(0, 0)
	e.deliver(msg("alex@example.org", acceptAddr, "a@example.org", "mx.example.com; dmarc=pass header.from=example.org", att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
	e.poll()
	check(1, 1)
	e.poll()
	check(2, 0)
}
