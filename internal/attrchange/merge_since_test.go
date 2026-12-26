package attrchange_test

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
)

func TestTheUndoOfAMergeLeavesAMarkPutThereSince(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	w.doc(4)
	w.doc(5)
	for _, doc := range []int64{1, 2, 4, 5} {
		w.set(doc, club, one("Chess"))
	}
	w.exec(`DELETE FROM document_by_hand WHERE document_id = 4`)
	batch := w.merge(club, "tag")
	// One is edited by hand, one is confirmed as it is, and one edit is undone.
	w.edit(1, api.PatchRequest{AddTags: named("bills")})
	w.exec(`UPDATE documents SET set_by_person = set_by_person | 16 WHERE id = 4`)
	w.edit(5, api.PatchRequest{AddTags: named("bills")})
	var entry int64
	if err := w.d.R.QueryRowContext(ctx, `SELECT MAX(id) FROM history WHERE document_id = 5`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.Undo(ctx, admin, entry); err != nil {
		t.Fatal(err)
	}

	w.undo(batch)

	w.want(`SELECT id, set_by_person & 16 <> 0 FROM documents WHERE id <> 3 ORDER BY id`, "1|1; 2|0; 4|1; 5|0")
}
