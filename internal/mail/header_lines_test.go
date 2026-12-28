package mail

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/settings"
)

// breakWith ends one line of the header, the one with the subject, in end.
func breakWith(raw []byte, end string) []byte {
	return bytes.Replace(raw, []byte("Subject: Water bill\r\n"), []byte("Subject: Water bill"+end), 1)
}

// given is a mailbox that hands over one message as it is. The server of the
// other tests writes its header anew.
type given struct {
	source
	raw []byte
}

func (g given) header(context.Context, msgUID) ([]byte, int64, bool, error) {
	return g.raw, int64(len(g.raw)), true, nil
}
func (g given) whole(context.Context, msgUID) ([]byte, bool, error) { return g.raw, true, nil }
func (g given) finish(context.Context, msgUID, string) error        { return nil }

func allLF(raw []byte) []byte { return bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")) }

func TestOnlyAHeaderThatReadsOneWayProvesItsSender(t *testing.T) {
	t.Parallel()
	bill := pdfAtt("a.pdf", "a")
	fromAmazon := passes("alex@example.org", plain("alex@example.org", "l@example.org", bill))
	fromMailbox := msg("alex@example.org", acceptAddr, "l@example.org", goodAuth, bill)
	for name, tc := range map[string]struct {
		kind  string
		raw   []byte
		filed bool
	}{
		"Amazon, CRLF":              {settings.KindSES, fromAmazon, true},
		"Amazon, one LF":            {settings.KindSES, breakWith(fromAmazon, "\n"), false},
		"Amazon, a CR in a line":    {settings.KindSES, breakWith(fromAmazon, "\rX\r\n"), false},
		"Amazon, a CR too many":     {settings.KindSES, breakWith(fromAmazon, "\r\r\n"), false},
		"Amazon, LF throughout":     {settings.KindSES, allLF(fromAmazon), false},
		"Amazon, LF in the body":    {settings.KindSES, bytes.Replace(fromAmazon, []byte("hello\r\n"), []byte("hel\nlo\r\n"), 1), true},
		"a mailbox, CRLF":           {settings.KindIMAP, fromMailbox, true},
		"a mailbox, LF throughout":  {settings.KindIMAP, allLF(fromMailbox), true},
		"a mailbox, one LF":         {settings.KindIMAP, breakWith(fromMailbox, "\n"), false},
		"a mailbox, a CR too many":  {settings.KindIMAP, breakWith(fromMailbox, "\r\r\n"), false},
		"a mailbox, one CRLF of LF": {settings.KindIMAP, bytes.Replace(allLF(fromMailbox), []byte("\n"), []byte("\r\n"), 1), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			e := newEnv(t)
			e.save(func(c *settings.Mail) { c.Kind = tc.kind })
			if err := e.svc.handle(ctx, &inbox{source: given{raw: tc.raw}, cfg: e.config(), box: "a"}, 1); err != nil {
				t.Fatal(err)
			}
			const proven = `SELECT count(*) FROM documents WHERE verified_from = 'alex@example.org'`
			if tc.filed {
				if e.n(proven) != 1 {
					t.Fatalf("not filed as from its sender: %d documents, %d held", e.n(`SELECT count(*) FROM documents`), e.n(`SELECT count(*) FROM held_mail`))
				}
				return
			}
			held, err := e.svc.ListHeld(ctx)
			if err != nil || len(held) != 1 || held[0].Reason != reasonAuth || held[0].CanAllow {
				t.Fatalf("held = %+v, %v", held, err)
			}
			if n, _, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err != nil || n != 1 {
				t.Fatalf("accept = %d, %v", n, err)
			}
			if e.n(proven) != 0 {
				t.Error("filed by hand, it counts as from a proven sender")
			}
		})
	}
}

func TestMailThatKeepsFailingIsHeldForItsLineEnds(t *testing.T) {
	t.Parallel()
	e, s3 := newSESEnv(t)
	// Looking the sender up fails, so the message is given up on.
	if _, err := e.d.W.Exec(`ALTER TABLE mail_senders RENAME TO mail_senders_away`); err != nil {
		t.Fatal(err)
	}
	s3.Put("inbox/l", breakWith(passes("alex@example.org", plain("alex@example.org", "l@example.org", pdfAtt("a.pdf", "a"))), "\n"))
	_ = e.svc.Poll(context.Background())
	e.later(giveUpAfter + time.Minute)
	_ = e.svc.Poll(context.Background())
	held, err := e.svc.ListHeld(context.Background())
	if err != nil || len(held) != 1 || held[0].Reason != reasonAuth || held[0].CanAllow {
		t.Fatalf("held = %+v, %v", held, err)
	}
}
