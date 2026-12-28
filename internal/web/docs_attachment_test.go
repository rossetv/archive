package web

import (
	"mime"
	"strings"
	"testing"
)

// Some browsers decode these inside a plain filename, so the name has to go encoded as well.
func TestADownloadNameThatLooksEncodedIsSentAsItIs(t *testing.T) {
	for _, name := range []string{"50%20off.pdf", "=?utf-8?q?bill?=.pdf", "100% Ünï; a+b.pdf"} {
		disp := docsAttachment(name)
		if !strings.Contains(disp, "filename*=utf-8''") || strings.Contains(disp, "=?") {
			t.Errorf("%q: %s", name, disp)
		}
		// The parser prefers filename*, as browsers do.
		if _, params, err := mime.ParseMediaType(disp); err != nil || params["filename"] != name {
			t.Errorf("%q: read back %q (%v) from %s", name, params["filename"], err, disp)
		}
	}
}
