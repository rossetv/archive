package taxonomy_test

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

var errGiveUp = errors.New("give it up")

// Renames, deletions, merges and undos in any order, the list's attribute
// deleted at the end or not, then any choice of them: what is allowed of it can
// be undone in one transaction, and what is refused cannot be undone after the
// newer ones.
func TestWhatIsAllowedOfSeveralListChangesIsWhatUndoingThemDoes(t *testing.T) {
	for _, k := range []listKind{listKinds[0], addedKinds[1]} {
		// Seeds that each fail without some part of the judging.
		for _, seed := range []uint64{1, 5, 10, 23, 48, 146} {
			t.Run(fmt.Sprintf("%s %d", k.kind, seed), func(t *testing.T) {
				t.Parallel()
				playTogether(t, k, rand.New(rand.NewPCG(seed, 0)))
			})
		}
	}
}

func playTogether(t *testing.T, k listKind, r *rand.Rand) {
	names := []string{"Bob", "Cat", "Dan", "Eve"}
	s, d := setupList(t, k, names[:3]...)
	attrs := &attrchange.Service{DB: d, Now: s.Now}
	for _, doc := range []int{1, 2, 4} {
		give(t, d, k, doc, 1+r.IntN(3))
	}
	column := func(query string) []string {
		rows, err := d.R.Query(query)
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
	var log []string
	for range 12 {
		ids := column("SELECT id FROM " + k.table + " ORDER BY id")
		var id, into int64
		if len(ids) > 0 {
			_, _ = fmt.Sscan(ids[r.IntN(len(ids))]+" "+ids[r.IntN(len(ids))], &id, &into)
		}
		var did string
		var err error
		switch op := r.IntN(7); {
		case op == 6:
			// A freed name is typed again, and is a value of its own.
			to := names[r.IntN(len(names))]
			did = "type " + to
			run(t, d, "DELETE FROM attribute_aliases WHERE name = '"+to+"'")
			_, err = store.New(d).Edit(ctx, editor, 4, k.add(to))
		case op <= 2:
			to := names[r.IntN(len(names))]
			did = fmt.Sprintf("rename %d to %s", id, to)
			_, _, err = s.Rename(ctx, admin, k.kind, id, to)
		case op == 3:
			did, err = fmt.Sprintf("delete %d", id), s.Delete(ctx, admin, k.kind, id)
		case op == 4:
			did, err = fmt.Sprintf("merge %d into %d", id, into), s.Merge(ctx, admin, k.kind, id, into)
		default:
			open := column(`SELECT batch FROM value_changes WHERE undone_at IS NULL AND action <> 'undo' ORDER BY id`)
			if len(open) == 0 {
				continue
			}
			i := r.IntN(len(open))
			did = fmt.Sprintf("undo change %d", i)
			_, err = s.Undo(ctx, admin, open[i])
		}
		log = append(log, fmt.Sprintf("%s: %v", did, err))
	}
	var deleted string
	if r.IntN(2) == 0 {
		if err := attrs.Delete(ctx, admin, k.kind, true); err != nil {
			t.Fatal(err)
		}
		deleted = column(`SELECT batch FROM attribute_changes`)[0]
	}
	all := column(`SELECT batch FROM value_changes ORDER BY id DESC`)
	for range 6 {
		batches := slices.DeleteFunc(slices.Clone(all), func(string) bool { return r.IntN(5) == 0 })
		// The attribute comes back with the group, or it does not.
		back := ""
		if r.IntN(4) > 0 {
			back = deleted
		}
		checkTogether(t, s, attrs, d, k.kind, batches, back)
		if t.Failed() {
			t.Fatalf("attribute deleted: %t\n%s", deleted != "", strings.Join(log, "\n"))
		}
	}
}

// checkTogether holds what is said of the batches, newest first, against undoing
// them after the deletion of their attribute under back, where there is one.
func checkTogether(t *testing.T, s *taxonomy.Service, attrs *attrchange.Service, d *db.DB, key string, batches []string, back string) {
	t.Helper()
	var why map[string]string
	var err error
	if back != "" {
		why, err = s.UndoableBringing(ctx, d.R, batches, []string{key})
	} else {
		why, err = s.UndoableTogether(ctx, d.R, batches)
	}
	if err != nil {
		t.Fatal(err)
	}
	// try undoes these in a transaction it gives up; done is whether it came as far as last.
	try := func(batches []string, last string) (done bool, err error) {
		err = d.Write(ctx, func(tx *sql.Tx) error {
			if back != "" {
				if _, err := attrs.UndoIn(ctx, tx, admin, back, false); err != nil {
					return err
				}
			}
			for _, b := range batches {
				if _, err := s.UndoIn(ctx, tx, admin, b); err != nil {
					return err
				}
			}
			done = true
			if last != "" {
				if _, err := s.UndoIn(ctx, tx, admin, last); err != nil {
					return err
				}
			}
			return errGiveUp
		})
		if errors.Is(err, errGiveUp) {
			err = nil
		}
		return done, err
	}
	var allowed []string
	for i, b := range batches {
		if why[b] == "" {
			allowed = append(allowed, b)
			continue
		}
		var standing bool
		if err := d.R.QueryRow(`SELECT EXISTS (SELECT 1 FROM value_changes WHERE batch = ? AND undone_at IS NULL AND action <> 'undo')`, b).Scan(&standing); err != nil {
			t.Fatal(err)
		}
		newer := slices.DeleteFunc(slices.Clone(batches[:i]), func(n string) bool { return why[n] != "" })
		if done, err := try(newer, b); standing && done && err == nil {
			t.Errorf("refused %q, yet change %d of %v is undone after the newer ones", why[b], i, why)
		}
	}
	if _, err := try(allowed, ""); err != nil {
		t.Errorf("allowed %d changes, but: %v", len(allowed), err)
	}
}
