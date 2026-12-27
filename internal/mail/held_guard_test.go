package mail

import (
	"context"
	"errors"
	"os"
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
	if n, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 2); err != nil || n != 1 {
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

func TestHeldMailThatGivesNoDocumentStaysHeld(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "g9@example.net", netAuth, zipAtt("a.zip")))
	stays := func(how string) {
		t.Helper()
		list, err := e.svc.ListHeld(ctx)
		if err != nil || len(list) != 1 || list[0].Reason != reasonNoDocument {
			t.Fatalf("held after %s = %+v, %v", how, list, err)
		}
	}
	if n, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 2); err != nil || n != 0 {
		t.Fatalf("accept = %d, %v", n, err)
	}
	stays("filing once")
	a, err := e.svc.AllowHeld(ctx, held[0].ID, 2)
	if err != nil || a.Kept != 1 || a.Documents != 0 || len(a.Released) != 0 {
		t.Fatalf("allow = %+v, %v", a, err)
	}
	stays("allowing the sender")
	if n := e.n(`SELECT count(*) FROM mail_senders WHERE address = 'robin@example.net'`); n != 1 {
		t.Error("the sender was not allowed")
	}
}

// sumsKept is how many held messages still have their checksums in memory.
func (e *env) sumsKept() (n int) {
	e.svc.sums.Range(func(_, _ any) bool { n++; return true })
	return n
}

// refuse makes filing a file of this name fail, until the returned call.
func (e *env) refuse(name string) (allow func()) {
	e.t.Helper()
	if _, err := e.d.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON documents WHEN NEW.filename = '` + name + `' BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		e.t.Fatal(err)
	}
	return func() {
		if _, err := e.d.W.Exec(`DROP TRIGGER refuse`); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestMailFiledHalfwayIsSaidToBePartlyFiled(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "g10@example.net", netAuth, pdfAtt("a.pdf", "a"), pdfAtt("b.pdf", "b")))
	e.refuse("b.pdf")
	if _, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err == nil {
		t.Fatal("filing did not fail")
	}
	list, err := e.svc.ListHeld(ctx)
	if err != nil || len(list) != 1 || list[0].Filed != 1 {
		t.Fatalf("held = %+v, %v", list, err)
	}
	if err := e.svc.DropHeld(ctx, held[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	got := e.skipped()
	if len(got) != 1 || !strings.Contains(got[0].Outcome, "Partly filed: 1 document") {
		t.Fatalf("listed = %+v", got)
	}
	if n := e.sumsKept(); n != 0 {
		t.Errorf("checksums of %d dropped messages still kept", n)
	}
}

func TestFilingHeldMailAgainFilesOnlyWhatIsMissing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// Sam sees only the workshop, so not what is filed for Alex.
	for _, q := range []string{
		`INSERT INTO collections (id, name) VALUES (2, 'Workshop')`,
		`INSERT INTO groups (id, name, perms, all_collections) SELECT 2, 'Workshop', perms, 0 FROM groups WHERE id = 1`,
		`INSERT INTO group_collections (group_id, collection_id) VALUES (2, 2)`,
		`UPDATE group_members SET group_id = 2 WHERE user_id = 2`,
	} {
		if _, err := e.d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	held := e.holdAll(msg("robin@example.net", acceptAddr, "g11@example.net", netAuth, pdfAtt("a.pdf", "a"), pdfAtt("b.pdf", "b")))
	allow := e.refuse("b.pdf")
	if _, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err == nil {
		t.Fatal("filing did not fail")
	}
	allow()
	if _, err := e.svc.ListHeld(ctx); err != nil || e.sumsKept() != 1 {
		t.Fatalf("checksums kept while partly filed = %d, %v", e.sumsKept(), err)
	}
	if n, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 2); err != nil || n != 2 {
		t.Fatalf("accept = %d, %v", n, err)
	}
	if a, b := e.n(`SELECT count(*) FROM documents WHERE filename = 'a.pdf'`), e.n(`SELECT count(*) FROM documents WHERE filename = 'b.pdf'`); a != 1 || b != 1 {
		t.Errorf("copies: a %d, b %d", a, b)
	}
	if n := e.sumsKept(); n != 0 {
		t.Errorf("checksums of %d filed messages still kept", n)
	}
}

func TestMailGivenUpOnHalfwayIsSaidToBePartlyFiled(t *testing.T) {
	e := newEnv(t)
	e.refuse("b.pdf")
	e.deliver(msg("alex@example.org", acceptAddr, "g12@example.org", "mx.example.com; dmarc=pass header.from=example.org", pdfAtt("a.pdf", "a"), pdfAtt("b.pdf", "b")))
	clock := e.svc.Now()
	e.svc.Now = func() time.Time { return clock }
	_ = e.svc.Poll(context.Background())
	clock = clock.Add(giveUpAfter + time.Minute)
	_ = e.svc.Poll(context.Background())
	held, err := e.svc.ListHeld(context.Background())
	if err != nil || len(held) != 1 || held[0].Reason != reasonFailed || held[0].Filed != 1 {
		t.Fatalf("held = %+v, %v", held, err)
	}
}

func TestTheSenderCheckReadsAHeldMessageOncePerSetting(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "v1@example.net", netAuth, pdfAtt("a.pdf", "a")))
	if !held[0].CanAllow {
		t.Fatalf("held = %+v", held[0])
	}
	var sha string
	if err := e.d.R.QueryRow(`SELECT blob_sha256 FROM held_mail`).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	path, err := e.svc.Files.Path(sha)
	if err != nil {
		t.Fatal(err)
	}
	// With the file gone, only a kept answer can still vouch for the sender.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if again, err := e.svc.ListHeld(ctx); err != nil || !again[0].CanAllow {
		t.Errorf("listed again: %+v, %v", again, err)
	}
	cfg, err := e.svc.Settings.Mail(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.TrustedAuthservID = "other.example.com"
	if err := e.svc.Settings.Put(ctx, settings.KeyMail, cfg); err != nil {
		t.Fatal(err)
	}
	if other, err := e.svc.ListHeld(ctx); err != nil || other[0].CanAllow {
		t.Errorf("with another trusted server: %+v, %v", other, err)
	}
}

func TestHeldMailDoesNotSayATrashedDocumentIsInTheArchive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "g13@example.net", netAuth, pdfAtt("a.pdf", "a"), pdfAtt("b.pdf", "b")))
	e.refuse("b.pdf")
	if _, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err == nil {
		t.Fatal("filing did not fail")
	}
	if _, err := e.d.W.Exec(`UPDATE documents SET trashed_at = 1`); err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.ListHeld(ctx)
	if err != nil || len(list) != 1 || list[0].Filed != 0 {
		t.Fatalf("held = %+v, %v", list, err)
	}
	if err := e.svc.DropHeld(ctx, held[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	if got := e.skipped(); len(got) != 1 || strings.Contains(got[0].Outcome, "Partly filed") {
		t.Fatalf("listed = %+v", got)
	}
}

func TestAPartlyFiledHeldMessageIsReadOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "g14@example.net", netAuth, pdfAtt("a.pdf", "a"), pdfAtt("b.pdf", "b")))
	e.refuse("b.pdf")
	if _, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err == nil {
		t.Fatal("filing did not fail")
	}
	filed := func() int {
		t.Helper()
		list, err := e.svc.ListHeld(ctx)
		if err != nil || len(list) != 1 {
			t.Fatalf("held = %+v, %v", list, err)
		}
		return list[0].Filed
	}
	if n := filed(); n != 1 {
		t.Fatalf("filed = %d", n)
	}
	var sha string
	if err := e.d.R.QueryRow(`SELECT blob_sha256 FROM held_mail`).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	path, err := e.svc.Files.Path(sha)
	if err != nil {
		t.Fatal(err)
	}
	// Without the message, the count can only follow the Trash if what it held is remembered.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.W.Exec(`UPDATE documents SET trashed_at = 1`); err != nil {
		t.Fatal(err)
	}
	if n := filed(); n != 0 {
		t.Errorf("filed = %d after its document went to the Trash", n)
	}
	later := e.svc.Now().Add(limits.HeldMailTTL + time.Hour)
	e.svc.Now = func() time.Time { return later }
	if err := e.svc.PruneHeld(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.sumsKept(); n != 0 {
		t.Errorf("checksums of %d expired messages still kept", n)
	}
}

func TestAMessageThatCouldNotBeHeldIsKnownToTheCleanUp(t *testing.T) {
	e := newEnv(t)
	if _, err := e.d.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON held_mail BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	e.deliver(msg("stranger@example.net", acceptAddr, "g9@example.net", netAuth, pdfAtt("a.pdf", "a")))
	_ = e.svc.Poll(context.Background())
	if n := e.n(`SELECT count(*) FROM cleanable_files`); n != 1 {
		t.Errorf("%d files recorded, want 1", n)
	}
}
