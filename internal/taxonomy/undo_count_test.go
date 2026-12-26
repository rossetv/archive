package taxonomy_test

import (
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestUndoingARemovalCountsOnlyTheDocumentsItsReaderSees(t *testing.T) {
	type counts struct{ restored, skipped int }
	for p, want := range map[*authz.Principal]counts{&admin: {1, 0}, &trashManager: {1, 2}} {
		s, d := setup(t)
		run(t, d, `INSERT INTO documents (id, collection_id, owner_id, title, sender_id, sha256, source, created_at, updated_at, trashed_at)
			SELECT 5, collection_id, owner_id, 'Older', sender_id, sha256, source, 1, 1, 5 FROM documents WHERE id = 3`)
		batch := remove(t, s, taxonomy.Sender, 1)
		// Of the two in the Trash, one is given another sender and one is purged.
		run(t, d, `UPDATE documents SET sender_id = 2 WHERE id = 3; DELETE FROM documents WHERE id = 5;
			UPDATE documents SET trashed_at = 5 WHERE id = 2;
			UPDATE documents SET sender_id = NULL WHERE id = 2`)
		got := undo(t, s, *p, batch)
		if p == &trashManager {
			want.restored = 2
		}
		counted(t, got, want.restored, want.skipped, 0)
		if p == &admin && got.Change.Documents != 0 {
			t.Errorf("told the change was to %d documents", got.Change.Documents)
		}
		var back int
		if err := d.R.QueryRow(`SELECT COUNT(*) FROM documents WHERE sender_id = 1`).Scan(&back); err != nil || back != 2 {
			t.Errorf("user %d: %d documents have the sender again (%v), want 2", p.UserID, back, err)
		}
	}
}

func TestUndoingARenameCountsOnlyTheDocumentsItsReaderSees(t *testing.T) {
	for p, want := range map[*authz.Principal]int{&admin: 2, &trashManager: 3} {
		s, _ := setup(t)
		batch := rename(t, s, taxonomy.Sender, 1, "Umbrella")
		counted(t, undo(t, s, *p, batch), want, 0, 0)
	}
}

func TestUndoingCountsNoTrashedDocumentAsOutOfReachForThoseWithoutTheTrash(t *testing.T) {
	seeing := limited
	seeing.Perms |= authz.Trash
	// Of the sender's documents, 1 and 2 are theirs to see; 3, in the Trash,
	// and 4 are somebody else's in a collection they have not got.
	for p, want := range map[*authz.Principal]int{&limited: 1, &seeing: 2} {
		s, d := setup(t)
		run(t, d, `UPDATE documents SET sender_id = 1 WHERE id = 4`)
		batch := remove(t, s, taxonomy.Sender, 1)
		counted(t, undo(t, s, *p, batch), 2, 0, want)
	}
}
