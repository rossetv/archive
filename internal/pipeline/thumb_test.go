package pipeline

import (
	"testing"
)

func TestFilingMakesThePictureOfTheFirstPage(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	f, err := e.p.Files.OpenDerived(e.str(t, `SELECT sha256 FROM documents WHERE id = ?`, id), "thumb")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() == 0 {
		t.Errorf("picture: %v, %v", st, err)
	}
}
