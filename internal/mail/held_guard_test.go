package mail

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

func TestDroppedMailIsNeitherFiledNorShownWhenItsSenderIsAllowed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(
		msg("robin@example.net", acceptAddr, "g1@example.net", netAuth, pdfAtt("a.pdf", "a")),
		msg("robin@example.net", acceptAddr, "g2@example.net", netAuth, pdfAtt("b.pdf", "b")),
	)
	dropped, kept := held[0].ID, held[1].ID
	if err := e.svc.DropHeld(ctx, dropped, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.HeldAttachment(ctx, dropped, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("attachment of a dropped message: %v", err)
	}
	if _, err := e.svc.AllowHeld(ctx, dropped, 2); !errors.Is(err, ErrNotFound) {
		t.Errorf("allowing from a dropped message: %v", err)
	}
	a, err := e.svc.AllowHeld(ctx, kept, 2)
	if err != nil || len(a.Released) != 1 || a.Documents != 1 {
		t.Fatalf("allow = %+v, %v", a, err)
	}
	if n := e.n(`SELECT count(*) FROM held_mail WHERE id = ? AND dropped_at IS NOT NULL`, dropped); n != 1 {
		t.Error("the dropped message was filed")
	}
}

func TestDroppedMailDoesNotCountTowardsTheHeldLimit(t *testing.T) {
	e := newEnv(t)
	for i := range limits.HeldMailMaxCount {
		// Just dropped, so the clean-up that a poll runs keeps them.
		if _, err := e.d.W.Exec(`INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at, dropped_at) VALUES ('x@example.net', 1, ?, 1, ?, ?)`,
			strings.Repeat("a", 64), e.svc.Now().Add(time.Hour).Unix()+int64(i), e.svc.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	e.holdAll(msg("stranger@example.net", acceptAddr, "g3@example.net", netAuth, pdfAtt("a.pdf", "a")))
}

func TestMailHeldAsForgedStaysHeldWhenItsSenderIsAllowed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(
		msg("robin@example.net", acceptAddr, "g4@example.net", "", pdfAtt("a.pdf", "a")),
		msg("robin@example.net", acceptAddr, "g5@example.net", netAuth, pdfAtt("b.pdf", "b")),
	)
	// The verdict stored with the message outlasts a looser setting.
	cfg, err := e.svc.Settings.Mail(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RequireAuthenticated = false
	if err := e.svc.Settings.Put(ctx, settings.KeyMail, cfg); err != nil {
		t.Fatal(err)
	}
	a, err := e.svc.AllowHeld(ctx, held[0].ID, 2) // newest first: the verified one
	if err != nil || len(a.Released) != 1 || a.Unverified != 1 {
		t.Fatalf("allow = %+v, %v", a, err)
	}
	if n := e.n(`SELECT count(*) FROM held_mail WHERE id = ?`, held[1].ID); n != 1 {
		t.Error("the forged message was filed")
	}
}

func TestForgedMailThatKeepsFailingIsHeldAsForged(t *testing.T) {
	e := newEnv(t)
	// Looking the sender up fails, so the message is given up on.
	if _, err := e.d.W.Exec(`ALTER TABLE mail_senders RENAME TO mail_senders_away`); err != nil {
		t.Fatal(err)
	}
	e.deliver(msg("alex@example.org", acceptAddr, "g6@example.org", "", pdfAtt("a.pdf", "a")))
	clock := e.svc.Now()
	e.svc.Now = func() time.Time { return clock }
	_ = e.svc.Poll(context.Background())
	clock = clock.Add(giveUpAfter + time.Minute)
	_ = e.svc.Poll(context.Background())
	held, err := e.svc.ListHeld(context.Background())
	if err != nil || len(held) != 1 || held[0].Reason != reasonAuth || held[0].CanAllow {
		t.Fatalf("held = %+v, %v", held, err)
	}
}

// whileFiling runs do once, while a message with a file that cannot be taken is being filed.
func (e *env) whileFiling(do func()) {
	at := e.svc.Now()
	done := false
	e.svc.Now = func() time.Time {
		if !done {
			done = true
			do()
		}
		return at
	}
}

func TestAMailBeingFiledCannotBeDropped(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "g7@example.net", netAuth, zipAtt("a.zip"), pdfAtt("b.pdf", "b")))
	var dropped error
	e.whileFiling(func() { dropped = e.svc.DropHeld(ctx, held[0].ID, 1) })
	if n, err := e.svc.AcceptHeld(ctx, held[0].ID, 2); err != nil || n != 1 {
		t.Fatalf("accept = %d, %v", n, err)
	}
	if !errors.Is(dropped, ErrFiling) {
		t.Errorf("drop while filing: %v", dropped)
	}
}

func TestHeldMailSaysWhyByTheSenderCheckInForce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	requireCheck := func(on bool) {
		cfg, err := e.svc.Settings.Mail(ctx)
		if err != nil {
			t.Fatal(err)
		}
		cfg.RequireAuthenticated = on
		if err := e.svc.Settings.Put(ctx, settings.KeyMail, cfg); err != nil {
			t.Fatal(err)
		}
	}
	requireCheck(false)
	if held := e.holdAll(msg("robin@example.net", acceptAddr, "g8@example.net", "", pdfAtt("a.pdf", "a"))); held[0].Reason != reasonUnknown || !held[0].CanAllow {
		t.Fatalf("with the check off: %+v", held[0])
	}
	requireCheck(true)
	held, err := e.svc.ListHeld(ctx)
	if err != nil || held[0].Reason != reasonAuth || held[0].CanAllow {
		t.Errorf("with the check on: %+v, %v", held, err)
	}
}
