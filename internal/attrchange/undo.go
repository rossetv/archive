package attrchange

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/store"
)

// Undo takes back the change recorded under batch and returns it. A change
// already undone is returned as it is. Undoing an add, or a put back, is a
// delete: where documents have values it needs confirm, and returns an
// *ImpactError without it. A change p may not reach is store.ErrNotFound.
func (s *Service) Undo(ctx context.Context, p authz.Principal, batch string, confirm bool) (Change, error) {
	var out Change
	var done bool
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) (err error) {
		out, done, err = s.undoIn(ctx, tx, p, set, batch, confirm)
		return err
	})
	if err != nil {
		return Change{}, err
	}
	if done {
		s.Committed()
	}
	return out, nil
}

// UndoIn is Undo in a transaction already open. The caller runs what Watch
// returns before committing, and Committed afterwards.
func (s *Service) UndoIn(ctx context.Context, tx *sql.Tx, p authz.Principal, batch string, confirm bool) (Change, error) {
	if err := admin(p); err != nil {
		return Change{}, err
	}
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return Change{}, err
	}
	out, _, err := s.undoIn(ctx, tx, p, set, batch, confirm)
	return out, err
}

// undoIn also reports whether there was anything left to undo.
func (s *Service) undoIn(ctx context.Context, tx *sql.Tx, p authz.Principal, set attributes.Set, batch string, confirm bool) (Change, bool, error) {
	c, err := s.scanChange(tx.QueryRowContext(ctx, selectChange+`WHERE c.batch = ?`, batch))
	if errors.Is(err, sql.ErrNoRows) {
		return Change{}, false, store.ErrNotFound
	}
	if err != nil {
		return Change{}, false, err
	}
	if !seesEverything(p) && (p.UserID == 0 || c.UserID != p.UserID) {
		return Change{}, false, store.ErrNotFound
	}
	if c.Undone && c.Action != actionUndo {
		return c.Change, false, nil
	}
	if err := s.undo(ctx, tx, p, set, c, confirm); err != nil {
		return Change{}, false, err
	}
	c.Undone, c.CanUndo = true, false
	return c.Change, true, nil
}

// UndoEditsIn undoes several saves of one attribute, in a transaction already
// open, as one recorded undo: each setting goes back to what it held before the
// first of them that changed it. It returns how many it took back. The caller
// does what UndoIn's does.
func (s *Service) UndoEditsIn(ctx context.Context, tx *sql.Tx, p authz.Principal, batches []string) (int, error) {
	if err := admin(p); err != nil {
		return 0, err
	}
	saves, err := s.entries(ctx, tx, batches)
	if err != nil {
		return 0, err
	}
	if len(saves) == 0 || len(saves) != len(batches) {
		return 0, store.ErrNotFound
	}
	gone := map[int64]bool{}
	var open []entry
	for _, c := range saves {
		switch {
		case !seesEverything(p) && (p.UserID == 0 || c.UserID != p.UserID):
			return 0, store.ErrNotFound
		case c.Action != actionEdit || c.attribute != saves[0].attribute:
			return 0, refuse("Only saves of one attribute’s settings can be undone as one.")
		case !c.Undone:
			open, gone[c.id] = append(open, c), true
		}
	}
	if len(open) == 0 {
		return 0, nil
	}
	f, err := readFacts(ctx, tx, open[len(open)-1].id)
	if err != nil {
		return 0, err
	}
	var old Patch
	ids := make([]int64, len(open))
	// Newest first, so that the oldest has the last word.
	for i, c := range open {
		// The names in between are never taken: only the oldest is brought back.
		if err := f.stops(c, gone, true); err != nil {
			return 0, err
		}
		old.takeFrom(c.Old)
		ids[i] = c.id
	}
	a := f.attribute(saves[0].attribute)
	if old.Name != nil {
		if err := free(f.set, a.ID, *old.Name); err != nil {
			return 0, err
		}
	}
	if err := s.unedit(ctx, tx, f.set, a, old); err != nil {
		return 0, err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE attribute_changes SET undone_at = ? WHERE id IN (SELECT value FROM json_each(?))`, s.now().Unix(), string(list)); err != nil {
		return 0, err
	}
	a.Name = open[len(open)-1].Name
	return len(open), s.record(ctx, tx, p, store.NewBatch(), actionUndo, a, nil, 0, nil, &Patch{Undid: actionEdit})
}

// takeFrom overwrites what of p an earlier edit has its own value for.
func (p *Patch) takeFrom(earlier Patch) {
	p.Name = cmp.Or(earlier.Name, p.Name)
	p.Rule = cmp.Or(earlier.Rule, p.Rule)
	p.On = cmp.Or(earlier.On, p.On)
	p.Unsure = cmp.Or(earlier.Unsure, p.Unsure)
	p.Everywhere = cmp.Or(earlier.Everywhere, p.Everywhere)
	p.Collections = cmp.Or(earlier.Collections, p.Collections)
	if earlier.OnRows != nil {
		p.OnRows, p.RowsFrom = earlier.OnRows, earlier.RowsFrom
	}
}

func (s *Service) undo(ctx context.Context, tx *sql.Tx, p authz.Principal, set attributes.Set, c entry, confirm bool) error {
	f, err := readFacts(ctx, tx, c.id)
	if err != nil {
		return err
	}
	if err := f.stops(c, nil, false); err != nil {
		return err
	}
	i := slices.IndexFunc(set, func(a attributes.Attribute) bool { return a.ID == c.attribute })
	a := set[i]
	undone := func() error {
		_, err := tx.ExecContext(ctx, `UPDATE attribute_changes SET undone_at = ? WHERE id = ?`, s.now().Unix(), c.id)
		return err
	}
	switch c.Action {
	case actionAdd, actionPutBack:
		if !seesEverything(p) {
			return &Refusal{Message: onlyWhoSeesAll, why: whyOther}
		}
		if !confirm {
			var held bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM documents WHERE id IN ("+carriers(a)+"))").Scan(&held); err != nil { //nolint:gosec // conditions are fixed text
				return err
			}
			if held {
				im, err := impact(ctx, tx, p, a)
				if err != nil {
					return err
				}
				return &ImpactError{Key: a.Key, Name: a.Name, Impact: im}
			}
		}
		// Recorded as a delete, which can be undone in turn.
		if err := s.delete(ctx, tx, p, a, &Patch{Undid: c.Action}); err != nil {
			return err
		}
		return undone()
	case actionEdit:
		if err := s.unedit(ctx, tx, set, a, c.Old); err != nil {
			return err
		}
	case actionDelete:
		if err := s.revive(ctx, tx, set, a); err != nil {
			return err
		}
	case actionMerge:
		if !seesEverything(p) {
			return &Refusal{Message: onlyWhoSeesAll, why: whyOther}
		}
		if err := s.unmergeAll(ctx, tx, set, a, c); err != nil {
			return err
		}
	}
	// What was deleted or merged takes its place on rows again, if it is free.
	if c.Action != actionEdit && c.Old.OnRows != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE attributes SET on_rows = 1 WHERE id = ?
			AND NOT EXISTS (SELECT 1 FROM attributes WHERE on_rows = 1)`, a.ID); err != nil {
			return err
		}
	}
	if err := undone(); err != nil {
		return err
	}
	var into *attributes.Attribute
	if c.into != 0 {
		into = &attributes.Attribute{ID: c.into, Name: c.Into}
	}
	a.Name = c.Name
	return s.record(ctx, tx, p, store.NewBatch(), actionUndo, a, into, c.Documents, nil, &Patch{Undid: c.Action})
}

// free refuses bringing back a name another attribute has now.
func free(set attributes.Set, id int64, name string) error {
	if other, ok := named(set, id, name); ok {
		return &Refusal{Message: fmt.Sprintf("Another attribute is called “%s” now. Rename it first.", other.Name), why: whyTaken}
	}
	return nil
}

// unedit puts back what an edit changed. One that would be a thirteenth on stays
// off.
func (s *Service) unedit(ctx context.Context, tx *sql.Tx, set attributes.Set, a attributes.Attribute, old Patch) error {
	if old.On != nil && *old.On && countOn(set) >= limits.AttributesOn {
		old.On = nil
	}
	rows := old.OnRows
	old.OnRows = nil
	if err := s.apply(ctx, tx, a, old); err != nil {
		return err
	}
	if rows == nil {
		return nil
	}
	// The place on rows goes back to whoever had it, unless another has it now.
	to := old.RowsFrom
	if *rows {
		to = a.ID
	} else if _, err := tx.ExecContext(ctx, `UPDATE attributes SET on_rows = 0 WHERE id = ?`, a.ID); err != nil {
		return err
	}
	var taken bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM attributes WHERE on_rows = 1 AND deleted_at IS NULL)`).Scan(&taken); err != nil || taken {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE attributes SET on_rows = 0 WHERE on_rows = 1`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE attributes SET on_rows = 1 WHERE id = ? AND deleted_at IS NULL`, to)
	return err
}

// revive shows a deleted attribute again, off where twelve are on already.
func (s *Service) revive(ctx context.Context, tx *sql.Tx, set attributes.Set, a attributes.Attribute) error {
	if _, err := tx.ExecContext(ctx, `UPDATE attributes SET deleted_at = NULL, merged_into = NULL, enabled = enabled AND ? WHERE id = ?`,
		countOn(set) < limits.AttributesOn, a.ID); err != nil {
		return err
	}
	return s.switched(ctx, tx, a)
}

func (s *Service) unmergeAll(ctx context.Context, tx *sql.Tx, set attributes.Set, from attributes.Attribute, c entry) error {
	i := slices.IndexFunc(set, func(a attributes.Attribute) bool { return a.ID == c.into })
	docs, err := unmerge(ctx, tx, from, set[i], c.Batch)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE history SET undone_at = ? WHERE batch = ? AND undone_at IS NULL`, s.now().Unix(), c.Batch); err != nil {
		return err
	}
	if err := store.Reindex(ctx, tx, docs); err != nil {
		return err
	}
	return s.revive(ctx, tx, set, from)
}
