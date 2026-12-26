package attrchange

import (
	"context"
	"database/sql"
	"errors"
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
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) error {
		c, err := s.scanChange(tx.QueryRowContext(ctx, selectChange+`WHERE c.batch = ?`, batch))
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		if err != nil {
			return err
		}
		if !seesEverything(p) && (p.UserID == 0 || c.UserID != p.UserID) {
			return store.ErrNotFound
		}
		out = c.Change
		switch {
		case c.Action == actionUndo:
			return refuse("An undo cannot be undone.")
		case c.Undone:
			return nil
		case !c.CanUndo:
			return refuse("This can no longer be undone: more than %d days have passed.", int(limits.AttributeUndo.Hours()/24))
		}
		done = true
		return s.undo(ctx, tx, p, set, c, confirm)
	})
	if err != nil {
		return Change{}, err
	}
	if done {
		out.Undone, out.CanUndo = true, false
		s.changed()
	}
	return out, nil
}

func (s *Service) undo(ctx context.Context, tx *sql.Tx, p authz.Principal, set attributes.Set, c entry, confirm bool) error {
	if err := later(ctx, tx, set, c); err != nil {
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
			return refuse(onlyWhoSeesAll)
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
		if err := s.delete(ctx, tx, p, a); err != nil {
			return err
		}
		return undone()
	case actionEdit:
		if a.DeletedAt != 0 {
			return refuse("“%s” is deleted. Bring it back in Activity first.", a.Name)
		}
		if err := s.unedit(ctx, tx, set, a, c.Old); err != nil {
			return err
		}
	case actionDelete:
		if err := s.revive(ctx, tx, set, a); err != nil {
			return err
		}
	case actionMerge:
		if !seesEverything(p) {
			return refuse(onlyWhoSeesAll)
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

// later refuses c while a later change to the same attribute still stands. A
// merge moved values alone, so it waits only for a later merge or delete of
// either of the two, and leaves an edit as it is.
func later(ctx context.Context, tx *sql.Tx, set attributes.Set, c entry) error {
	other := c.into
	if other == 0 {
		other = c.attribute
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT attribute_id FROM attribute_changes WHERE id > ?1 AND undone_at IS NULL AND action <> 'undo'
		AND (?4 <> ?5 OR action IN (?5, ?6))
		AND (attribute_id IN (?2, ?3) OR into_id IN (?2, ?3)) ORDER BY id DESC LIMIT 1`, c.id, c.attribute, other, c.Action, actionMerge, actionDelete).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) && c.Action == actionMerge {
		// A value of the kept one renamed away or removed since would leave the
		// merge's moves pointing at nothing.
		err = tx.QueryRowContext(ctx, `SELECT ?1 WHERE EXISTS (SELECT 1 FROM value_changes
			WHERE kind = ?2 AND action IN ('merge', 'delete') AND undone_at IS NULL AND at >= ?3)`, c.into, c.IntoKey, c.At.Unix()).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	i := slices.IndexFunc(set, func(a attributes.Attribute) bool { return a.ID == id })
	return refuse("Undo the later change to “%s” first.", set[i].Name)
}

// free refuses bringing back a name another attribute has now.
func free(set attributes.Set, id int64, name string) error {
	if other, ok := named(set, id, name); ok {
		return refuse("Another attribute is called “%s” now. Rename it first.", other.Name)
	}
	return nil
}

// unedit puts back what an edit changed. One that would be a thirteenth on stays
// off.
func (s *Service) unedit(ctx context.Context, tx *sql.Tx, set attributes.Set, a attributes.Attribute, old Patch) error {
	if old.Name != nil {
		if err := free(set, a.ID, *old.Name); err != nil {
			return err
		}
	}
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
	if a.DeletedAt == 0 || a.ClearedAt != 0 {
		return refuse("“%s” is not deleted.", a.Name)
	}
	if err := free(set, a.ID, a.Name); err != nil {
		return err
	}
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
