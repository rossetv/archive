package taxonomy_test

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// edit changes document 1 and returns the id of the history entry it made.
func edit(t *testing.T, d *db.DB, r api.PatchRequest) int64 {
	t.Helper()
	if _, err := store.New(d).Edit(ctx, editor, 1, r); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// values returns "sender/tag,tag" of document 1.
func values(t *testing.T, d *db.DB) string {
	t.Helper()
	var s string
	if err := d.R.QueryRow(`SELECT COALESCE((SELECT name FROM senders WHERE id = sender_id), '') || '/' ||
		COALESCE((SELECT GROUP_CONCAT(name) FROM (SELECT t.name FROM document_tags dt JOIN tags t ON t.id = dt.tag_id WHERE dt.document_id = d.id ORDER BY t.name)), '')
		FROM documents d WHERE id = 1`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestUndoAfterRenameOrMergeKeepsTheNewName(t *testing.T) {
	addPaid := api.PatchRequest{AddTags: []api.SetRef{{Name: "paid"}}}
	toZed := api.PatchRequest{Sender: &api.SetRef{ID: 2}}
	for name, c := range map[string]struct {
		edit   api.PatchRequest
		change func(*taxonomy.Service) error
		want   string
	}{
		"tag renamed": {addPaid, func(s *taxonomy.Service) error {
			_, _, err := s.Rename(ctx, editor, taxonomy.Tag, 1, "utilities")
			return err
		}, "Acme/utilities"},
		"sender renamed": {toZed, func(s *taxonomy.Service) error {
			_, _, err := s.Rename(ctx, editor, taxonomy.Sender, 1, "Acme Ltd")
			return err
		}, "Acme Ltd/bills"},
		"sender merged": {toZed, func(s *taxonomy.Service) error {
			return s.Merge(ctx, editor, taxonomy.Sender, 1, 3)
		}, "Unused/bills"},
		"sender renamed onto another": {toZed, func(s *taxonomy.Service) error {
			_, _, err := s.Rename(ctx, editor, taxonomy.Sender, 1, "unused")
			return err
		}, "Unused/bills"},
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			id := edit(t, d, c.edit)
			if err := c.change(s); err != nil {
				t.Fatal(err)
			}
			if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
				t.Fatal(err)
			}
			if got := values(t, d); got != c.want {
				t.Errorf("got %q want %q", got, c.want)
			}
		})
	}
}

func TestUndoingAHandEditAfterAListChangeLeavesNoPersonMark(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*taxonomy.Service) error
		edit   api.PatchRequest
		bit    classify.Field
	}{
		"sender deleted": {func(s *taxonomy.Service) error {
			return s.Delete(ctx, editor, taxonomy.Sender, 1)
		}, api.PatchRequest{Sender: &api.SetRef{ID: 2}}, classify.FieldSender},
		"tag deleted, another of its entry merged": {func(s *taxonomy.Service) error {
			if err := s.Delete(ctx, editor, taxonomy.Tag, 1); err != nil {
				return err
			}
			return s.Merge(ctx, editor, taxonomy.Tag, 2, 3)
		}, api.PatchRequest{AddTags: []api.SetRef{{Name: "new"}}}, classify.FieldTags},
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			if _, err := d.W.Exec(`INSERT INTO tags (id, name) VALUES (3, 'paid'); INSERT INTO document_tags VALUES (1, 2)`); err != nil {
				t.Fatal(err)
			}
			if err := c.change(s); err != nil {
				t.Fatal(err)
			}
			if _, err := store.New(d).Undo(ctx, editor, edit(t, d, c.edit)); err != nil {
				t.Fatal(err)
			}
			var bits int64
			if err := d.R.QueryRow(`SELECT set_by_person FROM documents WHERE id = 1`).Scan(&bits); err != nil {
				t.Fatal(err)
			}
			if classify.Field(bits)&c.bit != 0 {
				t.Errorf("still marked as set by a person")
			}
		})
	}
}

func TestUndoingAListDeleteOnADocumentKeepsThePersonMark(t *testing.T) {
	for kind, bit := range map[string]classify.Field{taxonomy.Sender: classify.FieldSender, taxonomy.Tag: classify.FieldTags} {
		t.Run(kind, func(t *testing.T) {
			s, d := setup(t)
			// Marked with no history entry, as an upload can leave it.
			if _, err := d.W.Exec(`UPDATE documents SET set_by_person = ? WHERE id = 1`, int64(bit)); err != nil {
				t.Fatal(err)
			}
			if err := s.Delete(ctx, editor, kind, 1); err != nil {
				t.Fatal(err)
			}
			var id, bits int64
			if err := d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = 1`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if _, err := store.New(d).Undo(ctx, editor, id); err != nil {
				t.Fatal(err)
			}
			if err := d.R.QueryRow(`SELECT set_by_person FROM documents WHERE id = 1`).Scan(&bits); err != nil {
				t.Fatal(err)
			}
			if classify.Field(bits)&bit == 0 {
				t.Errorf("no longer marked as set by a person")
			}
		})
	}
}
