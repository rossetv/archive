package taxonomy_test

import (
	"reflect"
	"testing"

	"github.com/rossetv/archive/internal/taxonomy"
)

func TestUndoableSaysWhyWithoutUndoingAnything(t *testing.T) {
	s, d := setup(t)
	first := rename(t, s, taxonomy.Tag, 1, "invoices")
	second := rename(t, s, taxonomy.Tag, 1, "receipts")
	other := rename(t, s, taxonomy.Sender, 2, "Zenith")
	before := docs(t, d)

	got, err := s.Undoable(ctx, d.R, []string{first, second, other, "nothing"})
	want := map[string]string{first: "Changed again later", second: "", other: "", "nothing": "Can't be undone"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
	got, err = s.UndoableTogether(ctx, d.R, []string{first, second})
	if want = (map[string]string{first: "", second: ""}); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("together: %v, %v", got, err)
	}
	if after := docs(t, d); after != before {
		t.Errorf("something was written: %s", after)
	}
	undo(t, s, admin, other)
	if got, err = s.Undoable(ctx, d.R, []string{other}); err != nil || got[other] != "Can't be undone" {
		t.Errorf("undone already: %v, %v", got, err)
	}
}
