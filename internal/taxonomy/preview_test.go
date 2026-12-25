package taxonomy_test

import (
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestAPreviewCountsNoDocumentInATrashItsReaderCannotSee(t *testing.T) {
	s, _ := setup(t)
	// Sender 1 is on two live documents and one in the Trash.
	for p, want := range map[*authz.Principal]int{&admin: 2, &trashManager: 3} {
		removal, err := s.Preview(ctx, *p, taxonomy.Sender, 1, 0)
		if err != nil || removal.Documents != want {
			t.Errorf("delete by user %d: %d %v, want %d", p.UserID, removal.Documents, err, want)
		}
		renamed, _, err := s.PreviewRename(ctx, *p, taxonomy.Sender, 1, "Zed")
		if err != nil || renamed.Documents != want {
			t.Errorf("rename by user %d: %d %v, want %d", p.UserID, renamed.Documents, err, want)
		}
	}
}
