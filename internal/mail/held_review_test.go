package mail

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// netAuth is a sender check that vouches for example.net.
const netAuth = "mx.example.com; dmarc=pass header.from=example.net"

func TestHeldMailSaysWhyAndRefusesToAllowAnUnverifiedSender(t *testing.T) {
	e := newEnv(t)
	doc := func(name string) att { return att{name: name + ".pdf", mime: "application/pdf", body: pdf(name)} }
	held := e.holdAll(
		msg("stranger@example.net", acceptAddr, "r1@example.net", netAuth, doc("a")),
		msg("alex@example.org", acceptAddr, "r2@example.org", "", doc("b")),
		msg("", acceptAddr, "r3@example.net", "", doc("c")),
	)
	got := map[string]bool{}
	for _, h := range held {
		got[h.From+" "+h.Reason] = h.CanAllow
		if h.CanAllow {
			continue
		}
		if _, err := e.svc.AllowHeld(context.Background(), h.ID, 2); !errors.Is(err, ErrCannotAllow) {
			t.Errorf("allow %q: %v", h.From, err)
		}
	}
	want := map[string]bool{"stranger@example.net unknown": true, "alex@example.org auth": false, " auth": false}
	for k, can := range want {
		if v, ok := got[k]; !ok || v != can {
			t.Errorf("held %q: can_allow %v, listed %v (all: %v)", k, v, ok, got)
		}
	}
	if n := e.n(`SELECT count(*) FROM documents`); n != 0 {
		t.Errorf("a refused allow filed %d documents", n)
	}

	// Mail held before reasons were kept is checked from the message itself.
	if _, err := e.d.W.Exec(`UPDATE held_mail SET reason = ''`); err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.ListHeld(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range list {
		if want := h.From == "stranger@example.net"; h.CanAllow != want {
			t.Errorf("old row %q: can_allow %v", h.From, h.CanAllow)
		}
	}
}

func TestDroppedMailCanBeBroughtBackUntilItIsDeleted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("stranger@example.net", acceptAddr, "d1@example.net", netAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x")}))
	id := held[0].ID
	now := e.svc.Now()
	e.svc.Now = func() time.Time { return now }

	if err := e.svc.DropHeld(ctx, id, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.HeldFiles(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("files of a dropped message: %v", err)
	}
	if _, _, err := e.svc.AcceptHeld(ctx, id, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("filing a dropped message: %v", err)
	}
	traced := func() bool {
		return slices.ContainsFunc(e.skipped(), func(s Skipped) bool { return s.From == "stranger@example.net" })
	}
	if !traced() {
		t.Error("the drop left no trace")
	}
	if err := e.svc.UndropHeld(ctx, id); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.svc.ListHeld(ctx); len(list) != 1 || traced() {
		t.Errorf("after undo: %+v, traced %v", list, traced())
	}

	if err := e.svc.DropHeld(ctx, id, 1); err != nil {
		t.Fatal(err)
	}
	now = now.Add(droppedKeep)
	if err := e.svc.UndropHeld(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("undo too late: %v", err)
	}
	if err := e.svc.PruneHeld(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.n(`SELECT count(*) FROM held_mail`); n != 0 {
		t.Errorf("%d dropped messages kept past their time", n)
	}
}

func TestHeldAttachmentIsTheOneAtThatPlaceInTheList(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("stranger@example.net", acceptAddr, "a1@example.net", goodAuth,
		att{name: "one.pdf", mime: "application/pdf", body: pdf("one")}, att{name: "two.pdf", mime: "application/pdf", body: pdf("two")}))
	files, err := e.svc.HeldFiles(ctx, held[0].ID)
	if err != nil || len(files) != 2 || files[1].Name != "two.pdf" || files[1].Size != int64(len(pdf("two"))) {
		t.Fatalf("files = %+v, %v", files, err)
	}
	if got, err := e.svc.HeldAttachment(ctx, held[0].ID, 1); err != nil || string(got) != string(pdf("two")) {
		t.Errorf("attachment 1 = %q, %v", got, err)
	}
	if _, err := e.svc.HeldAttachment(ctx, held[0].ID, 2); !errors.Is(err, ErrNotFound) {
		t.Errorf("attachment past the end: %v", err)
	}
}
