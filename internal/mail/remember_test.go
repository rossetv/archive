package mail

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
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
	if err := e.svc.DropHeld(context.Background(), held[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	e.pointAt("third", serve(t, "third", nil, raw))
	e.poll()
	if n := e.n(`SELECT count(*) FROM held_mail WHERE dropped_at IS NULL`); n != 0 {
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

func TestAStandardPortIsNotPartOfTheMailboxName(t *testing.T) {
	tls := settings.Mail{Host: "imap.example.com", Username: "bot"}
	starttls, other := tls, tls
	starttls.Security, starttls.Port = "starttls", 143
	other.Port = 1993
	if mailboxKey(tls) != mailboxKey(starttls) || mailboxKey(tls) == mailboxKey(other) {
		t.Fatalf("names = %q, %q, %q", mailboxKey(tls), mailboxKey(starttls), mailboxKey(other))
	}
}

func TestRecordsNamedWithAStandardPortAreStillMatched(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg, err := e.svc.Settings.Mail(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Port = 143
	if err := e.svc.Settings.Put(ctx, settings.KeyMail, cfg); err != nil {
		t.Fatal(err)
	}
	for uid, port := range []string{"143", "993"} {
		if _, err := e.d.W.Exec(`INSERT INTO mail_seen (mailbox, uidvalidity, uid, state, at) VALUES (?, 1, ?, 'done', 1)`,
			cfg.Host+"\n"+port+"\nbot\nINBOX", uid); err != nil {
			t.Fatal(err)
		}
	}
	e.claim()
	if n := e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = ?`, mailboxKey(cfg)); n != 2 {
		t.Fatalf("records under the mailbox's name = %d", n)
	}
}

func TestDroppedHeldMailMovedBackToTheInboxIsHeldAgain(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "Processed")
	held := e.holdAll(msg("stranger@example.net", acceptAddr, "s1@example.net", goodAuth, pdfAtt("a.pdf", "a")))
	if err := e.svc.DropHeld(context.Background(), held[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	// Moved back hours later, while the drop can still be undone.
	later := e.svc.Now().Add(droppedKeep - time.Hour)
	e.svc.Now = func() time.Time { return later }
	c := e.client()
	if _, err := c.Select("Processed", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Move(imap.UIDSetNum(1), "INBOX").Wait(); err != nil {
		t.Fatal(err)
	}
	e.poll()
	if n := e.n(`SELECT count(*) FROM held_mail WHERE dropped_at IS NULL AND expires_at = ?`, later.Add(limits.HeldMailTTL).Unix()); n != 1 {
		t.Fatalf("held with a fresh month to decide = %d", n)
	}
	if got := e.skipped(); slices.ContainsFunc(got, func(s Skipped) bool { return strings.HasPrefix(s.Outcome, "Discarded") }) {
		t.Errorf("still listed as dropped: %+v", got)
	}
}

func TestHeldMailNotHeldAgainIsListedOnce(t *testing.T) {
	e := newEnv(t)
	e.folders("INBOX", "")
	raw := msg("stranger@example.net", acceptAddr, "s1@example.net", goodAuth, pdfAtt("a.pdf", "a"))
	held := e.holdAll(raw)
	e.pointAt("other", serve(t, "other", nil, raw))
	e.poll()
	if got := e.skipped(); len(got) != 0 {
		t.Fatalf("listed while still held: %+v", got)
	}
	if err := e.svc.DropHeld(context.Background(), held[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"third", "fourth"} {
		e.pointAt(user, serve(t, user, nil, raw))
		e.poll()
	}
	// The drop is listed too.
	got := slices.DeleteFunc(e.skipped(), func(s Skipped) bool { return strings.HasPrefix(s.Outcome, "Discarded") })
	if len(got) != 1 || got[0].Outcome != "Held before, so not held again" || got[0].From != "stranger@example.net" {
		t.Fatalf("listed = %+v", got)
	}
}
