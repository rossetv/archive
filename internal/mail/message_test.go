package mail

import (
	"io"
	"strings"
	"testing"

	"github.com/emersion/go-message"
)

func walkRaw(t *testing.T, raw string) ([]string, walked) {
	t.Helper()
	e, err := readEntity([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	w, err := eachAttachment(e, func(a attachment, _ io.Reader) error {
		names = append(names, a.Name)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names, w
}

func TestASmallImageWithNoClearDispositionIsKept(t *testing.T) {
	for name, tc := range map[string]struct {
		headers string
		files   int
	}{
		"unquoted file name with a space": {"Content-Type: image/jpeg\r\nContent-Disposition: attachment; filename=my receipt.jpg\r\n", 1},
		"no disposition":                  {"Content-Type: image/jpeg; name=receipt.jpg\r\n", 1},
		"no disposition, part of a page":  {"Content-Type: image/png; name=logo.png\r\nContent-ID: <a>\r\n", 0},
		"no disposition, no name":         {"Content-Type: image/png\r\n", 0},
		"inline that does not parse":      {"Content-Type: image/png; name=logo.png\r\nContent-Disposition: inline; filename=my logo.png\r\n", 0},
		"text attached the same way":      {"Content-Type: text/plain\r\nContent-Disposition: attachment; filename=my notes.txt\r\n", 1},
		"forwarded mail, unquoted name":   {"Content-Type: message/rfc822; name=my mail.eml\r\n", 1},
	} {
		t.Run(name, func(t *testing.T) {
			body := "tiny"
			if strings.Contains(tc.headers, "message/") {
				body = "Content-Type: application/pdf\r\n\r\nx"
			}
			if got, _ := walkRaw(t, tc.headers+"\r\n"+body); len(got) != tc.files {
				t.Fatalf("files = %q, want %d", got, tc.files)
			}
		})
	}
}

func TestASenderNameThatIsNotCleanStillNamesTheSender(t *testing.T) {
	for _, from := range []string{
		"\"Jos\xe9\" <alex@example.org>",
		"Jos\xe9 <alex@example.org>",
		"Smith-style, Alex (Home) <alex@example.org>",
	} {
		var h message.Header
		h.Set("From", from)
		if got := fromAddress(h); got != "alex@example.org" {
			t.Errorf("%q read as %q", from, got)
		}
	}
}

func TestDomainsAreComparedInOneForm(t *testing.T) {
	for _, tc := range []struct {
		results, from string
		want          bool
	}{
		{"dmarc=pass header.from=xn--mnchen-3ya.example", "alex@münchen.example", true},
		{"dmarc=pass header.from=XN--MNCHEN-3YA.example", "alex@MÜNCHEN.example", true},
		{"dmarc=pass header.from=example.org.", "alex@example.org", true},
		{"dkim=pass header.d=xn--mnchen-3ya.example", "alex@münchen.example", true},
		{"dmarc=pass header.from=xn--mnchen-3ya.example", "alex@munchen.example", false},
		{"dmarc=pass header.from=xn--example-.org", "alex@example.org", false},
	} {
		var h message.Header
		h.Set("Authentication-Results", "mx.example.com; "+tc.results)
		if got := authenticated(h, "mx.example.com", tc.from); got != tc.want {
			t.Errorf("%s for %s: %v", tc.results, tc.from, got)
		}
	}
}
