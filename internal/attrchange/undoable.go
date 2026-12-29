package attrchange

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/limits"
)

// What Undoable says of a change that cannot be undone.
const (
	whyLater = "Changed again later"
	whyNever = "Can't be undone"
)

var (
	undoDays = int(limits.AttributeUndo.Hours() / 24)
	whyOld   = fmt.Sprintf("Older than %d days", undoDays)
)

// Undoable gives each batch the reason its change cannot be undone now, "" where
// it can. Who is asking is not looked at: Undo still refuses what they may not do.
func (s *Service) Undoable(ctx context.Context, q querier, batches []string) (map[string]string, error) {
	return s.undoable(ctx, q, batches, false)
}

// UndoableTogether is Undoable for changes to be undone in one go, newest first:
// each is judged as those of them before it that can be undone will leave things.
func (s *Service) UndoableTogether(ctx context.Context, q querier, batches []string) (map[string]string, error) {
	return s.undoable(ctx, q, batches, true)
}

func (s *Service) undoable(ctx context.Context, q querier, batches []string, together bool) (map[string]string, error) {
	out := make(map[string]string, len(batches))
	for _, b := range batches {
		out[b] = whyNever
	}
	entries, err := s.entries(ctx, q, batches)
	if err != nil || len(entries) == 0 {
		return out, err
	}
	f, err := readFacts(ctx, q, entries[len(entries)-1].id)
	if err != nil {
		return nil, err
	}
	gone := map[int64]bool{}
	for _, c := range entries {
		var no *Refusal
		switch err := f.stops(c, gone, false); {
		case err == nil:
			out[c.Batch] = ""
			if together {
				gone[c.id] = true
				f.undoes(c)
			}
		case !errors.As(err, &no):
			return nil, err
		case no.why != "":
			out[c.Batch] = no.why
		}
	}
	return out, nil
}

// undoes leaves the set as the undo of c will, as far as stops reads it: the
// names and what is deleted.
func (f facts) undoes(c entry) {
	a := &f.set[slices.IndexFunc(f.set, func(a attributes.Attribute) bool { return a.ID == c.attribute })]
	switch c.Action {
	case actionAdd, actionPutBack:
		a.DeletedAt = c.At.Unix()
	case actionEdit:
		if c.Old.Name != nil {
			a.Name = *c.Old.Name
		}
	case actionDelete, actionMerge:
		a.DeletedAt = 0
	}
}

// entries are the changes recorded under the batches, newest first.
func (s *Service) entries(ctx context.Context, q querier, batches []string) ([]entry, error) {
	list, err := json.Marshal(batches)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, selectChange+`WHERE c.batch IN (SELECT value FROM json_each(?)) ORDER BY c.id DESC`, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []entry
	for rows.Next() {
		e, err := s.scanChange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// facts is what the rules of an undo read, for any number of changes.
type facts struct {
	set attributes.Set
	// later are the changes that still stand, newest first.
	later []entry
	// removals are when values of a list were last merged or deleted, by its key.
	removals map[string]int64
}

// readFacts reads the facts for changes recorded after the one with the id.
func readFacts(ctx context.Context, q querier, after int64) (facts, error) {
	f := facts{removals: map[string]int64{}}
	var err error
	if f.set, err = attributes.Load(ctx, q); err != nil {
		return f, err
	}
	rows, err := q.QueryContext(ctx, `SELECT id, attribute_id, COALESCE(into_id, 0), action, COALESCE(old, '{}') FROM attribute_changes
		WHERE id > ? AND undone_at IS NULL AND action <> 'undo' ORDER BY id DESC`, after)
	if err != nil {
		return f, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e entry
		var old string
		if err := rows.Scan(&e.id, &e.attribute, &e.into, &e.Action, &old); err != nil {
			return f, err
		}
		if err := json.Unmarshal([]byte(old), &e.Old); err != nil {
			return f, err
		}
		f.later = append(f.later, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return f, err
	}
	values, err := q.QueryContext(ctx, `SELECT kind, MAX(at) FROM value_changes
		WHERE action IN ('merge', 'delete') AND undone_at IS NULL GROUP BY kind`)
	if err != nil {
		return f, err
	}
	defer func() { _ = values.Close() }()
	for values.Next() {
		var kind string
		var at sql.NullInt64
		if err := values.Scan(&kind, &at); err != nil {
			return f, err
		}
		f.removals[kind] = at.Int64
	}
	return f, errors.Join(values.Err(), values.Close())
}

func (f facts) attribute(id int64) attributes.Attribute {
	return f.set[slices.IndexFunc(f.set, func(a attributes.Attribute) bool { return a.ID == id })]
}

// stops is the refusal an undo of c meets, or nil, taking the changes in gone as
// undone already. What depends on who asks is left to the undo. With anyName an
// edit's old name is not looked at.
func (f facts) stops(c entry, gone map[int64]bool, anyName bool) error {
	switch {
	case c.Action == actionUndo:
		return refuse("An undo cannot be undone.")
	case c.Undone:
		return refuse("This has been undone already.")
	case !c.CanUndo:
		return &Refusal{Message: fmt.Sprintf("This can no longer be undone: more than %d days have passed.", undoDays), why: whyOld}
	}
	if err := f.waits(c, gone); err != nil {
		return err
	}
	a := f.attribute(c.attribute)
	switch c.Action {
	case actionEdit:
		if a.DeletedAt != 0 {
			return refuse("“%s” is deleted. Bring it back in Activity first.", a.Name)
		}
		if c.Old.Name != nil && !anyName {
			return free(f.set, a.ID, *c.Old.Name)
		}
	case actionDelete, actionMerge:
		if a.DeletedAt == 0 || a.ClearedAt != 0 {
			return refuse("“%s” is not deleted.", a.Name)
		}
		return free(f.set, a.ID, a.Name)
	}
	return nil
}

// waits refuses c while a later change to the same attribute still stands. An
// edit waits only for later edits of the same settings, and for a delete or merge.
// A merge moved values alone, so it waits only for a later merge or delete of
// either of the two, and leaves an edit as it is.
func (f facts) waits(c entry, gone map[int64]bool) error {
	other := c.into
	if other == 0 {
		other = c.attribute
	}
	touches := func(id int64) bool { return id == c.attribute || id == other }
	refusal := func(id int64) error {
		return &Refusal{Message: fmt.Sprintf("Undo the later change to “%s” first.", f.attribute(id).Name), why: whyLater}
	}
	for _, l := range f.later {
		if l.id <= c.id || gone[l.id] || !touches(l.attribute) && !touches(l.into) {
			continue
		}
		removal := l.Action == actionMerge || l.Action == actionDelete
		sameSetting := l.Action == actionEdit && l.attribute == c.attribute && settings(l.Old)&settings(c.Old) != 0
		if !removal && (c.Action == actionMerge || c.Action == actionEdit && !sameSetting) {
			continue
		}
		return refusal(l.attribute)
	}
	// A value of the kept one renamed away or removed since would leave the
	// merge's moves pointing at nothing.
	if at, ok := f.removals[c.IntoKey]; c.Action == actionMerge && ok && at >= c.At.Unix() {
		return refusal(c.into)
	}
	return nil
}

// settings has a bit for each setting an edit changed, going by what was there before.
func settings(old Patch) int {
	var out int
	for i, changed := range []bool{old.Name != nil, old.Rule != nil, old.On != nil, old.Ask != nil,
		old.Everywhere != nil || old.Collections != nil, old.OnRows != nil} {
		if changed {
			out |= 1 << i
		}
	}
	return out
}
