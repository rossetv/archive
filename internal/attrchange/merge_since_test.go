package attrchange_test

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestTheUndoOfAMergeLeavesAMarkPutThereSince(t *testing.T) {
	w := newWorld(t)
	club := w.add("Club", attributes.One)
	w.doc(4)
	w.doc(5)
	for _, doc := range []int64{1, 2, 4, 5} {
		w.set(doc, club, one("Chess"))
	}
	w.exec(`DELETE FROM document_by_hand WHERE document_id = 4`)
	w.exec(`INSERT INTO tags (id, name) VALUES (90, 'home')`)
	w.exec(`INSERT INTO document_tags (tag_id, document_id) VALUES (90, 4)`)
	batch := w.merge(club, "tag")
	// One is edited by hand, one is confirmed as it is, and one edit is undone.
	w.edit(1, api.PatchRequest{AddTags: named("bills")})
	w.exec(`UPDATE documents SET set_by_person = set_by_person | 16 WHERE id = 4`)
	w.edit(5, api.PatchRequest{AddTags: named("bills")})
	var entry int64
	if err := w.d.R.QueryRowContext(ctx, `SELECT MAX(id) FROM history WHERE document_id = 5`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.Undo(ctx, admin, entry); err != nil {
		t.Fatal(err)
	}

	w.undo(batch)

	w.want(`SELECT id, set_by_person & 16 <> 0 FROM documents WHERE id <> 3 ORDER BY id`, "1|1; 2|0; 4|1; 5|0")
}

// valueOf is the id of the attribute's only value.
func (w *world) valueOf(key string) int64 {
	w.t.Helper()
	table := "attribute_values WHERE attribute_id = (SELECT id FROM attributes WHERE key = ?)"
	var id int64
	if err := w.d.R.QueryRowContext(ctx, "SELECT id FROM "+table, key).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) undoRename(tax *taxonomy.Service) {
	w.t.Helper()
	var batch string
	if err := w.d.R.QueryRowContext(ctx, `SELECT batch FROM value_changes WHERE action = 'rename' ORDER BY id DESC LIMIT 1`).Scan(&batch); err != nil {
		w.t.Fatal(err)
	}
	if _, err := tax.Undo(ctx, admin, batch); err != nil {
		w.t.Errorf("undo the rename: %v", err)
	}
}

func TestTheUndoOfAMergeKeepsAnAccountItMadeThatAPersonTouched(t *testing.T) {
	rename := func(w *world, tax *taxonomy.Service, value int64) {
		if _, _, err := tax.Rename(ctx, admin, "account", value, "Holiday flat"); err != nil {
			w.t.Fatal(err)
		}
	}
	addID := func(w *world, tax *taxonomy.Service, value int64) {
		if err := tax.AddID(ctx, admin, "account", value, "HF-1"); err != nil {
			w.t.Fatal(err)
		}
	}
	cases := []struct {
		name  string
		since func(*world, *taxonomy.Service, int64)
		want  string // the account left, by own name and IDs
	}{
		{"named", rename, "Holiday flat|AE-20417"},
		{"given an ID", addID, "|AE-20417; |HF-1"},
		{"named, then the name undone", func(w *world, tax *taxonomy.Service, value int64) {
			rename(w, tax, value)
			w.undoRename(tax)
		}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.on("account")
			policy := w.add("Policy", attributes.ID)
			w.set(1, policy, id("AE-20417"))
			before := w.onDocument(policy)
			tax := &taxonomy.Service{DB: w.d, Now: w.s.Now}
			batch := w.merge(policy, "account")
			c.since(w, tax, w.valueOf("account"))

			w.undo(batch)

			left := `SELECT v.own_name, i.shown FROM attribute_values v JOIN attribute_ids i ON i.value_id = v.id
				JOIN attributes a ON a.id = v.attribute_id WHERE a.key = 'account' ORDER BY i.norm`
			w.want(left, c.want)
			if got := w.onDocument(policy); got != before {
				t.Errorf("policy holds %q, want %q", got, before)
			}
			w.want(`SELECT COUNT(*) FROM document_values WHERE attribute_id = (SELECT id FROM attributes WHERE key = 'account')`, "0")
			if c.name == "named" {
				w.undoRename(tax)
				w.want(left, "|AE-20417")
			}
		})
	}
}

func TestTheUndoOfAMergeKeepsANameItMadeThatAPersonTouched(t *testing.T) {
	cases := map[string]struct {
		since func(*world, *taxonomy.Service, string, int64) error
		want  string
	}{
		"renamed": {func(w *world, tax *taxonomy.Service, key string, value int64) error {
			_, _, err := tax.Rename(ctx, admin, key, value, "Chess society")
			return err
		}, "Chess society"},
		"also written as": {func(w *world, tax *taxonomy.Service, key string, value int64) error {
			return tax.AddName(ctx, admin, key, value, "Chess society")
		}, "Chess"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			from, into := w.add("Club", attributes.One), w.add("Team", attributes.One)
			w.set(1, from, one("Chess"))
			tax := &taxonomy.Service{DB: w.d, Now: w.s.Now}
			batch := w.merge(from, into)
			if err := c.since(w, tax, into, w.valueOf(into)); err != nil {
				t.Fatal(err)
			}

			w.undo(batch)

			w.want(`SELECT name FROM attribute_values WHERE attribute_id = (SELECT id FROM attributes WHERE key = '`+into+`')`, c.want)
			if got := w.onDocument(into); got != "" {
				t.Errorf("team holds %q", got)
			}
		})
	}
}

func TestTheUndoOfAMergeTakesItsIDsOffAnAccountNamedSince(t *testing.T) {
	w := newWorld(t)
	w.on("account")
	policy := w.add("Policy", attributes.ID)
	w.set(1, "account", id("1234 5678"))
	w.set(2, policy, api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}})
	tax := &taxonomy.Service{DB: w.d, Now: w.s.Now}
	batch := w.merge(policy, "account")
	if _, _, err := tax.Rename(ctx, admin, "account", w.valueOf("account"), "Holiday flat"); err != nil {
		t.Fatal(err)
	}

	w.undo(batch)

	w.want(`SELECT v.own_name, i.shown FROM attribute_values v JOIN attribute_ids i ON i.value_id = v.id
		JOIN attributes a ON a.id = v.attribute_id WHERE a.key IN ('account', '`+policy+`') ORDER BY a.key <> 'account', i.norm`,
		"Holiday flat|1234 5678; |1234 5678; |AE-20417")
}
