package mail

import (
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/limits"
)

func TestAServerOnAnotherPortIsAnotherMailbox(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "")
	e.deliver(msg("alex@example.org", acceptAddr, "a1@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	e.poll()
	e.pointAt("bot", serve(t, "bot", nil, msg("alex@example.org", acceptAddr, "b1@example.org", goodAuth, pdfAtt("b.pdf", "b"))))
	e.poll()
	if n := e.n(`SELECT count(*) FROM documents`); n != 2 {
		t.Fatalf("documents = %d", n)
	}
}

func TestAMailboxNoLongerReadIsForgottenAfterTheRetention(t *testing.T) {
	e := newEnv(t)
	now := e.svc.Now()
	row := func(box string, uid int, at int64) {
		if _, err := e.d.W.ExecContext(context.Background(), `INSERT INTO mail_seen (mailbox, uidvalidity, uid, state, outcome, at) VALUES (?, 1, ?, 'done', 'held', ?)`, box, uid, at); err != nil {
			t.Fatal(err)
		}
	}
	old := now.Add(-limits.MailSeenRetention - time.Hour).Unix()
	row("left", 1, old)
	row("left", 2, old)
	row("back soon", 1, old)
	row("back soon", 2, now.Unix())
	e.poll()
	if e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = 'left'`) != 0 || e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = 'back soon'`) != 2 {
		t.Fatalf("left = %d, back soon = %d", e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = 'left'`), e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = 'back soon'`))
	}
}

func TestHeldMailMetAgainUnderAnotherNameIsNotHeldTwice(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "")
	raw := msg("stranger@example.net", acceptAddr, "s1@example.net", goodAuth, pdfAtt("a.pdf", "a"))
	e.deliver(raw)
	e.poll()
	e.pointAt("other", serve(t, "other", nil, raw))
	e.poll()
	if n := e.n(`SELECT count(*) FROM held_mail`); n != 1 {
		t.Fatalf("held = %d", n)
	}
	// Nor once an admin has thrown it away.
	held, err := e.svc.ListHeld(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DropHeld(context.Background(), held[0].ID); err != nil {
		t.Fatal(err)
	}
	e.pointAt("third", serve(t, "third", nil, raw))
	e.poll()
	if n := e.n(`SELECT count(*) FROM held_mail`); n != 0 {
		t.Fatalf("held after dropping = %d", n)
	}
}

func TestAnotherMailUnderAHeldMessageIDIsStillHeld(t *testing.T) {
	e := newEnv(t)
	for _, tag := range []string{"a", "b"} {
		e.deliver(msg("stranger@example.net", acceptAddr, "s1@example.net", goodAuth, pdfAtt("a.pdf", tag)))
	}
	e.poll()
	if n := e.n(`SELECT count(*) FROM held_mail`); n != 2 {
		t.Fatalf("held = %d", n)
	}
}
