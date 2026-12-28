package mail

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/settings"
)

// The held kind alone accepts the address: the other kind's list lacks it.
func TestHeldMailIsFiledWithItsOwnKindsAddresses(t *testing.T) {
	const tax, from = "tax@example.com", "pat@example.org"
	for name, tc := range map[string]struct{ held, filed string }{
		"from the mailbox, filed while on Amazon SES": {settings.KindIMAP, settings.KindSES},
		"from Amazon SES, filed while on the mailbox": {settings.KindSES, settings.KindIMAP},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			e.kind(settings.KindIMAP)
			e.save(func(c *settings.Mail) {
				c.AcceptAddresses, c.SESAcceptAddresses = []string{tax}, []string{acceptAddr}
				if tc.held == settings.KindSES {
					c.AcceptAddresses, c.SESAcceptAddresses = c.SESAcceptAddresses, c.AcceptAddresses
				}
			})
			for _, q := range []string{
				`INSERT INTO collections (id, name) VALUES (2, 'Private')`,
				`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'received_at', 'tax@example.com', 2)`,
			} {
				if _, err := e.d.W.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			e.kind(tc.held)
			// Two, so that allowing the sender files one that was not chosen.
			for _, tag := range []string{"a", "b"} {
				raw := msg(from, tax, tag+"@example.org", goodAuth, pdfAtt(tag+".pdf", tag))
				if tc.held == settings.KindSES {
					s3.Put("inbox/"+tag, fakes.AmazonMail(from, tax, fakes.Verdict{Result: fakes.Pass}, raw))
				} else {
					e.deliver(raw)
				}
			}
			e.poll()
			e.kind(tc.filed)
			held, err := e.svc.ListHeld(context.Background())
			if err != nil || len(held) != 2 {
				t.Fatalf("held = %+v, %v", held, err)
			}
			if a, err := e.svc.AllowHeld(context.Background(), held[0].ID, 1); err != nil || a.Documents != 2 {
				t.Fatalf("allow = %+v, %v", a, err)
			}
			if n := e.n(`SELECT count(*) FROM documents WHERE received_at_address = ? AND collection_id = 2`, tax); n != 2 {
				t.Errorf("%d of 2 documents have their address and the rule's collection", n)
			}
		})
	}
}
