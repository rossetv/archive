package taxonomy_test

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestUndoOfAChangeWhoseSidesWereMergedStillChangesTheDocument(t *testing.T) {
	for name, c := range map[string]struct {
		edit       api.PatchRequest
		kind       string
		from, into int64
		row, want  string
	}{
		"sender": {api.PatchRequest{Sender: &api.SetRef{ID: 2}}, taxonomy.Sender, 1, 2,
			"sender changed from Acme to Zed", "Acme/bills"},
		"tag": {api.PatchRequest{AddTags: []api.SetRef{{ID: 2}}, RemoveTags: []int64{1}}, taxonomy.Tag, 1, 2,
			"Added tag tax, Removed tag bills", "Acme/bills"},
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			id := edit(t, d, c.edit)
			if err := s.Merge(ctx, editor, c.kind, c.from, c.into); err != nil {
				t.Fatal(err)
			}
			doc, err := store.New(d).Get(ctx, editor, 1)
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range doc.History {
				if h.ID == id && h.What != c.row {
					t.Errorf("row reads %q want %q", h.What, c.row)
				}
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
