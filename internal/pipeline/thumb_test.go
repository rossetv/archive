package pipeline

import (
	"testing"

	"github.com/rossetv/archive/internal/pdf"
)

func TestFilingMakesThePictureOfTheFirstPage(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	sha := e.str(t, `SELECT sha256 FROM documents WHERE id = ?`, id)
	for _, variant := range []string{pdf.ThumbVariant, pdf.SmallThumbVariant} {
		f, err := e.p.Files.OpenDerived(sha, variant)
		if err != nil {
			t.Fatal(err)
		}
		if st, err := f.Stat(); err != nil || st.Size() == 0 {
			t.Errorf("%s: %v, %v", variant, st, err)
		}
		_ = f.Close()
	}
}
