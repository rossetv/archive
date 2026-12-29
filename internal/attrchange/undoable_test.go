package attrchange_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
)

func (w *world) undoable(batches ...string) map[string]string {
	w.t.Helper()
	got, err := w.s.Undoable(ctx, w.d.R, batches)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

func TestUndoableSaysWhyWithoutUndoingAnything(t *testing.T) {
	w := newWorld(t)
	key := w.add("Hue", attributes.Text)
	added := w.last()
	w.patch(key, attrchange.Patch{Rule: ptr("A colour.")})
	edited := w.last()
	w.patch(key, on(false))
	off := w.last()
	w.undo(off)

	want := map[string]string{added: "Changed again later", edited: "", off: "Can't be undone", "nothing": "Can't be undone"}
	if got := w.undoable(added, edited, off, "nothing"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	w.want(`SELECT rule, enabled FROM attributes WHERE key = '`+key+`'`, "A colour.|1")
	w.clock = w.clock.Add(31 * 24 * time.Hour)
	if got := w.undoable(edited)[edited]; got != "Older than 30 days" {
		t.Errorf("after a month: %q", got)
	}
}

func TestSavesThatAreUndoneTogetherDoNotWaitForEachOther(t *testing.T) {
	w := newWorld(t)
	key := w.add("Hue", attributes.Text)
	added := w.last()
	w.patch(key, attrchange.Patch{Rule: ptr("A colour.")})
	first := w.last()
	w.patch(key, attrchange.Patch{Rule: ptr("A shade.")})
	second := w.last()

	got, err := w.s.UndoableTogether(ctx, w.d.R, []string{added, first, second})
	if want := (map[string]string{added: "", first: "", second: ""}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("all three: %v %v", got, err)
	}
	got, err = w.s.UndoableTogether(ctx, w.d.R, []string{added, first})
	if want := (map[string]string{added: "Changed again later", first: "Changed again later"}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("without the newest: %v %v", got, err)
	}
}
