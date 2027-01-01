package attrchange_test

import (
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
	w.exec(`INSERT INTO document_guessed VALUES (1, '` + from + `', 'guessed'), (2, '` + from + `', 'guessed'), (1, 'title', 'guessed')`)
	w.merge(from, into)
	// Paper 2's value was set by hand, so it is no guess where it goes either.
	const rows = `SELECT document_id, key, state FROM document_guessed WHERE key = '`
	w.want(rows+into+`'`, "1|"+into+"|guessed")
	w.want(`SELECT COUNT(*) FROM document_guessed WHERE key = '`+from+`'`, "2")

	w.clock = noon.Add(30*24*time.Hour + time.Hour)
	if n, err := w.s.Prune(ctx); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	w.want(`SELECT key FROM document_guessed ORDER BY document_id, key`, into+"; title")
}

func TestUndoingAMergeTakesBackOnlyTheGuessTheMergeRecorded(t *testing.T) {
	w := newWorld(t)
	from, into := w.add("Club", attributes.Several), w.add("Team", attributes.Several)
	for _, id := range []int64{4, 5, 6} {
		w.doc(id)
	}
	for _, id := range []int64{1, 2, 4, 5, 6} {
		w.set(id, from, api.AttributeChange{Refs: named("Chess")})
	}
	// Paper 2 holds a value of its own where the other goes.
	w.set(2, into, api.AttributeChange{Refs: named("Golf")})
	w.exec(`DELETE FROM document_by_hand`)
	w.exec(`INSERT INTO document_guessed SELECT id, '` + from + `', 'guessed' FROM documents WHERE id <> 3`)
	w.exec(`INSERT INTO document_guessed VALUES (4, '` + into + `', 'guessed'), (5, '` + into + `', 'empty')`)
	batch := w.merge(from, into)
	// Paper 6 is filed again after the merge, which says for itself what is a guess.
	w.exec(`INSERT INTO history (document_id, at, field) VALUES (6, 1, 'reclassify')`)
	w.undo(batch)
	w.want(`SELECT document_id, state FROM document_guessed WHERE key = '`+into+`' ORDER BY 1`, "4|guessed; 5|empty; 6|guessed")
}
