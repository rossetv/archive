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

func TestRecordsOfAMailboxNoLongerReadAreForgottenAfterTheRetention(t *testing.T) {
	e := newEnv(t)
	now := e.svc.Now()
	old := now.Add(-limits.MailSeenRetention - time.Hour).Unix()
	for uid, at := range []int64{old, now.Unix()} {
		if _, err := e.d.W.Exec(`INSERT INTO mail_seen (mailbox, uidvalidity, uid, state, outcome, at) VALUES ('left', 1, ?, 'done', 'held', ?)`, uid, at); err != nil {
			t.Fatal(err)
		}
	}
	e.poll()
	if n := e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = 'left'`); n != 1 || e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = 'left' AND uid = 0`) != 0 {
		t.Fatalf("records left = %d, want the recent one alone", n)
	}
}

func TestAnotherMailboxsPendingMailIsNeitherCountedNorForgotten(t *testing.T) {
	e := newEnv(t)
	var box string
	// A record of this mailbox that the search no longer finds, and its twin elsewhere.
	e.deliver(msg("alex@example.org", acceptAddr, "1@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	e.poll()
	if err := e.d.R.QueryRow(`SELECT mailbox FROM mail_seen`).Scan(&box); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{box, "elsewhere"} {
		if _, err := e.d.W.Exec(`INSERT INTO mail_seen (mailbox, uidvalidity, uid, state, at, attempts, last_attempt_at) VALUES (?, 1, 99, 'pending', ?, 1, ?)`,
			m, e.svc.Now().Unix(), e.svc.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	st, err := e.svc.Status(context.Background())
	if err != nil || st.Failing != 1 {
		t.Fatalf("failing = %d, %v", st.Failing, err)
	}
	e.poll()
	if e.n(`SELECT count(*) FROM mail_seen WHERE uid = 99 AND mailbox = 'elsewhere'`) != 1 || e.n(`SELECT count(*) FROM mail_seen WHERE uid = 99`) != 1 {
		t.Fatal("pruning was not limited to the mailbox being read")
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
