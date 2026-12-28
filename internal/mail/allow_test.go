package mail

import (
	"context"
	"testing"
)

func (e *env) holdAll(raws ...[]byte) []Held {
	e.t.Helper()
	for _, raw := range raws {
		e.deliver(raw)
	}
	e.poll()
	held, err := e.svc.ListHeld(context.Background())
	if err != nil || len(held) != len(raws) {
		e.t.Fatalf("held = %d, %v", len(held), err)
	}
	return held
}

func TestAllowingASenderSaysWhatStaysHeldAndWhy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(
		msg("robin@example.net", acceptAddr, "r1@example.net", netAuth, zipAtt("a.zip")),
		msg("robin@example.net", acceptAddr, "r2@example.net", netAuth, pdfAtt("broken.pdf", "b")),
		msg("robin@example.net", acceptAddr, "r3@example.net", netAuth, pdfAtt("c.pdf", "c")),
	)
	if _, err := e.d.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON documents WHEN NEW.filename = 'broken.pdf' BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	a, err := e.svc.AllowHeld(ctx, held[0].ID, 2) // newest first: the one that files
	if err != nil || a.Kept != 2 || a.Mails != 1 || a.Documents != 1 {
		t.Fatalf("allow = %+v, %v", a, err)
	}
	list, err := e.svc.ListHeld(ctx)
	if err != nil || len(list) != 2 || list[0].Reason != reasonFailed || list[1].Reason != reasonNoDocument {
		t.Fatalf("still held = %+v, %v", list, err)
	}
}
