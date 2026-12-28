package attrchange_test

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
)

func TestAMergePutsADocumentOnTheAccountThatHasItsPrintedID(t *testing.T) {
	w := newWorld(t)
	w.on("account")
	policy := w.add("Policy", attributes.ID)
	for doc := int64(4); doc <= 7; doc++ {
		w.doc(doc)
	}
	w.set(4, "account", id("1234 5678"))
	w.set(5, "account", id("AE-20417"))
	w.set(1, policy, api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}})
	w.set(2, policy, id("AE-20417"))
	w.set(6, policy, id("1234 5678"))
	w.set(7, policy, id("AE-20417"))
	w.exec(`UPDATE document_values SET printed = '' WHERE document_id = 7`)
	before := w.held()

	batch := w.merge(policy, "account")

	// Without a printed ID a document goes with the account as a whole.
	w.want(`SELECT u.document_id, i.shown FROM document_values u JOIN attribute_ids i ON i.value_id = u.value_id
		JOIN attributes a ON a.id = u.attribute_id WHERE a.key = 'account' AND u.document_id IN (2, 6, 7) ORDER BY 1`,
		"2|AE-20417; 6|1234 5678; 7|1234 5678")
	w.undo(batch)
	if got := w.held(); got != before {
		t.Errorf("after the undo\n%s\nwant\n%s", got, before)
	}
}
