package mail

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/limits"
)

// largePDF is too large to be held as a stranger's mail.
func largePDF(tag string) att {
	return att{name: tag + ".pdf", mime: "application/pdf", body: append(pdf(tag), make([]byte, limits.HeldMailMaxBytes)...)}
}

// leftUnfiled checks the one note for a mail that was put away unfiled.
func (e *env) leftUnfiled(why string) {
	e.t.Helper()
	got := e.skipped()
	if len(got) != 1 || !strings.Contains(got[0].Outcome, why) || !strings.Contains(got[0].Outcome, "Processed folder") ||
		strings.Contains(got[0].Outcome, "unknown") {
		e.t.Fatalf("skipped = %+v", got)
	}
	if e.n(`SELECT count(*) FROM held_mail WHERE from_addr <> 'x@example.net'`) != 0 || e.count("Processed") != 1 {
		e.t.Fatal("the mail was held, or was not put away")
	}
}

func TestALargeMailFailingTheSenderCheckIsHeldForAnAllowedSender(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.deliver(msg("alex@example.org", acceptAddr, "big1@example.org", "", largePDF("big1")))
	e.poll()
	held, err := e.svc.ListHeld(ctx)
	if err != nil || len(held) != 1 || held[0].Reason != reasonAuth {
		t.Fatalf("held = %+v, %v, skipped = %+v", held, err, e.skipped())
	}
	if data, err := e.svc.HeldAttachment(ctx, held[0].ID, 0); err != nil || len(data) != len(largePDF("big1").body) {
		t.Fatalf("preview = %d bytes, %v", len(data), err)
	}
	if n, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err != nil || n != 1 {
		t.Fatalf("accept = %d, %v", n, err)
	}
}

func TestAPutAwayLargeMailIsNotedForItsOwnReason(t *testing.T) {
	t.Run("the sender may not add files", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.d.W.Exec(`UPDATE groups SET perms = 1`); err != nil { // view only
			t.Fatal(err)
		}
		e.deliver(msg("alex@example.org", acceptAddr, "big2@example.org", goodAuth, largePDF("big2")))
		e.poll()
		e.leftUnfiled("may not add files")
	})
	t.Run("filing failed for a day and held mail has no room", func(t *testing.T) {
		e := newEnv(t)
		e.refuse("big3.pdf")
		e.deliver(msg("alex@example.org", acceptAddr, "big3@example.org", goodAuth, pdfAtt("a.pdf", "a"), largePDF("big3")))
		clock := e.svc.Now()
		e.svc.Now = func() time.Time { return clock }
		_ = e.svc.Poll(context.Background())
		clock = clock.Add(giveUpAfter + time.Minute)
		e.fillHeld()
		_ = e.svc.Poll(context.Background())
		e.leftUnfiled("could not be filed after a day and held mail is full")
		if got := e.skipped()[0].Outcome; !strings.Contains(got, "Partly filed: 1 document") {
			t.Fatalf("outcome = %q", got)
		}
	})
	t.Run("held mail has no room for it", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.d.W.Exec(`INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at) VALUES ('x@example.net', 1, ?, ?, ?)`,
			strings.Repeat("a", 64), limits.HeldMailMaxCount*limits.HeldMailMaxBytes, e.svc.Now().Add(time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
		e.deliver(msg("alex@example.org", acceptAddr, "big4@example.org", "", largePDF("big4")))
		e.poll()
		got := e.skipped()
		if len(got) != 1 || !strings.Contains(got[0].Outcome, "sender check failed and held mail is full") || e.n(`SELECT count(*) FROM held_mail`) != 1 {
			t.Fatalf("skipped = %+v", got)
		}
	})
}
