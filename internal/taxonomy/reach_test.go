package taxonomy_test

import (
	"errors"
	"testing"

	"github.com/rossetv/archive/internal/taxonomy"
)

func TestARenameTakesNoOtherNameFromAHiddenValue(t *testing.T) {
	s, _ := setup(t)
	if err := s.AddName(ctx, admin, taxonomy.Tag, 1, "invoices"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PreviewRename(ctx, limited, taxonomy.Tag, 2, "Invoices"); !errors.Is(err, taxonomy.ErrNameUnusable) {
		t.Errorf("preview: %v", err)
	}
	if _, _, err := s.Rename(ctx, limited, taxonomy.Tag, 2, "Invoices"); !errors.Is(err, taxonomy.ErrNameUnusable) {
		t.Errorf("rename: %v", err)
	}
	wantAlso(t, s, taxonomy.Tag, map[string][]string{"bills": {"invoices"}})
}
