package attrchange_test

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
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

// The household's AI key pays for each document, so the number asked about is the one the fill takes.
func TestTheDocumentsAFillWouldReadAreCountedAsItChoosesThem(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	for id := 4; id <= 8; id++ {
		w.doc(int64(id))
	}
	w.set(4, club, one("Rowing"))
	w.set(5, club, one("Rowing"))
	w.set(5, club, api.AttributeChange{Ref: &api.SetRef{}})
	w.exec(`UPDATE documents SET status = 'processing' WHERE id = 6`)
	w.exec(`UPDATE documents SET collection_id = 2 WHERE id = 7`)
	w.patch(club, attrchange.Patch{Everywhere: ptr(false), Collections: &[]int64{1}})

	n, err := w.s.Waiting(ctx, admin, club)

	// Documents 1, 2 and 8: the rest are in Trash, filled, emptied by hand, still being read or elsewhere.
	if err != nil || n != 3 {
		t.Errorf("counted %d (%v), want 3", n, err)
	}
	w.want(`SELECT COUNT(*) FROM attribute_fills`, "0")
	if filled, err := w.s.Fill(ctx, admin, club); err != nil || filled != n {
		t.Errorf("filled %d (%v), want %d", filled, err, n)
	}
}
