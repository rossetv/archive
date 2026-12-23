package mail

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// wordsOf holds one message from a stranger and returns its words.
func wordsOf(t *testing.T, contentType, body string) (string, bool) {
	t.Helper()
	e := newEnv(t)
	held := e.holdAll(fmt.Appendf(nil, "Authentication-Results: %s\r\nFrom: robin@example.net\r\nTo: %s\r\nSubject: Hello\r\n"+
		"Message-ID: <words@example.net>\r\nMIME-Version: 1.0\r\n%s\r\n\r\n%s\r\n", netAuth, acceptAddr, contentType, body))
	text, cut, err := e.svc.HeldText(context.Background(), held[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return text, cut
}

func parts(subtype string, parts ...string) (string, string) {
	return "Content-Type: multipart/" + subtype + "; boundary=XX", "--XX\r\n" + strings.Join(parts, "\r\n--XX\r\n") + "\r\n--XX--"
}

func TestHeldTextIsThePlainPartOrElseTheMarkupsWords(t *testing.T) {
	alternative, both := parts("alternative", "Content-Type: text/plain\r\n\r\nPlain words", "Content-Type: text/html\r\n\r\n<p>Markup words</p>")
	mixed, withFiles := parts("mixed", "Content-Type: text/plain\r\n\r\nAbove",
		"Content-Type: text/plain\r\nContent-Disposition: attachment; filename=notes.txt\r\n\r\nIn a file",
		"Content-Type: message/rfc822\r\n\r\nContent-Type: text/plain\r\n\r\nSomeone else's words")
	footedType, footed := parts("mixed", "Content-Type: text/html\r\n\r\n<p>The body</p>", "Content-Type: text/plain\r\n\r\nList footer")
	for name, c := range map[string]struct{ contentType, body, want string }{
		"plain before markup":        {alternative, both, "Plain words"},
		"files and forwarded mail":   {mixed, withFiles, "Above\n\nSomeone else's words"},
		"markup with a plain footer": {footedType, footed, "The body\n\nList footer"},
		"no type":                    {"X-Mailer: none", "One\r\n\r\n\r\n\r\nTwo", "One\n\nTwo"},
		"charset and encoding":       {"Content-Type: text/plain; charset=windows-1252\r\nContent-Transfer-Encoding: quoted-printable", "Caf=E9 =96 10=80", "Café – 10€"},
		"an unknown charset":         {"Content-Type: text/plain; charset=x-nobody", "Caf\xe9 ok", "Caf\uFFFD ok"},
		"control characters":         {"Content-Type: text/plain; charset=utf-8", "a\x00b\x1b[31m \u202egpj.exe\u2069", "ab[31m gpj.exe"},
		"markup only": {"Content-Type: text/html", `<html><head><meta charset=utf-8><title>Title</title><style>p{color:red}</style></head>
			<body><!-- <p>comment</p> --><div style="display : none ; max-height:0">Preheader <div>nested</div></div><p hidden>Secret
			<h1>Your&nbsp;bill</h1><script>alert("</p>")</script><template><p>spare</p></template>
			<p>Pay   <a href="https://evil.example/x" title="a > b">here</a> by <b>Friday</b>.<br>Thanks<img src=x onerror=alert(1) alt=pic></p>
			<table><tr><td>Total</td><td>&lt;12&gt; &amp; 1 < 2</td></tr></table>
			<span style="visibility:hidden">unseen</span></body></html>`, "Your\u00a0bill\n\nPay here by Friday.\nThanks\n\nTotal <12> & 1 < 2"},
		"markup that stays text":      {"Content-Type: text/html", "&lt;script&gt;alert(1)&lt;/script&gt;", "<script>alert(1)</script>"},
		"a head never closed":         {"Content-Type: text/html", "<html><head><meta charset=utf-8><p>Real body</p>", "Real body"},
		"hidden until its cell ends":  {"Content-Type: text/html", `<table><tr><td><div style="display:none">Pre</td></tr></table><p>Real body</p>`, "Real body"},
		"hidden but never closed":     {"Content-Type: text/html", "<div hidden>Still here", "Still here"},
		"a slash on a script":         {"Content-Type: text/html", "<script src=a.js/>alert(1)</script><style />p{}</style>Body", "Body"},
		"an empty comment":            {"Content-Type: text/html", "One<!--> two<!---> three", "One two three"},
		"for readers without scripts": {"Content-Type: text/html", "<noscript>Seen</noscript>", "Seen"},
		"no height but overflowing":   {"Content-Type: text/html", `<div style="max-height:0">Seen</div><div style="max-height:0;overflow:hidden">Unseen</div>`, "Seen"},
		"a later style wins":          {"Content-Type: text/html", `<div style="display:none;display:block">Seen</div>`, "Seen"},
		"a long value saying hidden":  {"Content-Type: text/html", `<div title="a hidden b ` + strings.Repeat("x", maxAttributes) + `">Seen</div>`, "Seen"},
		"the next item":               {"Content-Type: text/html", "<ul><li hidden><a>x<li>Real body</li></ul>", "Real body"},
		"the next paragraph":          {"Content-Type: text/html", "<div><p hidden><a>x<p>Real body</div>", "Real body"},
		"nothing to read":             {"Content-Type: text/html", "<div><img src=x></div><script>unclosed", ""},
		"a file and no words":         {"Content-Type: application/pdf", "%PDF-1.4", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got, cut := wordsOf(t, c.contentType, c.body); got != c.want || cut {
				t.Errorf("words = %q, cut %v, want %q", got, cut, c.want)
			}
		})
	}
}

func TestLongHeldTextIsCutAndSaysSo(t *testing.T) {
	long := strings.Repeat("é", maxHeldText+1)
	if got, cut := wordsOf(t, "Content-Type: text/plain; charset=utf-8", long); got != strings.Repeat("é", maxHeldText) || !cut {
		t.Errorf("%d bytes, cut %v", len(got), cut)
	}
	// Words past what is read of the markup are not known to be there, so it says it was cut.
	if got, cut := wordsOf(t, "Content-Type: text/html", "<p>Start</p><!--"+strings.Repeat("x\r\n", maxTextSource/3)+"--><p>End</p>"); got != "Start" || !cut {
		t.Errorf("%q, cut %v", got, cut)
	}
}

func TestWordsNestedTooDeepAreSaidToBeLeftOut(t *testing.T) {
	forwards, parts := "Content-Type: text/plain\r\n\r\nDeep", "Content-Type: text/plain\r\n\r\nDeep"
	for range maxForwardDepth + 1 {
		forwards = "Content-Type: message/rfc822\r\n\r\n" + forwards
	}
	for i := range maxNesting + 1 {
		parts = fmt.Sprintf("Content-Type: multipart/mixed; boundary=b%d\r\n\r\n--b%[1]d\r\n%s\r\n--b%[1]d--", i, parts)
	}
	for name, raw := range map[string]string{"forwards": forwards, "multiparts": parts} {
		contentType, body, _ := strings.Cut(raw, "\r\n\r\n")
		if got, cut := wordsOf(t, contentType, body); got != "" || !cut {
			t.Errorf("%s: %q, cut %v", name, got, cut)
		}
	}
}

func TestAVastTagDoesNotCostManyTimesItsSize(t *testing.T) {
	src := "<div " + strings.Repeat("a ", maxTextSource/2) + ">Body"
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := htmlText(src)
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; got != "Body" || used > maxTextSource {
		t.Errorf("%q, %d bytes allocated", got, used)
	}
}

func TestADroppedHeldMessageHasNoWords(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	held := e.holdAll(msg("robin@example.net", acceptAddr, "w@example.net", netAuth, pdfAtt("a.pdf", "a")))
	if err := e.svc.DropHeld(ctx, held[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	if text, _, err := e.svc.HeldText(ctx, held[0].ID); !errors.Is(err, ErrNotFound) || text != "" {
		t.Errorf("words of a dropped message = %q, %v", text, err)
	}
}
