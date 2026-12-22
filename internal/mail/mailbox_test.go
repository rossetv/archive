package mail

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

// serve runs a second server with one login and, when raw is set, one message,
// which has the UIDVALIDITY and UID of the first message of env's own.
func serve(t *testing.T, user string, wrap func(imapserver.Session) imapserver.Session, raw []byte) (port int) {
	t.Helper()
	srv := imapmemserver.New()
	u := imapmemserver.NewUser(user, "hunter2")
	_ = u.Create("INBOX", nil)
	srv.AddUser(u)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	is := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			s := srv.NewSession()
			if wrap != nil {
				s = wrap(s)
			}
			return s, nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}},
		InsecureAuth: true,
	})
	go func() { _ = is.Serve(ln) }()
	t.Cleanup(func() { _ = is.Close() })
	if raw != nil {
		c, err := imapclient.DialInsecure(ln.Addr().String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		if err := c.Login(user, "hunter2").Wait(); err != nil {
			t.Fatal(err)
		}
		cmd := c.Append("INBOX", int64(len(raw)), nil)
		if _, err := cmd.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	_, _ = fmt.Sscan(p, &port)
	return port
}

func (e *env) pointAt(user string, port int) {
	e.t.Helper()
	ctx := context.Background()
	cfg, err := e.svc.Settings.Mail(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	cfg.Username, cfg.Port = user, port
	if err := e.svc.Secrets.Set(ctx, secrets.MailPassword, cfg.Host, "hunter2"); err != nil {
		e.t.Fatal(err)
	}
	if err := e.svc.Settings.Put(ctx, settings.KeyMail, cfg); err != nil {
		e.t.Fatal(err)
	}
}

func TestAnotherMailboxIsReadAndTheFirstIsStillRemembered(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "")
	cfg, err := e.svc.Settings.Mail(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e.deliver(msg("stranger@example.net", acceptAddr, "a1@example.net", goodAuth, pdfAtt("a.pdf", "a")))
	e.poll()

	e.pointAt("other", serve(t, "other", nil, msg("alex@example.org", acceptAddr, "b1@example.org", goodAuth, pdfAtt("b.pdf", "b"))))
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 1 {
		t.Fatal("mail of the second mailbox was taken for mail already read")
	}

	e.pointAt("bot", cfg.Port)
	e.poll()
	if e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatal("mail of the first mailbox was handled again")
	}
}

func TestMailRememberedBeforeAnUpgradeIsNotReadAgain(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "")
	e.deliver(msg("alex@example.org", acceptAddr, "u1@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	if _, err := e.d.W.Exec(`INSERT INTO mail_seen (uidvalidity, uid, state, outcome, at) VALUES (1, 1, 'done', 'imported 1', ?)`, e.svc.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	e.claim()
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 0 {
		t.Fatal("a message already filed was filed again")
	}
}

// outOfTime makes the next poll run out of time once stop says so.
func (e *env) outOfTime(stop func() bool) {
	cancel := context.CancelFunc(func() {})
	e.svc.limit = func(ctx context.Context) (context.Context, context.CancelFunc) {
		ctx, cancel = context.WithCancel(ctx)
		return ctx, cancel
	}
	now := e.svc.Now
	e.svc.Now = func() time.Time {
		if stop() {
			cancel()
		}
		return now()
	}
}

func TestABacklogCutShortIsProgressAndGoesOnAtOnce(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"1", "2", "3"} {
		e.deliver(msg("alex@example.org", acceptAddr, id+"@example.org", goodAuth, pdfAtt("a.pdf", id)))
	}
	now := e.svc.Now
	e.outOfTime(func() bool { return e.n(`SELECT count(*) FROM documents`) == 1 })
	e.poll()
	st, err := e.svc.Status(context.Background())
	if err != nil || st.State != "ok" || st.Message != "1 of 3 read" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if len(e.svc.wakeCh()) != 1 {
		t.Fatal("the rest was left for the next interval")
	}
	e.svc.Now, e.svc.limit = now, nil
	e.poll()
	if st, _ = e.svc.Status(context.Background()); st.Message != "" || e.n(`SELECT count(*) FROM documents`) != 3 {
		t.Fatalf("after the rest: %+v", st)
	}
}

func TestAPollThatRunsOutOfTimeWithNothingReadIsAFault(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("alex@example.org", acceptAddr, "1@example.org", goodAuth, pdfAtt("a.pdf", "1")))
	e.outOfTime(func() bool { return e.n(`SELECT count(*) FROM mail_seen`) == 0 })
	if err := e.svc.Poll(context.Background()); err == nil {
		t.Fatal("poll reported no failure")
	}
	if len(e.svc.wakeCh()) != 0 {
		t.Fatal("a poll that read nothing is tried again at once")
	}
}

// rawSession serves messages as a real server would, header lines it cannot
// parse included; the test server alone neither finds nor returns those.
type rawSession struct {
	imapserver.SessionMove
	raw []byte
}

func (rawSession) Search(imapserver.NumKind, *imap.SearchCriteria, *imap.SearchOptions) (*imap.SearchData, error) {
	return &imap.SearchData{All: imap.UIDSetNum(1)}, nil
}

func (s rawSession) Fetch(w *imapserver.FetchWriter, _ imap.NumSet, opts *imap.FetchOptions) error {
	m := w.CreateMessage(1)
	m.WriteUID(1)
	m.WriteRFC822Size(int64(len(s.raw)))
	for _, sec := range opts.BodySection {
		b := s.raw
		if sec.Specifier == imap.PartSpecifierHeader {
			b = b[:bytes.Index(b, []byte("\r\n\r\n"))+4]
		}
		body := m.WriteBodySection(sec, int64(len(b)))
		if _, err := body.Write(b); err != nil {
			return err
		}
		if err := body.Close(); err != nil {
			return err
		}
	}
	return m.Close()
}

func TestAMessageWithABrokenHeaderIsNoted(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "")
	raw := []byte("To: " + acceptAddr + "\r\nthis line is no header\r\n\r\nhello\r\n")
	e.pointAt("bot2", serve(t, "bot2", func(s imapserver.Session) imapserver.Session {
		return rawSession{s.(imapserver.SessionMove), raw}
	}, nil))
	e.poll()
	if got := e.skipped(); len(got) != 1 || got[0].Outcome != "Message could not be read" {
		t.Fatalf("skipped = %+v", got)
	}
}
