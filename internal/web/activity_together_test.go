package web

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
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

func (e *attrEnv) claudeSaves(t *testing.T, key string, patch attrchange.Patch) {
	t.Helper()
	if _, err := e.D.Attributes.Edit(context.Background(), e.claudeAdmin(), key, patch); err != nil {
		t.Fatal(err)
	}
}

func (e *attrEnv) claudeAdd(t *testing.T, name string) string {
	t.Helper()
	a, err := e.D.Attributes.Add(context.Background(), e.claudeAdmin(), attrchange.New{Name: name, Kind: attributes.Text, Rule: "Any."})
	if err != nil {
		t.Fatal(err)
	}
	return a.Key
}

func TestAnAttributeAddedAndGoneAgainWithinALineIsShownAndUndone(t *testing.T) {
	for name, remove := range map[string]func(e *attrEnv, key, into string) error{
		"deleted": func(e *attrEnv, key, _ string) error {
			return e.D.Attributes.Delete(context.Background(), e.claudeAdmin(), key, true)
		},
		"merged": func(e *attrEnv, key, into string) error {
			_, err := e.D.Attributes.Merge(context.Background(), e.claudeAdmin(), key, into)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAttrEnv(t)
			into := e.rules(t, "Tone")[0]
			key := e.claudeAdd(t, "Hue")
			if err := remove(e, key, into); err != nil {
				t.Fatal(err)
			}
			e.undoLine(t, 2)
			if n := e.count(t, `SELECT COUNT(*) FROM attributes WHERE name = 'Hue' AND deleted_at IS NULL`); n != 0 {
				t.Error("Hue is still there")
			}
		})
	}
}

func TestANameThatWentToANewAttributeWithinASecondComesBack(t *testing.T) {
	for name, free := range map[string]func(e *attrEnv, key string){
		"renamed": func(e *attrEnv, key string) {
			tone := "Tone"
			e.claudeSaves(t, key, attrchange.Patch{Name: &tone})
		},
		"deleted": func(e *attrEnv, key string) {
			if err := e.D.Attributes.Delete(context.Background(), e.claudeAdmin(), key, true); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAttrEnv(t)
			key := e.rules(t, "Hue")[0]
			free(e, key)
			e.claudeAdd(t, "Hue")
			e.exec(t, `UPDATE attribute_changes SET at = (SELECT MAX(at) FROM attribute_changes) WHERE via_claude = 1`)
			e.undoLine(t, 2)
			e.named(t, key, "Hue")
		})
	}
}

func TestANameInBetweenThatIsTakenSinceDoesNotKeepTheFirstFromComingBack(t *testing.T) {
	e := newAttrEnv(t)
	keys := e.rules(t, "Hue", "Size")
	tone, shade, rule := "Tone", "Shade", "How big."
	e.claudeSaves(t, keys[0], attrchange.Patch{Name: &tone})
	// The two saves are not next to each other.
	e.claudeSaves(t, keys[1], attrchange.Patch{Rule: &rule})
	e.claudeSaves(t, keys[0], attrchange.Patch{Name: &shade})
	e.add(t, "Tone", "text")
	got := e.detail(t, e.Alex, e.claudeLine(t))
	if got.Undo == nil || got.Undo.Can != 2 || got.Undo.Of != 2 {
		t.Fatalf("offered: %+v %+v", got.Undo, got.Things)
	}
	if code, said := e.press(e.Alex, got.Undo.At, `{"can":2}`); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	e.named(t, keys[0], "Hue")
}

// claudeLine is the newest line of Claude's changes.
func (e *docsEnv) claudeLine(t *testing.T) api.ChangeLine {
	t.Helper()
	lines := e.lines(t, e.Alex)
	return lines[slices.IndexFunc(lines, func(l api.ChangeLine) bool { return l.Claude })]
}

func TestWhatWaitsForALaterRenameOfAnAccountMadeAgainStays(t *testing.T) {
	e := newAttrEnv(t)
	other := e.addDoc(t, e.Alex, e.AlexCol, "Gas bill", "application/pdf", strings.Repeat("d", 64))
	e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = 'account'`)
	account := func(doc int64, number string) int64 {
		t.Helper()
		e.ok(t, 200, "PATCH", docPath(doc, ""), fmt.Sprintf(`{"attributes":{"account":{"ids":[%q]}}}`, number))
		return int64(e.count(t, `SELECT value_id FROM document_values WHERE document_id = ?`, doc))
	}
	id := account(e.AlexDoc, "1234 5678")
	// One after it, so that the account made again gets an id of its own.
	account(other, "AE-20417")
	ctx, claude := context.Background(), e.claudeAdmin()
	if _, _, err := e.D.Taxonomy.Rename(ctx, claude, "account", id, "Gas"); err != nil {
		t.Fatal(err)
	}
	if err := e.D.Taxonomy.Delete(ctx, claude, "account", id); err != nil {
		t.Fatal(err)
	}
	id = account(other, "1234 5678")
	alex := claude
	alex.ViaClaude = false
	if _, _, err := e.D.Taxonomy.Rename(ctx, alex, "account", id, "Water"); err != nil {
		t.Fatal(err)
	}
	got := e.detail(t, e.Alex, e.claudeLine(t))
	if got.Undo == nil || got.Undo.Can != 1 || got.Undo.Of != 2 || !strings.HasSuffix(got.Undo.Does, "stays: changed again later.") {
		t.Fatalf("offered: %+v %+v", got.Undo, got.Things)
	}
	if code, said := e.press(e.Alex, got.Undo.At, `{"can":1}`); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM document_values WHERE document_id = ? AND value_id = ?`, e.AlexDoc, id); n != 1 {
		t.Error("the paper has no account again")
	}
}

func TestALineOfSeveralChangesLeavesItsUndoToItsSheet(t *testing.T) {
	e := newAttrEnv(t)
	for _, key := range e.rules(t, "One", "Two") {
		e.reword(t, key, "New.")
	}
	line := e.lines(t, e.Alex)[0]
	if got := e.detail(t, e.Alex, line); line.Undo != "" || got.Undo == nil || got.Undo.At == "" {
		t.Errorf("line %q, sheet %+v", line.Undo, got.Undo)
	}
	// The sheet has tried it, and given it up.
	if changes, records := e.undone(t); changes != 0 || records != 0 {
		t.Errorf("reading the sheet undid %d changes with %d records", changes, records)
	}
}

// Whatever a line has come to hold, what its sheet offers works, and what it
// does not offer is refused.
func TestWhatASheetOffersIsWhatPressingDoes(t *testing.T) {
	for _, seed := range []uint64{0, 3, 7, 12} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			h := newHistory(t, seed)
			pressed := 0
			for round := range 15 {
				h.did = []string{fmt.Sprintf("round %d", round)}
				for range 1 + h.r.IntN(9) {
					h.step()
				}
				lines := h.e.lines(t, h.e.Alex)
				i := slices.IndexFunc(lines, func(l api.ChangeLine) bool { return l.Claude })
				if i >= 0 && h.check(lines[i]) {
					pressed++
				}
				if t.Failed() {
					t.Fatal(strings.Join(h.did, "\n"))
				}
				h.age(2 * 86400)
			}
			if pressed < 8 {
				t.Errorf("only %d rounds had something to undo", pressed)
			}
		})
	}
}

// history plays changes that fight over a few names, by Claude and now and then
// by Alex, whose own are no part of Claude's line.
type history struct {
	e      *attrEnv
	t      *testing.T
	r      *rand.Rand
	club   string
	papers []int64
	did    []string
	apart  int
}

func newHistory(t *testing.T, seed uint64) *history {
	e := newAttrEnv(t)
	h := &history{e: e, t: t, r: rand.New(rand.NewPCG(seed, 7))}
	h.papers = []int64{e.AlexDoc, e.account(t)}
	e.rules(t, "One", "Two")
	e.ok(t, 200, "POST", "/api/attributes", `{"name":"Club","kind":"one","rule":"The club."}`)
	if err := e.DB.R.QueryRowContext(context.Background(), `SELECT key FROM attributes WHERE name = 'Club'`).Scan(&h.club); err != nil {
		t.Fatal(err)
	}
	e.valueOf(t, h.club, "Chess")
	e.valueOf(t, h.club, "Swimming")
	h.age(7 * 86400)
	return h
}

// age puts all there is that many seconds earlier.
func (h *history) age(by int) {
	for _, table := range []string{"attribute_changes", "value_changes", "history"} {
		h.e.exec(h.t, `UPDATE `+table+` SET at = at - ?`, by)
	}
	h.e.exec(h.t, `UPDATE attributes SET made_at = made_at - ?`, by)
}

func pickOf[T any](r *rand.Rand, of []T) (out T) {
	if len(of) > 0 {
		out = of[r.IntN(len(of))]
	}
	return out
}

func (h *history) values(attribute string) (ids []int64) {
	rows, err := h.e.DB.R.QueryContext(context.Background(), `SELECT v.id FROM attribute_values v JOIN attributes a ON a.id = v.attribute_id WHERE a.key = ? ORDER BY v.id`, attribute)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			h.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func (h *history) keys() (keys []string) {
	set, err := attributes.Load(context.Background(), h.e.DB.R)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, a := range set {
		if a.Builtin == "" && a.DeletedAt == 0 {
			keys = append(keys, a.Key)
		}
	}
	return keys
}

// step makes one change. What is refused, such as a name that is taken, is none.
func (h *history) step() {
	ctx, e, r := context.Background(), h.e, h.r
	// Some rounds fall within a second, where only the order tells changes apart.
	if h.apart = cmp.Or(h.apart, 1+r.IntN(2)); h.apart == 2 {
		h.age(60)
	}
	by := e.claudeAdmin()
	if r.IntN(6) == 0 {
		by.ViaClaude = false
	}
	name := pickOf(r, []string{"One", "Two", "Club", "Spare", "Chess"})
	key, into := pickOf(r, h.keys()), pickOf(r, h.keys())
	paper := pickOf(r, h.papers)
	list := pickOf(r, []string{h.club, "account"})
	value, other := pickOf(r, h.values(list)), pickOf(r, h.values(list))
	edit := func(c api.AttributeChange) error {
		_, _, err := e.D.Store.EditAsOne(ctx, by, paper, api.PatchRequest{Attributes: map[string]api.AttributeChange{list: c}})
		return err
	}
	var what string
	var err error
	switch op := r.IntN(19); op {
	case 0, 1:
		what = fmt.Sprintf("rename %s to %s", key, name)
		_, err = e.D.Attributes.Edit(ctx, by, key, attrchange.Patch{Name: &name})
	case 2:
		what = "rule of " + key
		_, err = e.D.Attributes.Edit(ctx, by, key, attrchange.Patch{Rule: &name})
	case 3:
		what, err = "delete "+key, e.D.Attributes.Delete(ctx, by, key, true)
	case 4:
		what = "add " + name
		_, err = e.D.Attributes.Add(ctx, by, attrchange.New{Name: name, Kind: attributes.Text, Rule: "Any."})
	case 5:
		what = fmt.Sprintf("merge %s into %s", key, into)
		_, err = e.D.Attributes.Merge(ctx, by, key, into)
	case 6, 7, 8:
		what = fmt.Sprintf("rename %d of %s to %s", value, list, name)
		_, _, err = e.D.Taxonomy.Rename(ctx, by, list, value, name)
	case 9:
		what, err = fmt.Sprintf("delete %d of %s", value, list), e.D.Taxonomy.Delete(ctx, by, list, value)
	case 10:
		what, err = fmt.Sprintf("merge %d into %d of %s", value, other, list), e.D.Taxonomy.Merge(ctx, by, list, value, other)
	case 11, 12:
		number := pickOf(r, []string{"1234 5678", "AE-20417"})
		what = fmt.Sprintf("paper %d: %s or %s", paper, number, name)
		if list == "account" {
			err = edit(api.AttributeChange{IDs: []string{number}})
		} else {
			err = edit(api.AttributeChange{Ref: &api.SetRef{Name: name}})
		}
	case 13:
		what, err = fmt.Sprintf("trash %d", paper), e.D.Store.MoveToTrash(ctx, by, paper)
	case 14, 15:
		what, err = fmt.Sprintf("restore %d", paper), e.D.Store.Restore(ctx, by, paper)
	case 16:
		on := r.IntN(3) > 0
		what = fmt.Sprintf("turn %s on: %t", key, on)
		_, err = e.D.Attributes.Edit(ctx, by, key, attrchange.Patch{On: &on})
	case 17:
		what = fmt.Sprintf("title and %s of %d: %s", h.club, paper, name)
		_, _, err = e.D.Store.EditAsOne(ctx, by, paper, api.PatchRequest{Title: &name, Attributes: map[string]api.AttributeChange{h.club: {Ref: &api.SetRef{Name: name}}}})
	default:
		what = fmt.Sprintf("title of %d: %s", paper, name)
		_, _, err = e.D.Store.EditAsOne(ctx, by, paper, api.PatchRequest{Title: &name})
	}
	h.did = append(h.did, fmt.Sprintf("claude %t: %s: %v", by.ViaClaude, what, err))
}

// check tries what the sheet of the line does not offer, and then presses one of
// the buttons it does. It reports whether there was one.
func (h *history) check(line api.ChangeLine) bool {
	e, t := h.e, h.t
	t.Helper()
	h.apart = 0
	got := e.detail(t, e.Alex, line)
	line.Undo = "/api/changes/" + line.ID + "/" + line.First + "/undo"
	type button struct {
		at  string
		can int // set for the one of the whole line
	}
	var buttons []button
	if got.Undo != nil {
		// Weighed, as it is what goes wrong most.
		for range 1 + len(got.Things) {
			buttons = append(buttons, button{got.Undo.At, got.Undo.Can})
		}
	} else if code, said := e.press(e.Alex, line.Undo, `{"can":1}`); code == 200 && got.Stays != whyIdle {
		t.Errorf("%s was not offered: %s", line.Undo, said)
	}
	for _, c := range got.Things {
		at := "/api/changes/" + c.ID + "/undo"
		if len(c.Steps) > 0 {
			at += "?all"
		}
		if c.Undo != "" {
			buttons = append(buttons, button{c.Undo, 0})
			if got.Undo == nil && got.Stays != whyIdle {
				t.Errorf("%s is offered on a sheet without an Undo of all", c.What)
			}
		} else if code, said := e.press(e.Alex, at, `{"confirm":true}`); !c.Undone && code == 200 && c.Why != whyIdle {
			t.Errorf("%q was not offered (%s): %s", c.What, c.Why, said)
		}
		for _, s := range c.Steps {
			if s.Undo != "" {
				buttons = append(buttons, button{s.Undo, 0})
			}
		}
	}
	if len(buttons) == 0 || t.Failed() {
		return false
	}
	b := pickOf(h.r, buttons)
	h.did = append(h.did, "press "+b.at)
	press := func(confirm bool) (int, string) {
		return e.press(e.Alex, b.at, fmt.Sprintf(`{"can":%d,"confirm":%t}`, b.can, confirm))
	}
	code, said := press(false)
	whole, asks := b.can > 0, code == 409 && strings.Contains(said, `"impact"`)
	if whole && asks != strings.Contains(got.Undo.Does, "asked about first") {
		t.Errorf("%d %s, though it %q", code, said, got.Undo.Does)
	}
	if asks {
		code, said = press(true)
	}
	if code != 200 {
		t.Errorf("%d %s", code, said)
	}
	if whole {
		// An attribute that went or came back hides or shows the changes to papers in it.
		stands := func(c changedThing) (ids []string) {
			for _, s := range c.Steps {
				if !s.Undone {
					ids = append(ids, s.ID)
				}
			}
			if len(c.Steps) == 0 && !c.Undone {
				ids = append(ids, c.ID)
			}
			return ids
		}
		shown := map[string]bool{}
		for _, c := range got.Things {
			for _, id := range stands(c) {
				shown[id] = true
			}
		}
		stand := 0
		for _, c := range e.detail(t, e.Alex, e.claudeLine(t)).Things {
			stand += btoi(slices.ContainsFunc(stands(c), func(id string) bool { return shown[id] }))
		}
		if stand > got.Undo.Of-got.Undo.Can {
			t.Errorf("%d stand after %d of %d were taken back", stand, got.Undo.Can, got.Undo.Of)
		}
	}
	return true
}
