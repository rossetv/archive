package attrchange_test

import (
	"testing"

	"github.com/rossetv/archive/internal/attributes"
)

func TestAFillCountsOnlyTheDocumentsThePersonSees(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	w.exec(`UPDATE documents SET collection_id = 2 WHERE id = 2`)

	n, err := w.s.Fill(ctx, limited, club)

	if err != nil || n != 1 {
		t.Errorf("told %d (%v), want 1", n, err)
	}
	w.want(`SELECT document_id FROM attribute_fills ORDER BY 1`, "1; 2")
}
