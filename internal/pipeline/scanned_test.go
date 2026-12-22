package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/pdf"
)

// scanPage marks a page of mixedPDF that holds a picture and no text.
const scanPage = "\x00scan"

// mixedPDF builds a PDF with one page per string: text, a blank page for "",
// or a picture of a scanned sheet for scanPage.
func mixedPDF(pages ...string) []byte {
	imgObj := 4 + 2*len(pages)
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	kids := ""
	for i, t := range pages {
		kids += fmt.Sprintf("%d 0 R ", 4+2*i)
		body := ""
		switch t {
		case "":
		case scanPage:
			body = "q 600 0 0 700 0 0 cm /Im1 Do Q"
		default:
			body = fmt.Sprintf("BT /F1 12 Tf 50 700 Td (%s) Tj ET", t)
		}
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> /XObject << /Im1 %d 0 R >> >> >>", 5+2*i, imgObj),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(body), body))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages))
	objs = append(objs, "<< /Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length 4 >>\nstream\n\x00\xff\xff\x00\nendstream")
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

func TestScannedPagesOfATypedDocumentAreRead(t *testing.T) {
	cases := []struct {
		name  string
		pages []string
		reads int
	}{
		{"typed letter with scanned attachments", []string{billText, billText, scanPage, scanPage}, 2},
		{"mostly typed with some scans", slices.Concat(slices.Repeat([]string{billText}, 6), slices.Repeat([]string{scanPage}, 4)), 4},
		{"one prose page and nine scans", slices.Concat([]string{billText}, slices.Repeat([]string{scanPage}, 9)), 9},
		{"page number alone", []string{billText, billText, "Page 3 of 3"}, 0},
		{"blank page alone", []string{billText, ""}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			id := e.upload(t, "mixed.pdf", mixedPDF(c.pages...))
			e.status(t, id, "ready")
			if n := e.ocrImages(); n != c.reads {
				t.Errorf("%d page images read, want %d", n, c.reads)
			}
		})
	}
}

func TestAFailedScanCheckReadsThePageInsteadOfGivingUp(t *testing.T) {
	e := newEnv(t, 0)
	e.p.hasImage = func(*pdf.Doc, context.Context, int) (bool, error) { return false, errors.New("page object unreadable") }
	id := e.upload(t, "typed.pdf", mixedPDF(billText, ""))
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 1 {
		t.Errorf("%d page images read, want the unchecked blank page read", n)
	}
}

func TestSmallImageOnATypedPageIsNotRead(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "signed.pdf", signedPDF())
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 0 {
		t.Errorf("%d page images read, want none for a signature", n)
	}
}

// signedPDF is a typed page plus a near-empty page that holds a small signature image.
func signedPDF() []byte {
	data := mixedPDF(billText, "Sincerely")
	return bytes.Replace(data, []byte("BT /F1 12 Tf 50 700 Td (Sincerely) Tj ET"), []byte("BT /F1 12 Tf 50 700 Td (Sincerely) Tj ET q 100 0 0 40 50 600 cm /Im1 Do Q"), 1)
}
