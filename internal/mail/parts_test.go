package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"github.com/emersion/go-message"
)

func pdfAtt(name, tag string) att { return att{name: name, mime: "application/pdf", body: pdf(tag)} }

// undecodable spoils an attachment's base64 so that nothing of it decodes.
func undecodable(raw []byte, tag string) []byte {
	return bytes.Replace(raw, []byte(base64.StdEncoding.EncodeToString(pdf(tag))), []byte("@@@@!!!!@@@@!!!!"), 1)
}

func (e *env) outcomes() []string {
	var out []string
	for _, k := range e.skipped() {
		out = append(out, k.Outcome)
	}
	slices.Sort(out)
	return out
}

func TestABrokenMessageKeepsWhatDecodesAndSaysSo(t *testing.T) {
	whole := msg("alex@example.org", acceptAddr, "c1@example.org", goodAuth, pdfAtt("a.pdf", "c1"))
	for name, raw := range map[string][]byte{
		"no closing boundary": bytes.TrimSuffix(whole, []byte("--XX--\r\n")),
		"junk after a part":   bytes.Replace(whole, []byte("--XX--\r\n"), []byte("--XX\r\nno colon here\r\n\r\nx\r\n--XX--\r\n"), 1),
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.deliver(raw)
			e.poll()
			if e.n(`SELECT count(*) FROM documents`) != 1 || e.count("INBOX") != 0 {
				t.Fatalf("documents = %d, inbox = %d", e.n(`SELECT count(*) FROM documents`), e.count("INBOX"))
			}
			if got := e.outcomes(); len(got) != 1 || !strings.Contains(got[0], "damaged") {
				t.Fatalf("notes = %q", got)
			}
		})
	}
}

func TestABrokenMessageFromAStrangerIsHeld(t *testing.T) {
	e := newEnv(t)
	e.deliver(bytes.TrimSuffix(msg("stranger@example.net", acceptAddr, "c2@example.net", goodAuth, pdfAtt("a.pdf", "c2")), []byte("--XX--\r\n")))
	e.poll()
	if e.n(`SELECT count(*) FROM held_mail`) != 1 || e.count("INBOX") != 0 {
		t.Fatal("the message was not held")
	}
}

func TestEveryPartLeftOutIsNoted(t *testing.T) {
	e := newEnv(t)
	raw := msg("alex@example.org", acceptAddr, "d1@example.org", goodAuth, pdfAtt("a.pdf", "d1a"), pdfAtt("b.pdf", "d1b"), pdfAtt("c.pdf", "d1c"),
		att{name: "p.png", mime: "image/png", body: big("d1")})
	raw = undecodable(undecodable(raw, "d1a"), "d1b")
	raw = bytes.Replace(raw, []byte(base64.StdEncoding.EncodeToString(big("d1"))), []byte("@@@@"), 1)
	e.deliver(raw)
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 1 {
		t.Fatalf("documents = %d", e.n(`SELECT count(*) FROM documents`))
	}
	// The spoilt image was attached, so it counts like the other two.
	if got := e.outcomes(); len(got) != 1 || got[0] != "3 attachments could not be read" {
		t.Fatalf("notes = %q", got)
	}
}

func TestAMessageWithNothingAttachedIsNoted(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("alex@example.org", acceptAddr, "e1@example.org", goodAuth))
	e.poll()
	if got := e.outcomes(); len(got) != 1 || !strings.Contains(got[0], "No attachments") {
		t.Fatalf("notes = %q", got)
	}
}

func TestASmallImageIsFiledWhenAttachedNotWhenInline(t *testing.T) {
	e := newEnv(t)
	small := []byte("\x89PNG\r\n\x1a\nreceipt")
	e.deliver(msg("alex@example.org", acceptAddr, "s1@example.org", goodAuth,
		att{name: "receipt.png", mime: "image/png", body: small},
		att{name: "logo.png", mime: "image/png", body: append(small, 'l'), inline: true}))
	e.poll()
	if e.n(`SELECT count(*) FROM documents WHERE filename = 'receipt.png'`) != 1 || e.n(`SELECT count(*) FROM documents`) != 1 {
		t.Fatalf("documents = %d", e.n(`SELECT count(*) FROM documents`))
	}
}

func TestSenderHeadersInAnyCharsetAreRead(t *testing.T) {
	for name, from := range map[string]string{
		"windows-1252":            "=?windows-1252?Q?Jos=E9?= <alex@example.org>",
		"iso-8859-15":             "=?iso-8859-15?Q?=A4uro?= <alex@example.org>",
		"unquoted comma":          "Santander, S.A. <alex@example.org>",
		"charset nobody knows of": "=?x-nothing?Q?a?= <alex@example.org>",
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			raw := msg("alex@example.org", acceptAddr, "h1@example.org", goodAuth, pdfAtt("a.pdf", "h1"))
			raw = bytes.Replace(raw, []byte("From: Alex <alex@example.org>"), []byte("From: "+from), 1)
			raw = bytes.Replace(raw, []byte("To: "+acceptAddr), []byte("To: "+strings.Replace(from, "alex@example.org", acceptAddr, 1)), 1)
			e.deliver(raw)
			e.poll()
			if e.n(`SELECT count(*) FROM documents`) != 1 {
				t.Fatalf("documents = %d, held = %d", e.n(`SELECT count(*) FROM documents`), e.n(`SELECT count(*) FROM held_mail`))
			}
		})
	}
}

func TestAFromHeaderThatCannotBeReadNamesNoSender(t *testing.T) {
	for _, from := range []string{
		"mallory@example.net <alex@example.org> x",
		"Mallory <mallory@example.net>, Santander, S.A. <alex@example.org>",
		"mallory@example.net, Santander, S.A. <alex@example.org>",
		`"<alex@example.org>" <mallory@example.net`,
		"Santander, S.A. alex@example.org",
		strings.Repeat("a", 400) + "@example.org",
	} {
		var h message.Header
		h.Set("From", from)
		if got := fromAddress(h); got != "" {
			t.Errorf("%q read as %q", from, got)
		}
	}
}

func TestDKIMVouchesThroughTheSigningIdentity(t *testing.T) {
	for results, want := range map[string]bool{
		"dkim=pass header.i=@example.org header.s=a": true,
		"dkim=pass header.i=bills@mail.example.org":  true,
		"dkim=pass header.i=@example.net":            false,
		"dkim=pass header.i=@badexample.org":         false,
		"dkim=pass header.i=example.org":             false,
		"dkim=fail header.i=@example.org":            false,
	} {
		var h message.Header
		h.Set("Authentication-Results", "mx.example.com; "+results)
		if got := authenticated(h, "mx.example.com", "alex@example.org"); got != want {
			t.Errorf("%s: %v", results, got)
		}
	}
}

func TestAllowingASenderFilesWhatElseIsHeldFromThemAndPassesTheCheck(t *testing.T) {
	e := newEnv(t)
	for i, auth := range []string{goodAuth, goodAuth, "mx.example.com; dmarc=fail header.from=example.org", ""} {
		tag := "g" + string(rune('a'+i))
		e.deliver(msg("sam@example.org", acceptAddr, tag+"@example.org", auth, pdfAtt(tag+".pdf", tag)))
	}
	e.deliver(msg("other@example.org", acceptAddr, "o@example.org", goodAuth, pdfAtt("o.pdf", "o")))
	e.poll()
	ctx := context.Background()
	held, err := e.svc.ListHeld(ctx)
	if err != nil || len(held) != 5 {
		t.Fatalf("held = %+v, %v", held, err)
	}
	// Newest first: the last of sam's two good ones is the one clicked.
	a, err := e.svc.AllowHeld(ctx, held[3].ID, 2)
	if err != nil || a.Documents != 2 || len(a.Released) != 2 || a.Unverified != 2 {
		t.Fatalf("allow = %+v, %v", a, err)
	}
	if e.n(`SELECT count(*) FROM documents WHERE filename IN ('ga.pdf', 'gb.pdf')`) != 2 || e.n(`SELECT count(*) FROM documents`) != 2 ||
		e.n(`SELECT count(*) FROM held_mail`) != 3 {
		t.Fatalf("documents = %d, held = %d", e.n(`SELECT count(*) FROM documents`), e.n(`SELECT count(*) FROM held_mail`))
	}
}
