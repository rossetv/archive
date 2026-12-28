package taxonomy_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/store"
)

// Edits, renames, deletions, merges, typing again and undos in any order: once
// all is undone, every document holds exactly what it began with. Most seeds
// fail nothing whatever is broken; these each fail without some safeguard.
func TestUndoingEverythingGivesEachDocumentWhatItBeganWith(t *testing.T) {
	for _, seed := range []uint64{36, 72, 94, 109, 134, 223, 494, 855, 1147, 1578} {
		for _, k := range slices.Concat(listKinds, addedKinds) {
			t.Run(fmt.Sprintf("%s %d", k.kind, seed), func(t *testing.T) {
				t.Parallel()
				playAndUndo(t, k, rand.New(rand.NewPCG(seed, 0)))
			})
		}
	}
}

func playAndUndo(t *testing.T, k listKind, r *rand.Rand) {
	names := []string{"Bob", "Cat", "Dan", "Eve"}
	// An account is told by the ID on each document, whichever account has it.
	held := "v.name"
	if k.holds == attributes.ID {
		names, held = []string{"1111-11", "2222-22", "3333-33", "4444-44"}, "j.printed"
	}
	docs := []int64{1, 2, 4}
	s, d := setupList(t, k, names...)
	for _, doc := range docs {
		for i := range names {
			if r.IntN(3) == 0 {
				give(t, d, k, int(doc), i+1)
				if k.holds == attributes.One || k.holds == attributes.ID {
					break
				}
			}
		}
	}
	// column reads the first column of a query, as text.
	column := func(query string, args ...any) []string {
		rows, err := d.R.Query(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		return out
	}
	holds := func() string {
		return strings.Join(column("SELECT j.document_id || ':' || "+held+" FROM "+k.join+" j JOIN "+k.table+
			" v ON v.id = j."+k.column+" ORDER BY j.document_id, 1"), " ")
	}
	began := holds()
	var log []string
	note := func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }
	edit := func(doc int64, req api.PatchRequest) {
		if _, err := store.New(d).Edit(ctx, editor, doc, req); err != nil {
			t.Fatal(err)
		}
	}

	const open = `action <> 'undo' AND (c.undone_at IS NULL
		OR EXISTS (SELECT 1 FROM history h WHERE h.batch = c.batch AND h.undone_at IS NULL))`
	entries := func() []string { return column("SELECT id FROM history WHERE undone_at IS NULL ORDER BY id DESC") }
	// Undoing an edit while a merge of what it took off stands gives the name
	// merged into, which undoing that merge does not turn back. So those wait.
	ready := func() []string {
		return column(`SELECT id FROM history WHERE undone_at IS NULL AND (instr(COALESCE(old, ''), '"now":') = 0
			OR NOT EXISTS (SELECT 1 FROM value_changes c WHERE ` + open + `)) ORDER BY id DESC`)
	}
	batches := func() []string {
		return column(`SELECT batch FROM value_changes c WHERE ` + open + ` ORDER BY id DESC`)
	}
	// Undoing a removal on one document gives the value that has the name now,
	// so none is renamed to a name whose removal stands.
	removed := func(name string) bool {
		return len(column(`SELECT batch FROM value_changes c WHERE action <> 'rename' AND old_name = ? AND `+open, name)) > 0
	}
	undoEntry := func(id string) error {
		var n int64
		_, _ = fmt.Sscan(id, &n)
		_, err := store.New(d).Undo(ctx, editor, n)
		note("undo entry %s: %v", id, err)
		return err
	}
	undoBatch := func(batch string) error {
		_, err := s.Undo(ctx, admin, batch)
		note("undo change %s: %v", batch[:6], err)
		return err
	}
	pick := func(from []string) string { return from[r.IntN(len(from))] }

	for range 14 {
		ids := column("SELECT id || ' ' || name FROM " + k.table + " ORDER BY id")
		value := func() (id int64, name string) {
			_, _ = fmt.Sscan(pick(ids), &id, &name)
			return id, name
		}
		doc := docs[r.IntN(len(docs))]
		switch op := r.IntN(7); {
		case op == 0:
			name := names[r.IntN(len(names))]
			edit(doc, k.add(name))
			note("add %s to %d", name, doc)
		case op == 1:
			on := column("SELECT "+k.column+" FROM "+k.join+" WHERE document_id = ?", doc)
			if len(on) == 0 {
				continue
			}
			var id int64
			_, _ = fmt.Sscan(pick(on), &id)
			edit(doc, k.drop(id))
			note("take %d off %d", id, doc)
		case op == 2 && len(ids) > 0:
			id, name := value()
			err := s.Delete(ctx, admin, k.kind, id)
			note("delete %s (%d): %v", name, id, err)
		case op == 3 && len(ids) > 1:
			from, a := value()
			into, b := value()
			if from != into {
				err := s.Merge(ctx, admin, k.kind, from, into)
				note("merge %s (%d) into %s (%d): %v", a, from, b, into, err)
			}
		case op == 6 && len(ids) > 0:
			id, name := value()
			if to := append(names, "Fay", "Gus")[r.IntN(len(names)+2)]; !removed(to) {
				_, _, err := s.Rename(ctx, admin, k.kind, id, to)
				note("rename %s (%d) to %s: %v", name, id, to, err)
			}
		case op == 4:
			if open := ready(); len(open) > 0 {
				_ = undoEntry(pick(open))
			}
		case op == 5:
			if open := batches(); len(open) > 0 {
				_ = undoBatch(pick(open))
			}
		}
	}

	// Some undos must wait for others, so go round for as long as one works.
	for worked := true; worked; {
		worked = false
		open := append(ready(), batches()...)
		r.Shuffle(len(open), func(i, j int) { open[i], open[j] = open[j], open[i] })
		for _, u := range open {
			if len(u) == len(store.NewBatch()) {
				if slices.Contains(batches(), u) && undoBatch(u) == nil {
					worked = true
				}
			} else if slices.Contains(ready(), u) && undoEntry(u) == nil {
				worked = true
			}
		}
	}
	if left := append(entries(), batches()...); len(left) > 0 {
		t.Errorf("never accepted: %v", left)
	}
	if got := holds(); got != began {
		t.Errorf("documents hold\n %s\nbegan with\n %s", got, began)
	}
	// Only merges and renames leave other names, and all of them are undone.
	if left := column("SELECT name FROM attribute_aliases"); len(left) > 0 {
		t.Errorf("other names left: %v", left)
	}
	if t.Failed() {
		t.Log("\n" + strings.Join(log, "\n"))
	}
}
