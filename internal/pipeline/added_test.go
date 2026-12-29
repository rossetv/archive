package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
)

// withNote is data with a note typed onto its first page.
func withNote(data []byte, text string) []byte {
	ap := "BT /F1 8 Tf 2 5 Td (" + text + ") Tj ET"
	// Objects the file's table does not list are still found: it no longer
	// matches the file once the note is in, so the engine makes its own.
	obj := fmt.Sprintf("90 0 obj\n<< /Type /XObject /Subtype /Form /BBox [0 0 600 20] /Resources << /Font << /F1 3 0 R >> >> /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(ap), ap)
	data = bytes.Replace(data, []byte("1 0 obj"), []byte(obj+"1 0 obj"), 1)
	annot := fmt.Sprintf("/Annots [<< /Type /Annot /Subtype /FreeText /Rect [10 100 610 120] /Contents (%s) /AP << /N 90 0 R >> >>]", text)
	return bytes.Replace(data, []byte("/MediaBox [0 0 612 792]"), []byte("/MediaBox [0 0 612 792] "+annot), 1)
}

var typedNote = strings.TrimSpace(strings.Repeat("Paid from the household account. ", 12))

func TestAPageSomebodyWroteOnIsReadFromItsPicture(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		data   []byte
		origin string
	}{
		"a scan with typed notes": {mixedPDF(scanPage), "Scanned"},
		"a typed letter with one": {pdfOf(billText), "Digital-born"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			e.on(t, "origin")
			id := e.upload(t, "letter.pdf", withNote(c.data, typedNote))
			e.status(t, id, "ready")
			if n := e.ocrImages(); n != 1 {
				t.Errorf("%d pages read from their picture, want 1", n)
			}
			if got := e.origin(t, id); got != c.origin {
				t.Errorf("origin %q, want %q", got, c.origin)
			}
			// As judged for a paper already filed, when Origin is turned on.
			d, ok, err := e.p.load(context.Background(), id)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if digital, _, err := e.p.digital(context.Background(), d); err != nil || digital != (c.origin == "Digital-born") {
				t.Errorf("looked at again: digital %v, %v", digital, err)
			}
		})
	}
}

func TestWithoutAKeyAPageSomebodyWroteOnKeepsItsTextAndIsReadLater(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	e.set.OnChange = e.p.SettingsChanged
	e.noKey.Store(true)
	id := e.upload(t, "letter.pdf", withNote(mixedPDF(scanPage), typedNote))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT text FROM pages WHERE document_id = ? AND page = 1`, id); !strings.Contains(got, "household account") {
		t.Errorf("text %q, want the note", got)
	}
	e.noKey.Store(false)
	e.tested(t)
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 1 {
		t.Errorf("%d pages read once the key was set, want 1", n)
	}
}
