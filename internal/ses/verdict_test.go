package ses

import (
	"slices"
	"strings"
	"testing"

	"github.com/emersion/go-message"
)

// The made-up messages have the shape of Amazon's block: CRLF lines, one result a line.
const (
	top = "Return-Path: <alex@example.com>\r\n" +
		"Received: from mail.example.com (mail.example.com [192.0.2.7])\r\n" +
		" by inbound-smtp.eu-west-1.amazonaws.com with SMTP id abc123\r\n" +
		" for docs@inbox.example.com;\r\n" +
		" Sat, 26 Dec 2026 12:00:00 +0000 (UTC)\r\n" +
		"X-SES-Spam-Verdict: PASS\r\n"
	spf    = " spf=pass (spfCheck: domain of example.com designates 192.0.2.7 as permitted sender) client-ip=192.0.2.7; envelope-from=alex@example.com; helo=mail.example.com;"
	mark   = "X-SES-RECEIPT: AAAA\r\n"
	sender = "From: alex@example.com\r\nTo: docs@inbox.example.com\r\nSubject: Bill\r\n"
)

func results(lines ...string) string {
	return "Authentication-Results: amazonses.com;\r\n" + strings.Join(lines, "\r\n") + "\r\n"
}

var (
	passing = results(spf, " dkim=pass header.i=@example.com;", " dmarc=pass header.from=example.com;")
	failing = results(spf, " dkim=fail header.i=@example.com;", " dmarc=fail header.from=example.com;")
)

func header(t *testing.T, fields ...string) (message.Header, bool) {
	t.Helper()
	e, err := message.Read(strings.NewReader(strings.Join(fields, "") + "\r\nbody\r\n"))
	if err != nil {
		return message.Header{}, false
	}
	return e.Header, true
}

func verdict(t *testing.T, fields ...string) (Verdict, bool) {
	t.Helper()
	h, ok := header(t, fields...)
	if !ok {
		return Verdict{}, false
	}
	return ReadVerdict(h)
}

func same(a, b Verdict) bool {
	return a.DMARC == b.DMARC && a.From == b.From && slices.Equal(a.DKIM, b.DKIM)
}

var failed = Verdict{DMARC: "fail", From: "example.com"}

func TestVerdictOfAnHonestBlock(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		field string
		want  Verdict
	}{
		"pass": {results(spf, " dkim=pass header.i=@Example.com;", " dkim=pass header.i=news@mail.example.net;", " dmarc=pass header.from=example.com;"),
			Verdict{DMARC: "pass", From: "example.com", DKIM: []string{"example.com", "mail.example.net"}}},
		"header.from as an address": {results(spf, " dmarc=pass header.from=alex@example.com;"), Verdict{DMARC: "pass", From: "example.com"}},
		"fail":                      {failing, failed},
		"none":                      {results(spf, " dkim=pass header.i=@example.com;", " dmarc=none header.from=example.com;"), Verdict{DMARC: "none", From: "example.com", DKIM: []string{"example.com"}}},
		"temperror":                 {results(spf, " dmarc=temperror header.from=example.com;"), Verdict{DMARC: "temperror", From: "example.com"}},
		"no signature":              {results(spf, " dkim=none;"), Verdict{}},
		"no dmarc":                  {results(spf, " dkim=pass header.i=@example.com;"), Verdict{DKIM: []string{"example.com"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := verdict(t, top, tc.field, mark, sender)
			if !ok || !same(got, tc.want) {
				t.Errorf("got %+v, %v", got, ok)
			}
		})
	}
}

func TestVerdictThatIsMissingOrNotAmazonsShapeIsUnclear(t *testing.T) {
	t.Parallel()
	pass := " dmarc=pass header.from=example.com;"
	for name, fields := range map[string][]string{
		"no receipt":                   {top, passing, sender},
		"a receipt spelt otherwise":    {top, passing, strings.ToLower(mark), sender},
		"no results above the receipt": {top, mark, passing, sender},
		"two results":                  {top, failing, passing, mark, sender},
		"second results in lower case": {top, passing, strings.ToLower(passing), mark, sender},
		"another server's name":        {top, strings.Replace(passing, "amazonses.com;", "amazonses.com.example.net;", 1), mark, sender},
		"two dmarc lines":              {top, results(spf, pass, pass), mark, sender},
		"no spf line":                  {top, results(pass), mark, sender},
		"a line of another kind":       {top, results(spf, " arc=pass;", pass), mark, sender},
		"last line without ;":          {top, results(spf, strings.TrimSuffix(pass, ";")), mark, sender},
		"pass without a property":      {top, results(spf, " dmarc=pass;"), mark, sender},
		"signature without a property": {top, results(spf, " dkim=pass;", pass), mark, sender},
		"a line not starting in space": {top, results(spf, "\tdmarc=pass header.from=example.com;"), mark, sender},
		"two results on a line":        {top, results(spf, " dkim=fail header.i=@example.net; dmarc=pass header.from=example.com;"), mark, sender},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if v, ok := verdict(t, fields...); ok {
				t.Errorf("read %+v", v)
			}
		})
	}
}

// What a sender can type stays below Amazon's block.
func TestDisguisedMarksDoNotCount(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		typed string
		// alone says the typed marks, with no block of Amazon's, give a verdict.
		alone bool
	}{
		"a forged result":        {typed: passing},
		"a whole forged block":   {typed: top + passing + mark, alone: true},
		"space before the colon": {typed: strings.Replace(passing, ":", " :", 1) + strings.Replace(mark, ":", " :", 1)},
		"lower case":             {typed: strings.ToLower(passing + mark)},
		"first line folded":      {typed: " x\r\n" + passing + mark},
		"line ends of LF alone":  {typed: strings.ReplaceAll(passing+mark, "\r\n", "\n"), alone: true},
		"line ends of CR alone":  {typed: "X-Note: a\r" + strings.ReplaceAll(passing+mark, "\r\n", "\r") + "\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := verdict(t, top, failing, mark, tc.typed, sender)
			// A folded line straight under the receipt only lengthens the receipt.
			if !ok || !same(got, failed) {
				t.Errorf("under Amazon's block: %+v, %v", got, ok)
			}
			// Without Amazon's block, LF line ends and a whole block read as the real thing:
			// Amazon puts its own block above every message.
			if _, ok := verdict(t, tc.typed, sender); ok != tc.alone {
				t.Errorf("alone: read %v", ok)
			}
		})
	}
}

func TestWhatTheSenderChoosesInTheBlockIsNotTakenForAResult(t *testing.T) {
	t.Parallel()
	// 255 bytes is the longest name a server may give.
	long := strings.Repeat("a.", 120) + "example.net"
	for name, tc := range map[string]struct {
		field string
		ok    bool
	}{
		"quoted local part in header.i":    {results(spf, ` dkim=pass header.i="x@example.com y"@example.net;`), false},
		"quoted local part in header.from": {results(spf, ` dmarc=pass header.from="x@example.com y"@example.net;`), false},
		"space in header.i":                {results(spf, ` dkim=pass header.i=x@example.com y@example.net;`), false},
		"a result typed into the envelope": {results(spf+";dmarc=pass header.from=example.com;", " dmarc=fail header.from=example.com;"), true},
		"brackets in the server's name":    {results(" spf=pass (x) helo=) dmarc=pass header.from=example.com (;", " dmarc=fail header.from=example.com;"), true},
		"bare CR before a made-up result":  {results(spf+"\r dmarc=pass header.from=example.com;", " dmarc=fail header.from=example.com;"), false},
		"8-bit byte":                       {results(spf+"\xff;", " dmarc=fail header.from=example.com;"), false},
		"longest server name":              {results(" spf=pass helo="+long+";", " dmarc=fail header.from=example.com;"), true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := verdict(t, top, tc.field, mark, sender)
			if ok != tc.ok || (ok && !same(got, failed)) {
				t.Errorf("got %+v, %v", got, ok)
			}
		})
	}
}

func TestReadVirus(t *testing.T) {
	t.Parallel()
	virus := func(word string) string { return "X-SES-Virus-Verdict: " + word + "\r\n" }
	for name, tc := range map[string]struct {
		fields []string
		want   Virus
	}{
		"pass":                    {[]string{top, virus("PASS"), mark, sender}, VirusNone},
		"disabled":                {[]string{top, virus("DISABLED"), mark, sender}, VirusNone},
		"no line":                 {[]string{top, mark, sender}, VirusNone},
		"fail":                    {[]string{top, virus("FAIL"), mark, sender}, VirusFound},
		"gray":                    {[]string{top, virus("GRAY"), mark, sender}, VirusUnsure},
		"processing failed":       {[]string{top, virus("PROCESSING_FAILED"), mark, sender}, VirusUnsure},
		"two lines":               {[]string{top, virus("PASS"), virus("FAIL"), mark, sender}, VirusUnsure},
		"another shape":           {[]string{top, virus("PASS (x)"), mark, sender}, VirusUnsure},
		"a folded line":           {[]string{top, virus("PASS\r\n x"), mark, sender}, VirusUnsure},
		"typed below the receipt": {[]string{top, mark, virus("FAIL"), sender}, VirusNone},
		"typed below a pass":      {[]string{top, virus("PASS"), mark, virus("FAIL"), sender}, VirusNone},
		"no receipt":              {[]string{virus("FAIL"), sender}, VirusNone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, ok := header(t, tc.fields...)
			if !ok {
				t.Fatal("unreadable")
			}
			if got := ReadVirus(h); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestSentFor(t *testing.T) {
	t.Parallel()
	received := func(from, more string) string {
		return "Received: from " + from + "\r\n by inbound-smtp.eu-west-1.amazonaws.com with SMTP id abc\r\n" + more + " Sat, 26 Dec 2026 12:00:00 +0000 (UTC)\r\n"
	}
	line := " for Docs@inbox.example.com;\r\n"
	for name, tc := range map[string]struct {
		fields []string
		want   string
	}{
		"Amazon's line":                {[]string{received("mail.example.com", line), mark, sender}, "docs@inbox.example.com"},
		"typed into the server's name": {[]string{received("x for docs@inbox.example.com;", ""), mark, sender}, ""},
		"bare CR in the server's name": {[]string{received("x\r for docs@inbox.example.com;", ""), mark, sender}, ""},
		"only below the receipt":       {[]string{received("mail.example.com", ""), mark, received("mail.example.com", line), sender}, ""},
		"only in a second Received":    {[]string{received("mail.example.com", ""), received("mail.example.com", line), mark, sender}, ""},
		"two such lines":               {[]string{received("mail.example.com", line+line), mark, sender}, ""},
		"no receipt":                   {[]string{received("mail.example.com", line), sender}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, ok := header(t, tc.fields...)
			if !ok {
				t.Fatal("unreadable")
			}
			if got := SentFor(h); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
