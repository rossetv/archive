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
