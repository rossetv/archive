package taxonomy_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/authz"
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

// trashManager is admin who may also see the Trash.
var trashManager = authz.Principal{UserID: 2, Perms: admin.Perms | authz.Trash, AllCollections: true}

func TestValuesTellNoOtherNameOfATrashedDocumentToThoseWithoutTheTrash(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'Umbrella');
		INSERT INTO document_tags VALUES (3, 3)`)
	merge(t, s, taxonomy.Tag, 3, 1)
	for p, want := range map[*authz.Principal][]string{&trashManager: {"Umbrella"}, &admin: nil} {
		got, err := s.Values(ctx, *p, taxonomy.Tag, "bills", 0)
		if err != nil || len(got) != 1 || !slices.Equal(got[0].Also, want) {
			t.Errorf("%+v %v, want also %v", got, err, want)
		}
	}
}
