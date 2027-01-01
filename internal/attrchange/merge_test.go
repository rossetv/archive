package attrchange_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/taxonomy"
)

// onDocument lists, by document, what the attribute holds and whether a person set it.
func (w *world) onDocument(key string) string {
	w.t.Helper()
	switch key {
	case "note":
		return w.rows(`SELECT id, note, set_by_person & 64 <> 0 FROM documents ORDER BY 1`)
	case "sender":
		return w.rows(`SELECT d.id, s.name, d.set_by_person & 4 <> 0 FROM documents d JOIN senders s ON s.id = d.sender_id ORDER BY 1`)
	case "tag":
		return w.rows(`SELECT document_id, name, (SELECT set_by_person & 16 <> 0 FROM documents WHERE id = document_id)
			FROM document_tags JOIN tags ON tags.id = tag_id ORDER BY 1, 2`)
	}
	return w.rows(`SELECT u.document_id, COALESCE(v.name, t.text, t.amount || ' ' || t.currency),
		EXISTS (SELECT 1 FROM document_by_hand h WHERE h.document_id = u.document_id AND h.attribute_id = a.id)
		FROM (SELECT document_id, attribute_id, value_id FROM document_values UNION ALL SELECT document_id, attribute_id, NULL FROM document_details) u
		JOIN attributes a ON a.id = u.attribute_id LEFT JOIN attribute_values v ON v.id = u.value_id
		LEFT JOIN document_details t ON t.document_id = u.document_id AND t.attribute_id = u.attribute_id
		WHERE a.key = '` + key + `' ORDER BY 1, 2`)
}

func TestAMergeKeepsTheKeptValueAndItsUndoRestoresWhatWasThere(t *testing.T) {
	cases := []struct {
		name          string
		from, into    attributes.Kind
		a, both, kept api.AttributeChange
		want          string
	}{
		{"one", attributes.One, attributes.One, one("Chess"), one("Golf"), one("Rowing"), "1|Chess|1; 2|Rowing|1"},
		{"several", attributes.Several, attributes.Several,
			api.AttributeChange{Refs: named("Chess")}, api.AttributeChange{Refs: named("Golf")}, api.AttributeChange{Refs: named("Rowing")},
			"1|Chess|1; 2|Golf|1; 2|Rowing|1"},
		{"one into several", attributes.One, attributes.Several,
			one("Chess"), one("Golf"), api.AttributeChange{Refs: named("Rowing")}, "1|Chess|1; 2|Golf|1; 2|Rowing|1"},
		{"text", attributes.Text, attributes.Text, text("Chess"), text("Golf"), text("Rowing"), "1|Chess|1; 2|Rowing|1"},
		{"date", attributes.Date, attributes.Date, api.AttributeChange{Date: ptr("2027-01-04")}, api.AttributeChange{Date: ptr("2027-02-01")},
			api.AttributeChange{Date: ptr("2027-03-01")}, "1|2027-01-04|1; 2|2027-03-01|1"},
		{"amount", attributes.Amount, attributes.Amount, amount("5"), amount("6"), amount("7"), "1|5000 GBP|1; 2|7000 GBP|1"},
		{"id", attributes.ID, attributes.ID, id("1234 5678"), id("9999 0000"), id("AE-20417"), "1|1234 5678|1; 2|AE-20417|1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			from, into := w.add("Club", c.from), w.add("Team", c.into)
			w.set(1, from, c.a)
			w.set(2, from, c.both)
			w.set(2, into, c.kept)
			before := w.held()
			im, err := w.s.MergeImpact(ctx, admin, from, into)
			if err != nil || im.Documents != 2 || im.Both != 1 {
				t.Errorf("impact %+v %v", im, err)
			}
			batch := w.merge(from, into)
			if got := w.onDocument(into); got != c.want {
				t.Errorf("kept holds %q, want %q", got, c.want)
			}
			w.want(`SELECT merged_into IS NOT NULL, deleted_at IS NOT NULL FROM attributes WHERE key = '`+from+`'`, "1|1")
			w.want(`SELECT COUNT(*) FROM history WHERE document_id = 1 AND batch = '`+batch+`' AND field = '`+into+`'`, "1")
			w.undo(batch)
			if got := w.held(); got != before {
				t.Errorf("after the undo\n%s\nwant\n%s", got, before)
			}
			w.want(`SELECT COUNT(*) FROM attributes WHERE deleted_at IS NOT NULL`, "0")
			w.want(`SELECT COUNT(*) FROM history WHERE batch = '`+batch+`' AND undone_at IS NULL`, "0")
		})
	}
}

func amount(figure string) api.AttributeChange {
	return api.AttributeChange{Amount: &api.AmountValue{Figure: figure, Currency: "GBP"}}
}

func TestAMergeIntoAndFromTheFirstFiveMovesValuesAndMarks(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	w.set(1, club, one("Acme Energy"))
	w.edit(2, api.PatchRequest{Sender: &api.SetRef{Name: "Globex Water"}})
	w.set(2, club, one("Acme Energy"))
	before := w.held()
	batch := w.merge(club, "sender")
	if got := w.onDocument("sender"); got != "1|Acme Energy|1; 2|Globex Water|1" {
		t.Errorf("sender holds %q", got)
	}
	w.undo(batch)
	if got := w.held(); got != before {
		t.Errorf("after the undo\n%s\nwant\n%s", got, before)
	}
	w.edit(1, api.PatchRequest{AddTags: []api.SetRef{{Name: "bills"}}})
	before = w.held()
	side := w.add("Side", attributes.Several)
	batch = w.merge("tag", side)
	if got := w.onDocument(side); got != "1|bills|1" {
		t.Errorf("side holds %q", got)
	}
	w.undo(batch)
	if got := w.held(); got != before {
		t.Errorf("after the undo\n%s\nwant\n%s", got, before)
	}
}

func TestAMergeJoinsAccountsOnASharedIDAndRemembersNames(t *testing.T) {
	w := newWorld(t)
	other := w.add("Policy", attributes.ID)
	w.on("account")
	w.set(1, "account", id("1234 5678"))
	w.set(2, other, api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}})
	team, club := w.add("Team", attributes.One), w.add("Club", attributes.One)
	w.set(1, team, one("Chess club"))
	w.set(2, club, one("Chess"))
	for name, other := range map[string]string{"Chess club": "Chess", "Chess": "Chess society"} {
		w.exec(`INSERT INTO attribute_aliases (attribute_id, name, value_id) SELECT attribute_id, ?, id FROM attribute_values WHERE name = ?`, other, name)
	}
	before := w.held()

	batch := w.merge(other, "account")
	w.want(`SELECT COUNT(*) FROM attribute_values WHERE attribute_id = (SELECT id FROM attributes WHERE key = 'account')`, "1")
	w.want(`SELECT printed FROM document_values WHERE document_id = 2 AND attribute_id = (SELECT id FROM attributes WHERE key = 'account')`, "1234 5678")
	w.want(`SELECT COUNT(*) FROM attribute_ids WHERE attribute_id = (SELECT id FROM attributes WHERE key = 'account')`, "2")
	w.undo(batch)
	if got := w.held(); got != before {
		t.Errorf("after the undo\n%s\nwant\n%s", got, before)
	}

	// Chess is what Team already calls Chess club, so no new name is made.
	batch = w.merge(club, team)
	if got := w.onDocument(team); got != "1|Chess club|1; 2|Chess club|1" {
		t.Errorf("team holds %q", got)
	}
	w.want(`SELECT name FROM attribute_aliases WHERE attribute_id = (SELECT id FROM attributes WHERE key = '`+team+`') ORDER BY name`, "Chess; Chess society")
	w.undo(batch)
	if got := w.held(); got != before {
		t.Errorf("after the undo\n%s\nwant\n%s", got, before)
	}
}

func TestTheUndoOfAMergeKeepsWhatWasDoneSince(t *testing.T) {
	w := newWorld(t)
	w.on("account")
	from, into := w.add("Club", attributes.One), w.add("Team", attributes.One)
	w.set(1, from, one("Chess"))
	w.set(2, from, one("Golf"))
	w.set(1, "account", id("1234 5678"))
	policy := w.add("Policy", attributes.ID)
	w.set(2, policy, api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}})

	batch := w.merge(from, into)
	ids := w.merge(policy, "account")
	// One document is edited, a new one takes a name the merge made and another
	// is filed by an ID the merge moved.
	w.set(1, into, one("Rowing"))
	w.doc(4)
	w.set(4, into, one("Golf"))
	w.doc(5)
	w.set(5, "account", id("AE-20417"))
	w.undo(ids)
	w.undo(batch)

	if got := w.onDocument(into); got != "1|Rowing|1; 4|Golf|1" {
		t.Errorf("team holds %q", got)
	}
	w.want(`SELECT name FROM attribute_values WHERE attribute_id = (SELECT id FROM attributes WHERE key = '`+into+`') ORDER BY name`, "Golf; Rowing")
	w.want(`SELECT shown FROM attribute_ids WHERE attribute_id = (SELECT id FROM attributes WHERE key = 'account') ORDER BY 1`, "1234 5678; AE-20417")
}

func TestTheUndoOfAMergeWaitsForLaterChangesToTheKeptOne(t *testing.T) {
	later := map[string]func(*world, string){
		"a value deleted": func(w *world, into string) {
			tax := &taxonomy.Service{DB: w.d, Now: w.s.Now}
			var value int64
			if err := w.d.R.QueryRowContext(ctx, `SELECT id FROM attribute_values WHERE name = 'Chess'
				AND attribute_id = (SELECT id FROM attributes WHERE key = ?)`, into).Scan(&value); err != nil {
				w.t.Fatal(err)
			}
			if err := tax.Delete(ctx, admin, into, value); err != nil {
				w.t.Fatal(err)
			}
		},
		"the kept one deleted": func(w *world, into string) { w.delete(into) },
	}
	for name, change := range later {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			from, into := w.add("Club", attributes.One), w.add("Team", attributes.One)
			w.set(1, from, one("Chess"))
			batch := w.merge(from, into)
			change(w, into)
			_, err := w.s.Undo(ctx, admin, batch, false)
			refused(t, err)
			w.want(`SELECT COUNT(*) FROM attributes WHERE key = '`+from+`' AND deleted_at IS NOT NULL`, "1")
		})
	}
}

func TestTheUndoOfAMergeKeepsAnEditOfTheKeptOneMadeSince(t *testing.T) {
	w := newWorld(t)
	from, into := w.add("Club", attributes.One), w.add("Team", attributes.One)
	w.set(1, from, one("Chess"))
	before := w.held()
	batch := w.merge(from, into)
	w.patch(into, attrchange.Patch{Name: ptr("Side"), Rule: ptr("The side played for.")})
	w.undo(batch)
	if got := w.held(); got != before {
		t.Errorf("after the undo\n%s\nwant\n%s", got, before)
	}
	w.want(`SELECT name, rule FROM attributes WHERE key = '`+into+`'`, "Side|The side played for.")
}

func TestADocumentsEarlierEntryIsReplacedByTheMerge(t *testing.T) {
	w := newWorld(t)
	from, into := w.add("Club", attributes.One), w.add("Team", attributes.One)
	w.set(1, into, one("Rowing"))
	w.set(1, into, api.AttributeChange{Clear: true})
	entry := w.rows(`SELECT id FROM history WHERE field = '` + into + `' ORDER BY id DESC LIMIT 1`)
	w.set(1, from, one("Chess"))
	w.merge(from, into)
	var hid int64
	if err := w.d.R.QueryRowContext(ctx, `SELECT CAST(? AS INTEGER)`, entry).Scan(&hid); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.Undo(ctx, admin, hid); err == nil {
		t.Error("an entry from before the merge was undone over it")
	}
	if got := w.onDocument(into); got != "1|Chess|1" {
		t.Errorf("team holds %q", got)
	}
}

func TestAMergeLeavesEmptyWhatAPersonEmptied(t *testing.T) {
	for _, kind := range []attributes.Kind{attributes.One, attributes.Text} {
		t.Run(string(kind), func(t *testing.T) {
			w := newWorld(t)
			from, into := w.add("Club", kind), w.add("Team", kind)
			value := one
			if kind == attributes.Text {
				value = text
			}
			w.set(1, into, value("Rowing"))
			w.set(1, into, api.AttributeChange{Clear: true})
			// The merged value is the AI's on 1 and a person's on 2, who emptied both.
			w.set(1, from, value("Chess"))
			w.exec(`DELETE FROM document_by_hand WHERE document_id = 1 AND attribute_id = (SELECT id FROM attributes WHERE key = ?)`, from)
			w.set(2, into, value("Rowing"))
			w.set(2, into, api.AttributeChange{Clear: true})
			w.set(2, from, value("Golf"))
			before := w.held()
			batch := w.merge(from, into)
			if got := w.onDocument(into); got != "2|Golf|1" {
				t.Errorf("kept holds %q", got)
			}
			w.undo(batch)
			if got := w.held(); got != before {
				t.Errorf("after the undo\n%s\nwant\n%s", got, before)
			}
		})
	}
}

func TestAMergeLeavesTheTagsAPersonTookOffGone(t *testing.T) {
	w := newWorld(t)
	side := w.add("Side", attributes.Several)
	w.edit(1, api.PatchRequest{AddTags: []api.SetRef{{Name: "bills"}}})
	var tag int64
	if err := w.d.R.QueryRowContext(ctx, `SELECT id FROM tags WHERE name = 'bills'`).Scan(&tag); err != nil {
		t.Fatal(err)
	}
	w.edit(1, api.PatchRequest{RemoveTags: []int64{tag}})
	w.set(1, side, api.AttributeChange{Refs: named("Chess")})
	w.exec(`DELETE FROM document_by_hand WHERE document_id = 1`)
	w.merge(side, "tag")
	if got := w.onDocument("tag"); got != "" {
		t.Errorf("tags hold %q", got)
	}
}

func TestAGuessStaysAGuessThroughAMergeAndGoesWithAClearedAttribute(t *testing.T) {
	w := newWorld(t)
	from, into := w.add("Club", attributes.One), w.add("Team", attributes.One)
	w.set(1, from, one("Chess"))
	w.set(2, from, one("Golf"))
	w.exec(`DELETE FROM document_by_hand WHERE document_id = 1`)
	w.exec(`INSERT INTO document_guessed VALUES (1, '` + from + `'), (2, '` + from + `'), (1, 'title')`)
	w.merge(from, into)
	// Paper 2's value was set by hand, so it is no guess where it goes either.
	const rows = `SELECT document_id, key FROM document_guessed WHERE key = '`
	w.want(rows+into+`'`, "1|"+into)
	w.want(`SELECT COUNT(*) FROM document_guessed WHERE key = '`+from+`'`, "2")

	w.clock = noon.Add(30*24*time.Hour + time.Hour)
	if n, err := w.s.Prune(ctx); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	w.want(`SELECT key FROM document_guessed ORDER BY document_id, key`, into+"; title")
}

// A detail of a paper: its values, parted by commas, and whether a person set it
// and Archive guessed it.
type detail struct {
	value       string
	hand, guess bool
}

func TestAMergeCarriesMarksAndGuessesAndEachUndoGivesBackWhatWasThere(t *testing.T) {
	froms := []detail{
		{value: "Chess"},
		{value: "Chess", guess: true},
		{value: "Chess", hand: true},
		{value: "Chess", hand: true, guess: true},
		{},
	}
	// What the kept detail is after the merge, by the first four of froms. One that
	// gets no value, as from the last, stays as it was.
	type want struct {
		into detail
		then [4]string
	}
	both := []want{
		{detail{}, [4]string{"Chess|0|", "Chess|0|guessed", "Chess|1|", "Chess|1|"}},
		// A guess whose value has been deleted since.
		{detail{guess: true}, [4]string{"Chess|0|", "Chess|0|guessed", "Chess|1|guessed", "Chess|1|guessed"}},
		{detail{hand: true}, [4]string{"|1|", "|1|", "Chess|1|", "Chess|1|"}},
		// It holds the merged value already.
		{detail{value: "Chess"}, [4]string{"Chess|0|", "Chess|0|", "Chess|1|", "Chess|1|"}},
		{detail{value: "Chess", guess: true}, [4]string{"Chess|0|guessed", "Chess|0|guessed", "Chess|1|guessed", "Chess|1|guessed"}},
		{detail{value: "Chess", hand: true}, [4]string{"Chess|1|", "Chess|1|", "Chess|1|", "Chess|1|"}},
	}
	wants := map[attributes.Kind][]want{
		attributes.One: append([]want{
			{detail{value: "Golf"}, [4]string{"Golf|0|", "Golf|0|", "Golf|0|", "Golf|0|"}},
			{detail{value: "Golf", guess: true}, [4]string{"Golf|0|guessed", "Golf|0|guessed", "Golf|0|guessed", "Golf|0|guessed"}},
			{detail{value: "Golf", hand: true}, [4]string{"Golf|1|", "Golf|1|", "Golf|1|", "Golf|1|"}},
			{detail{value: "Golf", hand: true, guess: true}, [4]string{"Golf|1|guessed", "Golf|1|guessed", "Golf|1|guessed", "Golf|1|guessed"}},
		}, both...),
		attributes.Several: append([]want{
			{detail{value: "Golf"}, [4]string{"Chess,Golf|0|", "Chess,Golf|0|guessed", "Chess,Golf|1|", "Chess,Golf|1|"}},
			{detail{value: "Golf", guess: true}, [4]string{"Chess,Golf|0|guessed", "Chess,Golf|0|guessed", "Chess,Golf|1|guessed", "Chess,Golf|1|guessed"}},
			{detail{value: "Golf", hand: true}, [4]string{"Chess,Golf|1|", "Chess,Golf|1|", "Chess,Golf|1|", "Chess,Golf|1|"}},
			{detail{value: "Golf", hand: true, guess: true}, [4]string{"Chess,Golf|1|guessed", "Chess,Golf|1|guessed", "Chess,Golf|1|guessed", "Chess,Golf|1|guessed"}},
			{detail{value: "Chess,Golf", guess: true}, [4]string{"Chess,Golf|0|guessed", "Chess,Golf|0|guessed", "Chess,Golf|1|guessed", "Chess,Golf|1|guessed"}},
		}, both...),
	}
	undos := map[string]func(*world, string){
		"the merge": (*world).undo,
		"each paper's entry, then the merge": func(w *world, batch string) {
			w.undoEntries(batch)
			w.undo(batch)
		},
		"a merge of an earlier release": func(w *world, batch string) {
			// It recorded with each value how the detail was.
			w.exec(`UPDATE attribute_moves SET was = (SELECT p.was FROM attribute_moves p WHERE p.batch = attribute_moves.batch
				AND p.document_id = attribute_moves.document_id AND p.value_id IS NULL) WHERE document_id IS NOT NULL AND value_id IS NOT NULL`)
			w.exec(`DELETE FROM attribute_moves WHERE what = 'value' AND value_id IS NULL AND was ->> 'last' IS NULL`)
			w.undo(batch)
		},
	}
	for kind, wants := range wants {
		for name, undo := range undos {
			t.Run(string(kind)+", undoing "+name, func(t *testing.T) {
				w := newWorld(t)
				from, into := w.add("Club", kind), w.add("Team", kind)
				paper := func(i, j int) int64 { return int64(100 + 10*i + j) }
				before := map[int64]string{}
				for i, c := range wants {
					for j, f := range froms {
						w.doc(paper(i, j))
						w.detail(paper(i, j), from, f)
						w.detail(paper(i, j), into, c.into)
						before[paper(i, j)] = w.detailOf(paper(i, j), into)
					}
				}
				check := func(when string, want func(i, j int) string) {
					t.Helper()
					for i, c := range wants {
						for j, f := range froms {
							if got := w.detailOf(paper(i, j), into); got != want(i, j) {
								t.Errorf("%s, %+v into %+v: %q, want %q", when, f, c.into, got, want(i, j))
							}
						}
					}
				}
				batch := w.merge(from, into)
				changed := 0
				check("merged", func(i, j int) string {
					then := before[paper(i, j)]
					if j < len(wants[i].then) {
						then = wants[i].then[j]
					}
					if value, _, _ := strings.Cut(then, "|"); !strings.HasPrefix(before[paper(i, j)], value+"|") {
						changed++
					}
					return then
				})
				// What is said to have changed is what holds another value.
				w.want(`SELECT documents, (SELECT COUNT(*) FROM history WHERE batch = c.batch) FROM attribute_changes c WHERE batch = '`+batch+`'`,
					fmt.Sprintf("%d|%d", changed, changed))
				undo(w, batch)
				check("undone", func(i, j int) string { return before[paper(i, j)] })
			})
		}
	}
}

func TestAMergeMarksWhatHoldsTheSameValueOfAnyKind(t *testing.T) {
	for name, c := range map[string]struct {
		kind  attributes.Kind
		value api.AttributeChange
	}{
		"text":   {attributes.Text, text("Chess")},
		"date":   {attributes.Date, api.AttributeChange{Date: ptr("2027-01-04")}},
		"amount": {attributes.Amount, amount("5")},
		"id":     {attributes.ID, id("1234 5678")},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			from, into := w.add("Club", c.kind), w.add("Team", c.kind)
			w.set(1, from, c.value)
			w.set(1, into, c.value)
			w.exec(`DELETE FROM document_by_hand WHERE attribute_id = (SELECT id FROM attributes WHERE key = ?)`, into)
			before := w.held()
			batch := w.merge(from, into)
			if got := w.onDocument(into); !strings.HasSuffix(got, "|1") {
				t.Errorf("kept holds %q", got)
			}
			w.undo(batch)
			if got := w.held(); got != before {
				t.Errorf("after the undo\n%s\nwant\n%s", got, before)
			}
		})
	}
}

func TestEachUndoOfAMergeLeavesWhatWasDoneSince(t *testing.T) {
	claude := admin
	claude.ViaClaude = true
	golf, chess, guess := detail{value: "Golf"}, detail{value: "Chess"}, detail{value: "Chess", guess: true}
	for name, c := range map[string]struct {
		kind       attributes.Kind
		from, into detail
		since      func(w *world, into, batch string)
		undo       func(w *world, batch string)
		want       string
	}{
		"the entry undone by Claude, and that undone": {attributes.One, guess, detail{}, func(w *world, into, batch string) {
			entry, err := strconv.ParseInt(w.rows(`SELECT id FROM history WHERE batch = '`+batch+`'`), 10, 64)
			if err != nil {
				w.t.Fatal(err)
			}
			if _, _, err := w.store.UndoAsOne(ctx, claude, entry); err != nil {
				w.t.Fatal(err)
			}
			w.undoLast(into)
		}, func(*world, string) {}, "Chess|0|guessed"},
		"the same value set again": {attributes.One, chess, detail{}, func(w *world, into, _ string) {
			w.set(1, into, one("Rowing"))
			w.set(1, into, one("Chess"))
		}, (*world).undo, "Chess|1|"},
		"the same value set after the entry was undone": {attributes.One, chess, detail{}, func(w *world, into, batch string) {
			w.undoEntries(batch)
			w.set(1, into, one("Chess"))
		}, (*world).undo, "Chess|1|"},
		"confirmed, and the merge too old to undo": {attributes.Several, guess, golf, func(w *world, into, _ string) {
			w.set(1, into, api.AttributeChange{Refs: named("Chess", "Golf")})
			w.clock = noon.Add(31 * 24 * time.Hour)
			if _, err := w.s.Prune(ctx); err != nil {
				w.t.Fatal(err)
			}
		}, (*world).undoEntries, "Golf|1|guessed"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			from, into := w.add("Club", c.kind), w.add("Team", c.kind)
			w.detail(1, from, c.from)
			w.detail(1, into, c.into)
			batch := w.merge(from, into)
			c.since(w, into, batch)
			c.undo(w, batch)
			if got := w.detailOf(1, into); got != c.want {
				t.Errorf("%q, want %q", got, c.want)
			}
		})
	}
}

func TestTheUndoOfAMergeKeepsAMarkOnWhatAnEarlierEntrysUndoBroughtBack(t *testing.T) {
	w := newWorld(t)
	from, into := w.add("Club", attributes.One), w.add("Team", attributes.One)
	w.detail(1, from, detail{value: "Chess", hand: true})
	w.detail(1, into, detail{value: "Rowing", guess: true})
	w.set(1, into, one("Chess"))
	// Archive filed it, not a person.
	w.exec(`UPDATE history SET user_id = NULL WHERE field = ?`, into)
	w.exec(`DELETE FROM document_by_hand WHERE attribute_id = (SELECT id FROM attributes WHERE key = ?)`, into)
	batch := w.merge(from, into)
	w.undoLast(into)
	w.set(1, into, one("Rowing"))
	w.undo(batch)
	if got := w.detailOf(1, into); got != "Rowing|1|guessed" {
		t.Errorf("%q", got)
	}
}

func TestADetailOfAnyKindChangedSinceAMergeIsLeftAloneByItsUndo(t *testing.T) {
	note := "Rowing"
	set := func(c api.AttributeChange) func(string) api.PatchRequest {
		return func(key string) api.PatchRequest {
			return api.PatchRequest{Attributes: map[string]api.AttributeChange{key: c}}
		}
	}
	as := func(p api.PatchRequest) func(string) api.PatchRequest {
		return func(string) api.PatchRequest { return p }
	}
	for name, c := range map[string]struct {
		kind attributes.Kind
		into string
		had  api.AttributeChange
		edit func(key string) api.PatchRequest
	}{
		"note":    {attributes.Text, "note", text("Chess"), as(api.PatchRequest{Note: &note})},
		"sender":  {attributes.One, "sender", one("Chess"), as(api.PatchRequest{Sender: &api.SetRef{Name: "Rowing"}})},
		"tags":    {attributes.One, "tag", one("Chess"), as(api.PatchRequest{AddTags: named("Rowing")})},
		"text":    {attributes.Text, "", text("Chess"), set(text("Rowing"))},
		"amount":  {attributes.Amount, "", amount("5"), set(amount("6"))},
		"account": {attributes.ID, "", id("1234 5678"), set(id("8765 4321"))},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			from, into := w.add("Club", c.kind), c.into
			if into == "" {
				into = w.add("Team", c.kind)
			}
			w.set(1, from, c.had)
			before := w.onDocument(into)
			w.undoEntries(w.merge(from, into))
			if got := w.onDocument(into); got != before {
				t.Errorf("its entry undone: %q, want %q", got, before)
			}
			w.undo(w.last())
			batch := w.merge(from, into)
			merged := w.onDocument(into)
			w.edit(1, c.edit(into))
			edited := w.onDocument(into)
			w.undo(batch)
			if got := w.onDocument(into); got != edited {
				t.Errorf("the merge undone: %q, want %q", got, edited)
			}
			w.undoLast(attributes.HistoryField(into))
			if got := w.onDocument(into); got != merged {
				t.Errorf("the edit undone: %q, want %q", got, merged)
			}
		})
	}
}

// undoEntries undoes what the merge under batch wrote in the history of each paper.
func (w *world) undoEntries(batch string) {
	w.t.Helper()
	w.undoEach(`SELECT COALESCE(group_concat(id), '') FROM history WHERE batch = '` + batch + `'`)
}

// undoLast undoes the newest change of a detail.
func (w *world) undoLast(key string) {
	w.t.Helper()
	w.undoEach(`SELECT MAX(id) FROM history WHERE field = '` + key + `'`)
}

func (w *world) undoEach(ids string) {
	w.t.Helper()
	for id := range strings.SplitSeq(w.rows(ids), ",") {
		if id == "" {
			continue
		}
		hid, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			w.t.Fatal(err)
		}
		if _, err := w.store.Undo(ctx, admin, hid); err != nil {
			w.t.Fatalf("undo entry %d: %v", hid, err)
		}
	}
}

// detail makes the detail key of a paper what d says.
func (w *world) detail(doc int64, key string, d detail) {
	w.t.Helper()
	for value := range strings.SplitSeq(d.value, ",") {
		if value == "" {
			continue
		}
		w.exec(`INSERT OR IGNORE INTO attribute_values (attribute_id, name) SELECT id, ? FROM attributes WHERE key = ?`, value, key)
		w.exec(`INSERT INTO document_values (value_id, document_id, attribute_id, one, printed)
			SELECT v.id, ?, a.id, a.kind <> 'several', '' FROM attributes a JOIN attribute_values v ON v.attribute_id = a.id WHERE a.key = ? AND v.name = ?`, doc, key, value)
	}
	if d.hand {
		w.exec(`INSERT INTO document_by_hand (document_id, attribute_id) SELECT ?, id FROM attributes WHERE key = ?`, doc, key)
	}
	if d.guess {
		w.exec(`INSERT INTO document_guessed VALUES (?, ?)`, doc, key)
	}
}

// detailOf is the values of a detail, whether a person set it and whether Archive guessed it.
func (w *world) detailOf(doc int64, key string) string {
	w.t.Helper()
	var got string
	if err := w.d.R.QueryRowContext(ctx, `SELECT COALESCE((SELECT group_concat(v.name, ',' ORDER BY v.name) FROM document_values u
			JOIN attribute_values v ON v.id = u.value_id WHERE u.document_id = ?1 AND u.attribute_id = a.id), '')
		|| '|' || EXISTS (SELECT 1 FROM document_by_hand WHERE document_id = ?1 AND attribute_id = a.id)
		|| '|' || IIF(EXISTS (SELECT 1 FROM document_guessed WHERE document_id = ?1 AND key = a.key), 'guessed', '')
		FROM attributes a WHERE a.key = ?2`, doc, key).Scan(&got); err != nil {
		w.t.Fatal(err)
	}
	return got
}

func TestTheUndoOfAMergeLeavesWhatAPaperFiledSinceSaysOfItsGuesses(t *testing.T) {
	w := newWorld(t)
	from, into := w.add("Club", attributes.One), w.add("Team", attributes.One)
	w.detail(1, from, detail{value: "Chess", guess: true})
	w.detail(2, from, detail{value: "Chess"})
	w.detail(2, into, detail{guess: true})
	w.doc(4) // being filed as the merge runs
	w.detail(4, from, detail{value: "Chess", guess: true})
	batch := w.merge(from, into)
	w.exec(`INSERT INTO history (document_id, at, field) VALUES (1, 1, 'reclassify'), (2, 1, 'reread'), (4, 1, 'unsure')`)
	w.undo(batch)
	w.want(`SELECT document_id FROM document_guessed WHERE key = '`+into+`' ORDER BY 1`, "1; 4")
}
