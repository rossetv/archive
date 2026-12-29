package web

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/authz"
)

// claudeAdmin makes changes that are all one line, removals among them.
func (e *attrEnv) claudeAdmin() authz.Principal {
	p := claudeFor(e.Alex, e.AlexCol)
	p.AllCollections = true
	return p
}

// valueOf puts a new value of a list attribute on Alex's paper.
func (e *attrEnv) valueOf(t *testing.T, key, name string) (id int64) {
	t.Helper()
	e.ok(t, 200, "PATCH", docPath(e.AlexDoc, ""), fmt.Sprintf(`{"attributes":{%q:{"ref":{"name":%q}}}}`, key, name))
	if err := e.DB.R.QueryRowContext(context.Background(), `SELECT id FROM attribute_values WHERE name = ?`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// undoLine presses the Undo of the newest line as its sheet offers it.
func (e *attrEnv) undoLine(t *testing.T, things int) {
	t.Helper()
	got := e.detail(t, e.Alex, e.lines(t, e.Alex)[0])
	if got.Undo == nil || got.Undo.Can != things || got.Undo.Of != things {
		t.Fatalf("offered: %+v %+v", got.Undo, got.Things)
	}
	if code, said := e.press(e.Alex, got.Undo.At, fmt.Sprintf(`{"can":%d}`, things)); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
}

func (e *attrEnv) named(t *testing.T, key, name string) {
	t.Helper()
	if e.count(t, `SELECT COUNT(*) FROM attributes WHERE key = ? AND name = ? AND deleted_at IS NULL`, key, name) != 1 {
		t.Errorf("%s is not %q", key, name)
	}
}

func TestARenamedValueComesBackWithItsAttributeDeletedInTheSameLine(t *testing.T) {
	e := newAttrEnv(t)
	ctx, claude := context.Background(), e.claudeAdmin()
	key := e.rules(t, "Colour")[0]
	e.ok(t, 200, "POST", "/api/attributes", `{"name":"Club","kind":"one","rule":"The club."}`)
	club := e.count(t, `SELECT id FROM attributes WHERE name = 'Club'`)
	var clubKey string
	if err := e.DB.R.QueryRowContext(ctx, `SELECT key FROM attributes WHERE id = ?`, club).Scan(&clubKey); err != nil {
		t.Fatal(err)
	}
	id := e.valueOf(t, clubKey, "Chess")
	e.exec(t, `UPDATE attribute_changes SET at = at - 7 * 86400`)
	if _, _, err := e.D.Taxonomy.Rename(ctx, claude, clubKey, id, "Chess club"); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Attributes.Delete(ctx, claude, clubKey, true); err != nil {
		t.Fatal(err)
	}
	// Both in one second, where only the order they were made in tells them apart.
	e.exec(t, `UPDATE value_changes SET at = (SELECT at FROM attribute_changes WHERE action = 'delete')`)
	e.undoLine(t, 2)
	e.named(t, clubKey, "Club")
	if e.count(t, `SELECT COUNT(*) FROM attribute_values WHERE name = 'Chess'`) != 1 {
		t.Errorf("the value of %s kept its new name", key)
	}
}

func TestALineIsUndoneNewestFirstSoThatNamesAreFree(t *testing.T) {
	e := newAttrEnv(t)
	ctx, claude := context.Background(), e.claudeAdmin()
	keys := e.rules(t, "Tone", "Hue")
	edit := func(key string, patch attrchange.Patch) {
		t.Helper()
		if _, err := e.D.Attributes.Edit(ctx, claude, key, patch); err != nil {
			t.Fatal(err)
		}
	}
	rule, shade, hue := "Its tone.", "Shade", "Hue"
	edit(keys[0], attrchange.Patch{Rule: &rule})
	edit(keys[1], attrchange.Patch{Name: &shade})
	if err := e.D.Attributes.Delete(ctx, claude, keys[1], true); err != nil {
		t.Fatal(err)
	}
	edit(keys[0], attrchange.Patch{Name: &hue})
	// Minutes apart, as a person's changes are.
	e.exec(t, `UPDATE attribute_changes SET at = at - 60 * ((SELECT MAX(id) FROM attribute_changes) - id) WHERE via_claude = 1`)
	e.undoLine(t, 4)
	e.named(t, keys[0], "Tone")
	e.named(t, keys[1], "Hue")
	if got := e.rule(t, keys[0]); got != "The Tone of it." {
		t.Errorf("rule %q", got)
	}
}

// Whatever a line has come to hold, what it offers the undo does.
func TestWhatALineOffersTheUndoDoes(t *testing.T) {
	e := newAttrEnv(t)
	ctx, claude := context.Background(), e.claudeAdmin()
	keys := e.rules(t, "One", "Two", "Three")
	e.ok(t, 200, "POST", "/api/attributes", `{"name":"Club","kind":"one","rule":"The club."}`)
	var club string
	if err := e.DB.R.QueryRowContext(ctx, `SELECT key FROM attributes WHERE name = 'Club'`).Scan(&club); err != nil {
		t.Fatal(err)
	}
	values := []int64{e.valueOf(t, club, "Chess"), e.valueOf(t, club, "Swimming")}
	keys = append(keys, club)
	names := []string{"One", "Two", "Three", "Club", "Spare", "Chess", "Darts"}
	r := rand.New(rand.NewPCG(1, 2))
	offered := 0
	for round := range 12 {
		e.exec(t, `UPDATE attribute_changes SET at = at - 2 * 86400`)
		e.exec(t, `UPDATE value_changes SET at = at - 2 * 86400`)
		var did []string
		for range 6 {
			key, name := keys[r.IntN(len(keys))], names[r.IntN(len(names))]
			var err error
			// What is refused, such as a name that is taken, is no change.
			switch op := r.IntN(5); op {
			case 0:
				_, err = e.D.Attributes.Edit(ctx, claude, key, attrchange.Patch{Name: &name})
			case 1:
				_, err = e.D.Attributes.Edit(ctx, claude, key, attrchange.Patch{Rule: &name})
			case 2:
				err = e.D.Attributes.Delete(ctx, claude, key, true)
			default:
				_, _, err = e.D.Taxonomy.Rename(ctx, claude, club, values[r.IntN(len(values))], name)
				key = "value"
			}
			if err == nil {
				did = append(did, key+" "+name)
			}
		}
		if len(did) == 0 {
			continue
		}
		line := e.lines(t, e.Alex)[0]
		got := e.detail(t, e.Alex, line)
		if (line.Undo == "") != (got.Undo == nil) {
			t.Fatalf("round %d, %v: line %q, sheet %+v", round, did, line.Undo, got.Undo)
		}
		if got.Undo == nil {
			continue
		}
		offered++
		if code, said := e.press(e.Alex, got.Undo.At, fmt.Sprintf(`{"can":%d}`, got.Undo.Can)); code != 200 {
			t.Fatalf("round %d, %v: %d %s", round, did, code, said)
		}
	}
	if offered < 8 {
		t.Errorf("only %d rounds offered an undo", offered)
	}
}
