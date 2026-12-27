package mail

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/settings"
)

func TestOnlyAProvenSingleFromIsKeptForRules(t *testing.T) {
	const pass = "Authentication-Results: mx.example.com; dmarc=pass\r\n"
	for _, c := range []struct{ name, head, want string }{
		{"vouched for", pass + "From: Alex <Alex@Example.org>\r\n", "alex@example.org"},
		{"an address as the display name", pass + "From: \"boss@example.org\" <alex@example.org>\r\n", "alex@example.org"},
		{"no result", "From: alex@example.org\r\n", ""},
		{"failed", "Authentication-Results: mx.example.com; dmarc=fail\r\nFrom: alex@example.org\r\n", ""},
		{"another server's word", "Authentication-Results: mx.example.net; dmarc=pass\r\nFrom: alex@example.org\r\n", ""},
		{"two addresses", pass + "From: alex@example.org, sam@example.net\r\n", ""},
		{"two From headers", pass + "From: alex@example.org\r\nFrom: sam@example.net\r\n", ""},
		{"unreadable", pass + "From: alex@example.org <sam@example.net>, x\r\n", ""},
	} {
		e, err := readEntity([]byte(c.head + "\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		if got := senderProven(settings.Mail{TrustedAuthservID: "example.com"}, e); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSenderRulePlacesVouchedForMailAndNeverForgedMail(t *testing.T) {
	e := newEnv(t)
	for _, q := range []string{
		`INSERT INTO collections (id, name) VALUES (2, 'Private')`,
		`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'sender', '*@example.org', 2)`,
	} {
		if _, err := e.d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	const placed = `SELECT collection_id FROM documents WHERE source_detail LIKE ? || '%'`
	e.deliver(msg("alex@example.org", acceptAddr, "a@x", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("a")}))
	// Held as forged and as a stranger, then both released by hand.
	e.deliver(msg("forged@example.org", acceptAddr, "f@x", "mx.example.com; dmarc=fail", att{name: "f.pdf", mime: "application/pdf", body: pdf("f")}))
	e.deliver(msg("stranger@example.org", acceptAddr, "s@x", goodAuth, att{name: "s.pdf", mime: "application/pdf", body: pdf("s")}))
	e.poll()
	held, err := e.svc.ListHeld(context.Background())
	if err != nil || len(held) != 2 {
		t.Fatalf("held: %+v %v", held, err)
	}
	for _, h := range held {
		if _, _, err := e.svc.AcceptHeld(context.Background(), h.ID, 1); err != nil {
			t.Fatal(err)
		}
	}
	for from, want := range map[string]int{"alex@": 2, "forged@": 1, "stranger@": 2} {
		if got := e.n(placed, strings.ToLower(from)); got != want {
			t.Errorf("mail from %s... is in collection %d, want %d", from, got, want)
		}
	}
}
