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

func TestAllowingASenderKeepsTheirMailThatGivesNoDocument(t *testing.T) {
	e := newEnv(t)
	held := e.holdAll(
		msg("robin@example.net", acceptAddr, "r1@example.net", "mx.example.com; dmarc=pass header.from=example.net", zipAtt("a.zip")),
		msg("robin@example.net", acceptAddr, "r2@example.net", "mx.example.com; dmarc=pass header.from=example.net", pdfAtt("b.pdf", "b")),
	)
	clicked := held[0] // newest first: the one with the PDF
	if _, err := e.svc.AllowHeld(context.Background(), clicked.ID, 2); err != nil {
		t.Fatal(err)
	}
	if n := e.n(`SELECT count(*) FROM held_mail`); n != 1 {
		t.Fatalf("held = %d, want the mail with nothing to file", n)
	}
}
