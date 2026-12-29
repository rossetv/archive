package attrchange_test

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
)

var errGiveUp = errors.New("give it up")

// Adds, renames, rules, deletions, merges and undos in any order, then any
// choice of them: what UndoableTogether allows of it can be undone in one
// transaction, and what it refuses cannot be undone after the newer ones.
func TestWhatIsAllowedOfSeveralAttributeChangesIsWhatUndoingThemDoes(t *testing.T) {
	// Seeds that each fail without some part of the judging.
	for _, seed := range []uint64{1, 4, 8, 16, 34, 35} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			r := rand.New(rand.NewPCG(seed, 0))
			log := w.shuffle(r)
			all := strings.Split(w.rows(`SELECT batch FROM attribute_changes ORDER BY id DESC`), "; ")
			for range 6 {
				w.together(slices.DeleteFunc(slices.Clone(all), func(string) bool { return r.IntN(5) == 0 }))
				if t.Failed() {
					t.Fatal(strings.Join(log, "\n"))
				}
			}
		})
	}
}

// shuffle makes a history of changes to a few attributes that fight over a few
// names, and says what it did.
func (w *world) shuffle(r *rand.Rand) (log []string) {
	names := []string{"Hue", "Tone", "Tint", "Shade"}
	name := func() string { return names[r.IntN(len(names))] }
	for range 12 {
		w.clock = w.clock.Add(1e9)
		var keys []string
		if k := w.rows(`SELECT key FROM attributes WHERE builtin IS NULL AND deleted_at IS NULL ORDER BY id`); k != "" {
			keys = strings.Split(k, "; ")
		}
		var key, other string
		if len(keys) > 0 {
			key, other = keys[r.IntN(len(keys))], keys[r.IntN(len(keys))]
		}
		var did string
		var err error
		switch op := r.IntN(8); {
		case op == 0 || key == "":
			did = "add " + name()
			_, err = w.s.Add(ctx, admin, attrchange.New{Name: strings.TrimPrefix(did, "add "), Kind: attributes.Text, Rule: "Any."})
		case op <= 2:
			to := name()
			did = "rename " + key + " to " + to
			_, err = w.s.Edit(ctx, admin, key, attrchange.Patch{Name: &to})
		case op == 3:
			did = "rule of " + key
			_, err = w.s.Edit(ctx, admin, key, attrchange.Patch{Rule: ptr(fmt.Sprintf("Rule %d.", r.IntN(100)))})
		case op == 4:
			did, err = "delete "+key, w.s.Delete(ctx, admin, key, true)
		case op == 5:
			did = "merge " + key + " into " + other
			_, err = w.s.Merge(ctx, admin, key, other)
		default:
			changes := strings.Split(w.rows(`SELECT batch FROM attribute_changes WHERE undone_at IS NULL AND action <> 'undo' ORDER BY id`), "; ")
			i := r.IntN(len(changes))
			did = fmt.Sprintf("undo change %d", i)
			_, err = w.s.Undo(ctx, admin, changes[i], true)
		}
		log = append(log, fmt.Sprintf("%s: %v", did, err))
	}
	return log
}

// together checks UndoableTogether of the batches, newest first, against undoing them.
func (w *world) together(batches []string) {
	w.t.Helper()
	why, err := w.s.UndoableTogether(ctx, w.d.R, batches)
	if err != nil {
		w.t.Fatal(err)
	}
	var allowed []string
	for i, b := range batches {
		if why[b] == "" {
			allowed = append(allowed, b)
			continue
		}
		if w.rows(`SELECT COUNT(*) FROM attribute_changes WHERE batch = '`+b+`' AND undone_at IS NULL AND action <> 'undo'`) == "0" {
			continue
		}
		newer := slices.DeleteFunc(slices.Clone(batches[:i]), func(n string) bool { return why[n] != "" })
		if done, err := w.tryUndo(newer, b); done && err == nil {
			w.t.Errorf("refused %q, yet change %d of %v is undone after the newer ones", why[b], i, why)
		}
	}
	if _, err := w.tryUndo(allowed, ""); err != nil {
		w.t.Errorf("undoing what was allowed: %v of %v", err, why)
	}
}

// tryUndo undoes the batches, newest first, and then last where there is one, in
// a transaction it gives up. done is whether it came as far as last.
func (w *world) tryUndo(batches []string, last string) (done bool, err error) {
	w.t.Helper()
	err = w.d.Write(ctx, func(tx *sql.Tx) error {
		for _, b := range batches {
			if _, err := w.s.UndoIn(ctx, tx, admin, b, true); err != nil {
				return err
			}
		}
		done = true
		if last != "" {
			if _, err := w.s.UndoIn(ctx, tx, admin, last, true); err != nil {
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
