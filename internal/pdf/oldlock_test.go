package pdf

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/rossetv/archive/internal/pdf/pdftest"
)

func TestAnUnlockedCopyHoldsNothingOfTheOldLock(t *testing.T) {
	t.Parallel()
	e := newEngine(t, time.Minute)
	lock := regexp.MustCompile(`/Standard|/StdCF|/O ?[<(]|/U ?[<(]|/OE|/UE|/Perms`)
	for _, c := range []struct {
		layout pdftest.Layout
		cipher pdftest.Cipher
	}{
		{pdftest.Table, pdftest.RC4Short},
		{pdftest.Table, pdftest.RC4},
		{pdftest.Table, pdftest.AES128},
		{pdftest.Table, pdftest.AES256},
		{pdftest.TableInline, pdftest.AES256},
		{pdftest.Streams, pdftest.AES256},
		{pdftest.StreamsInline, pdftest.AES256},
	} {
		locked := pdftest.LockAs(c.layout, c.cipher, "heron", paper("Water bill", pixels))
		if !lock.Match(locked) {
			t.Fatalf("%+v: the locked file has no lock to look for", c)
		}
		copied, _, err := unlock(t, e, locked, "heron")
		if err != nil {
			t.Errorf("%+v: %v", c, err)
			continue
		}
		if left := lock.FindAll(copied, -1); left != nil {
			t.Errorf("%+v: the copy holds %q", c, left)
		}
		if !SameLooks(looks(t, e, locked, "heron"), looks(t, e, copied, "")) {
			t.Errorf("%+v: the copy shows something else", c)
		}
	}
}

// oldLock is a lock's dictionary as pdfium writes it, with brackets in a string.
const oldLock = `<</CF<</StdCF<</CFM/AESV2>>>>/Filter/Standard/O(a\)>>\\)/P -4/R 4/U<00ff>/V 4>>`

func asSaved(objs ...string) string {
	s := "%PDF-1.7\r\n%\xa1\xb3\xc5\xd7\r\n"
	for i, o := range objs {
		s += fmt.Sprintf("%d 0 obj\r\n%s\r\nendobj\r\n", i+1, o)
	}
	return s + "xref\r\n0 1\r\n0000000000 65535 f\r\ntrailer\r\n<</Size 1>>\r\nstartxref\r\n9\r\n%%EOF\r\n"
}

func streamAsSaved(dict, data string) string {
	return fmt.Sprintf("<<%s/Length %d>>stream\r\n%s\r\nendstream", dict, len(data), data)
}

func TestClearLockChangesTheOldLockAlone(t *testing.T) {
	t.Parallel()
	blank := "null" + strings.Repeat(" ", len(oldLock)-4)
	objs := func(lock string) []string {
		return []string{
			streamAsSaved("/Type/EmbeddedFile", asSaved("7", oldLock)+"\r\nendstream\r\nendobj\r\n9 0 obj\r\n"+oldLock+"\r\nendobj\r\n"),
			`<</Contents(\r\nendobj\r\n9 0 obj\r\n` + strings.NewReplacer("(", `\(`, ")", `\)`, `\`, `\\`).Replace(oldLock) + `)/Type/Annot>>`,
			"<</Kept" + oldLock + "/Type/Annot>>",
			"[/Filter/Standard/O(a)/P -4/R 4/U(b)/V 4]",
			"<</Filter/Adobe.PPKLite/O(a)/P -4/R 4/U(b)/V 4>>",
			streamAsSaved("/Filter/Standard/O(a)/P -4/R 4/U(b)/V 4", ""),
			streamAsSaved("/Encrypt"+oldLock+"/Type/XObject", "x"),
			lock,
			streamAsSaved("/DecodeParms<</Columns 5>>/Encrypt"+lock+"/Type/XRef", "\x01\x02"),
			"[ 1 0 R  true(" + strings.Repeat("x", maxHeld) + ")]",
			lock,
		}
	}
	var got bytes.Buffer
	odd, err := clearLock(&got, iotest.OneByteReader(strings.NewReader(asSaved(objs(oldLock)...))))
	if odd || err != nil {
		t.Fatalf("odd %v, %v", odd, err)
	}
	if got.String() != asSaved(objs(blank)...) {
		t.Errorf("the copy is not the same but for the lock:\n%.3000q", got.String())
	}
}

func TestACopyNotWrittenAsExpectedGoesThroughAsItIs(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]string{
		"a length elsewhere": asSaved("<</Length 2 0 R >>stream\r\nx\r\nendstream", oldLock),
		"a wrong length":     asSaved("<</Length 1>>stream\r\nxyz\r\nendstream", oldLock),
		"another generation": strings.Replace(asSaved("7", oldLock), "1 0 obj", "1 3 obj", 1),
		"a bracket too many": asSaved("<<>>>>", oldLock),
		"no PDF":             "plain words",
	} {
		var got bytes.Buffer
		odd, err := clearLock(&got, strings.NewReader(in))
		if !odd || err != nil || got.String() != in {
			t.Errorf("%s: odd %v, %v, %q", name, odd, err, got.String())
		}
	}
}
