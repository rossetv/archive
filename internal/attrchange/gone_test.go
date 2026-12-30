package attrchange_test

import (
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
)

// noa is somebody else who may do all that admin may.
var noa = authz.Principal{UserID: 3, Perms: admin.Perms, AllCollections: true}

// twoScans makes document 1, in the second collection, and document 2, in the
// first, two scans of one paper, and lets Noa in.
func (w *world) twoScans() {
	w.t.Helper()
	w.exec(`INSERT INTO users (id, email, name, created_at) VALUES (3, 'noa@example.com', 'Noa', 1)`)
	w.exec(`INSERT INTO groups (id, name, perms, all_collections) VALUES (101, 'Household', ?, 1)`, int64(auth.EveryPerm))
	w.exec(`INSERT INTO group_members (group_id, user_id) VALUES (101, 1)`)
	w.exec(`UPDATE documents SET collection_id = 2 WHERE id = 1`)
	w.exec(`INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, created_at) VALUES (7, 1, 2, 2, 'open', 1)`)
}

func (w *world) keepNew() api.CopyAnswerResponse {
	w.t.Helper()
	out, err := w.store.AnswerCopy(ctx, admin, 7, "new")
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) deleteNoa() {
	w.t.Helper()
	if err := (&auth.Service{DB: w.d}).DeleteUser(ctx, noa.UserID); err != nil {
		w.t.Fatal(err)
	}
}

func TestADeletedAccountsEditOfAnAttributeSinceClearedIsNoFiling(t *testing.T) {
	w := newWorld(t)
	w.twoScans()
	w.on("number")
	w.exec(`UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'No text to classify' WHERE id = 1`)
	if _, err := w.store.Edit(ctx, noa, 1, api.PatchRequest{Attributes: map[string]api.AttributeChange{"number": text("INV-9")}}); err != nil {
		t.Fatal(err)
	}
	w.deleteNoa()
	w.delete("number")
	w.clock = w.clock.Add(limits.AttributeUndo + time.Second)
	if n, err := w.s.Prune(ctx); err != nil || n != 1 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	w.keepNew()
	w.want(`SELECT collection_id FROM documents WHERE id = 2`, "1")
}

func TestUndoLeavesWhatADeletedAccountMergedWhereTheOldScanWas(t *testing.T) {
	w := newWorld(t)
	w.twoScans()
	from, into := w.add("Policy", attributes.Text), w.add("Contract", attributes.Text)
	w.exec(`INSERT INTO document_details (document_id, attribute_id, text) SELECT 1, id, 'P-1' FROM attributes WHERE key = ?`, from)
	out := w.keepNew()
	if _, err := w.s.Merge(ctx, noa, from, into); err != nil {
		t.Fatal(err)
	}
	w.deleteNoa()
	if _, err := w.store.Undo(ctx, admin, out.Entry); err != nil {
		t.Fatal(err)
	}
	w.want(`SELECT d.collection_id, v.text FROM documents d JOIN document_details v ON v.document_id = d.id WHERE d.id = 2`, "2|P-1")
}
