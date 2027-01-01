package attrchange_test

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// club files a document under a club, renames that club and deletes the
// attribute, and returns what an undo of all three in one go needs. With
// replaced, a second filing makes the first one's undo refused.
func (w *world) club(replaced bool) (deleted, renamed string, filed int64, key string) {
	w.t.Helper()
	key = w.add("Club", attributes.One)
	w.set(1, key, one("Rovers"))
	if err := w.d.R.QueryRowContext(ctx, `SELECT MAX(id) FROM history`).Scan(&filed); err != nil {
		w.t.Fatal(err)
	}
	if replaced {
		w.set(1, key, one("Athletic"))
	}
	var value int64
	if err := w.d.R.QueryRowContext(ctx, `SELECT MAX(id) FROM attribute_values`).Scan(&value); err != nil {
		w.t.Fatal(err)
	}
	lists := &taxonomy.Service{DB: w.d}
	if _, _, err := lists.Rename(ctx, admin, key, value, "Rangers"); err != nil {
		w.t.Fatal(err)
	}
	renamed = w.rows(`SELECT batch FROM value_changes ORDER BY id DESC LIMIT 1`)
	w.delete(key)
	return w.last(), renamed, filed, key
}

func (w *world) undoAllThree(deleted, renamed string, filed int64) error {
	lists := &taxonomy.Service{DB: w.d}
	return w.d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := w.s.UndoIn(ctx, tx, admin, deleted, false); err != nil {
			return err
		}
		if _, err := lists.UndoIn(ctx, tx, admin, renamed); err != nil {
			return err
		}
		_, err := w.store.UndoIn(ctx, tx, admin, filed)
		return err
	})
}

const clubState = `SELECT a.deleted_at IS NULL,
	(SELECT group_concat(name) FROM attribute_values WHERE attribute_id = a.id),
	(SELECT COUNT(*) FROM document_values WHERE attribute_id = a.id),
	(SELECT COUNT(*) FROM attribute_changes), (SELECT COUNT(*) FROM value_changes WHERE undone_at IS NOT NULL),
	(SELECT COUNT(*) FROM history WHERE undone_at IS NOT NULL) FROM attributes a WHERE a.key = `

func TestUndosOfThreeKindsGoTogetherInOneTransaction(t *testing.T) {
	w := newWorld(t)
	deleted, renamed, filed, key := w.club(false)
	if err := w.undoAllThree(deleted, renamed, filed); err != nil {
		t.Fatal(err)
	}
	w.want(clubState+`'`+key+`'`, "1|Rovers|0|3|1|1")
}

func TestOneRefusedUndoOfAGroupLeavesNothingWritten(t *testing.T) {
	w := newWorld(t)
	deleted, renamed, filed, key := w.club(true)
	before := w.rows(clubState+`'`+key+`'`) + w.held()
	err := w.undoAllThree(deleted, renamed, filed)
	if !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("got %v, want the last one refused", err)
	}
	if after := w.rows(clubState+`'`+key+`'`) + w.held(); after != before {
		t.Errorf("got %s\nwant %s", after, before)
	}
}

func (w *world) undoSaves(batches ...string) (n int, err error) {
	w.t.Helper()
	err = w.d.Write(ctx, func(tx *sql.Tx) (err error) {
		n, err = w.s.UndoEditsIn(ctx, tx, admin, batches)
		return err
	})
	return n, err
}

// save edits the attribute and returns the batch.
func (w *world) save(key string, p attrchange.Patch) string {
	w.t.Helper()
	w.patch(key, p)
	return w.last()
}

func TestTwentyEightSavesOfARuleAreUndoneAsOne(t *testing.T) {
	w := newWorld(t)
	key := w.add("Hue", attributes.Text)
	var saves []string
	for i := range 28 {
		saves = append(saves, w.save(key, attrchange.Patch{Rule: ptr(fmt.Sprintf("Rule %d.", i))}))
	}
	n, err := w.undoSaves(saves...)
	if err != nil || n != 28 {
		t.Fatalf("got %d, %v", n, err)
	}
	w.want(`SELECT rule FROM attributes WHERE key = '`+key+`'`, "The hue.")
	w.want(`SELECT COUNT(*), COUNT(undone_at), SUM(action = 'undo') FROM attribute_changes`, "30|28|1")
}

func TestSavesAreUndoneSettingBySettingAndTheOthersAreLeftAlone(t *testing.T) {
	w := newWorld(t)
	key := w.add("Hue", attributes.Text)
	w.on("sender")
	w.exec(`UPDATE attributes SET on_rows = 0`)
	w.exec(`UPDATE attributes SET on_rows = 1 WHERE key = 'sender'`)
	saves := []string{
		w.save(key, attrchange.Patch{Rule: ptr("A colour.")}),
		w.save(key, attrchange.Patch{Name: ptr("Tone"), OnRows: ptr(true)}),
		w.save(key, attrchange.Patch{Rule: ptr("A shade.")}),
		w.save(key, attrchange.Patch{OnRows: ptr(false)}),
		w.save(key, attrchange.Patch{Name: ptr("Tint")}),
	}
	other := w.save(key, attrchange.Patch{Unsure: ptr(attributes.AskMe)})
	n, err := w.undoSaves(saves...)
	if err != nil || n != 5 {
		t.Fatalf("got %d, %v", n, err)
	}
	w.want(`SELECT name, rule, unsure FROM attributes WHERE key = '`+key+`'`, "Hue|The hue.|ask")
	w.want(`SELECT key FROM attributes WHERE on_rows = 1`, "sender")
	w.want(`SELECT undone_at IS NULL FROM attribute_changes WHERE batch = '`+other+`'`, "1")
}

func TestSavesWithALaterOneOfTheSameSettingNotAmongThemAreRefused(t *testing.T) {
	w := newWorld(t)
	key := w.add("Hue", attributes.Text)
	first := w.save(key, attrchange.Patch{Rule: ptr("A colour.")})
	second := w.save(key, attrchange.Patch{Rule: ptr("A shade.")})
	w.save(key, attrchange.Patch{Rule: ptr("A tint.")})
	_, err := w.undoSaves(first, second)
	if said := refused(t, err); said != "Undo the later change to “Hue” first." {
		t.Errorf("said %q", said)
	}
	w.want(`SELECT rule, (SELECT COUNT(undone_at) FROM attribute_changes) FROM attributes WHERE key = '`+key+`'`, "A tint.|0")
}

func TestOnlyTheOldestNameOfSeveralSavesHasToBeFree(t *testing.T) {
	w := newWorld(t)
	key := w.add("Hue", attributes.Text)
	saves := []string{
		w.save(key, attrchange.Patch{Name: ptr("Tone")}),
		w.save(key, attrchange.Patch{Name: ptr("Tint")}),
	}
	w.add("Tone", attributes.Text)
	if n, err := w.undoSaves(saves...); err != nil || n != 2 {
		t.Fatalf("got %d, %v", n, err)
	}
	w.want(`SELECT name FROM attributes WHERE key = '`+key+`'`, "Hue")
}

func TestSavesWhoseOldestNameIsTakenAreRefused(t *testing.T) {
	w := newWorld(t)
	key := w.add("Hue", attributes.Text)
	saves := []string{
		w.save(key, attrchange.Patch{Name: ptr("Tone")}),
		w.save(key, attrchange.Patch{Name: ptr("Tint")}),
	}
	w.add("Hue", attributes.Text)
	_, err := w.undoSaves(saves...)
	if said := refused(t, err); said != "Another attribute is called “Hue” now. Rename it first." {
		t.Errorf("said %q", said)
	}
	w.want(`SELECT name FROM attributes WHERE key = '`+key+`'`, "Tint")
}

func TestWhereAnAttributeWasUsedIsKeptWhenItIsUsedEverywhere(t *testing.T) {
	w := newWorld(t)
	key := w.add("Hue", attributes.Text)
	w.patch(key, attrchange.Patch{Everywhere: ptr(false), Collections: &[]int64{2}})
	w.patch(key, attrchange.Patch{Everywhere: ptr(true)})
	w.want(`SELECT old ->> 'collections', new ->> 'collections' FROM attribute_changes ORDER BY id DESC LIMIT 1`, "[2]|[2]")
}
