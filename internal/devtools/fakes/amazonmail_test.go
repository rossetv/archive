package fakes

import (
	"strings"
	"testing"
)

func TestAmazonPutsItsBlockOnTop(t *testing.T) {
	t.Parallel()
	const own = "From: Alex <alex@example.com>\r\n\r\nmade up\r\n"
	got := string(AmazonMail("alex@example.com", "docs@inbox.example.com", Verdict{Result: Pass}, []byte(own)))
	rest := got
	for _, line := range []string{
		"Return-Path: <alex@example.com>", "Received: from mail.example.com ", " for docs@inbox.example.com;",
		"X-SES-Spam-Verdict:", "X-SES-Virus-Verdict:", "Received-SPF: pass",
		"Authentication-Results: amazonses.com;\r\n spf=pass ", " dkim=pass header.i=@example.com;",
		" dmarc=pass header.from=example.com;\r\nX-SES-RECEIPT:", "X-SES-DKIM-SIGNATURE:", own,
	} {
		_, after, ok := strings.Cut(rest, line)
		if !ok {
			t.Fatalf("%q is missing or out of order in\n%s", line, got)
		}
		rest = after
	}
}

func TestAmazonMailVerdictsAndChosenValues(t *testing.T) {
	t.Parallel()
	own := []byte("Subject: made up\r\n\r\n")
	mail := func(v Verdict) string {
		return string(AmazonMail(`"a @x"@example.com`, "sam@example.net, x", v, own))
	}
	chosen := mail(Verdict{Result: Fail, Helo: "a;b\rc", HeaderI: `"q r"@example.org`, HeaderFrom: "\xff"})
	for _, want := range []string{
		`envelope-from="a @x"@example.com; helo=` + "a;b\rc;\r\n", "from a;b\rc (", " for sam@example.net, x;\r\n",
		` dkim=fail header.i="q r"@example.org;`, " dmarc=fail header.from=\xff;",
	} {
		if !strings.Contains(chosen, want) {
			t.Errorf("no %q in %q", want, chosen)
		}
	}
	if got := mail(Verdict{Result: None}); !strings.Contains(got, "\r\n dkim=none;\r\n dmarc=none header.from=example.com;") {
		t.Errorf("none: %q", got)
	}
	if got := mail(Verdict{Result: NoBlock}); got != string(own) {
		t.Errorf("no block: %q", got)
	}
}
