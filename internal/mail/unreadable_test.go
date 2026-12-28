package mail

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"testing"
)

func TestAFromNamingNobodyIsHeld(t *testing.T) {
	e := newEnv(t)
	raw := msg("alex@example.org", acceptAddr, "n1@example.org", goodAuth, pdfAtt("a.pdf", "n1"))
	e.deliver(bytes.Replace(raw, []byte("From: Alex <alex@example.org>"), []byte("From: undisclosed-recipients:;"), 1))
	e.poll()
	if e.n(`SELECT count(*) FROM held_mail WHERE from_addr = ''`) != 1 || e.count("INBOX") != 0 {
		t.Fatal("the message was not held")
	}
}

func TestAnInlineImageThatCannotBeDecodedIsNoted(t *testing.T) {
	e := newEnv(t)
	raw := msg("alex@example.org", acceptAddr, "i1@example.org", goodAuth, pdfAtt("a.pdf", "i1"),
		att{name: "photo.png", mime: "image/png", body: big("i1"), inline: true})
	e.deliver(bytes.Replace(raw, []byte(base64.StdEncoding.EncodeToString(big("i1"))), []byte("@@@@"), 1))
	e.poll()
	if got := e.outcomes(); len(got) != 1 || got[0] != "1 attachment could not be read" {
		t.Fatalf("notes = %q", got)
	}
}

func TestAMessageThatMakesTheCodePanicIsSetAsideAndTheRestIsRead(t *testing.T) {
	e := newEnv(t)
	index, panics := e.svc.Ingest.IndexMeta, 0
	e.svc.Ingest.IndexMeta = func(ctx context.Context, tx *sql.Tx, id int64, title, sender string, tags []string, notes string) error {
		if panics == 0 {
			panics++
			panic("boom")
		}
		return index(ctx, tx, id, title, sender, tags, notes)
	}
	e.deliver(msg("alex@example.org", acceptAddr, "p1@example.org", goodAuth, pdfAtt("a.pdf", "p1")))
	e.deliver(msg("alex@example.org", acceptAddr, "p2@example.org", goodAuth, pdfAtt("b.pdf", "p2")))
	e.poll()
	if e.n(`SELECT count(*) FROM documents WHERE filename = 'b.pdf'`) != 1 || e.n(`SELECT count(*) FROM documents`) != 1 {
		t.Fatalf("documents = %d", e.n(`SELECT count(*) FROM documents`))
	}
	if got := e.outcomes(); len(got) != 1 || got[0] != "Message could not be read" {
		t.Fatalf("notes = %q", got)
	}
	if e.count("INBOX") != 0 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done'`) != 2 {
		t.Fatalf("inbox = %d", e.count("INBOX"))
	}
}
