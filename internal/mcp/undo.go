package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/money"
	"github.com/rossetv/archive/internal/store"
)

// madeBy names who made a change, to the person asked about undoing it.
func (t *tools) madeBy(user int64, viaClaude bool, name string) string {
	switch {
	case user == 0:
		return "Archive"
	case viaClaude:
		return "Claude, for " + shown(name) + ","
	case user == t.p.UserID:
		return "you"
	}
	return shown(name)
}

// undone is one entry of a document's history that an undo would take back.
type undone struct {
	id, doc int64
	field   string
	old     sql.NullString
	new     sql.NullString
	chosen  bool // a person had chosen the field before the entry
}

// undoing is the moves of undoing a batch or one history entry. Of what Claude
// did for this person, only what the undo brings where others read counts.
func (t *tools) undoing(ctx context.Context, batch string, entry int64) (m moves, err error) {
	rows, err := t.DB.R.QueryContext(ctx, `SELECT h.id, h.document_id, h.field, h.old, COALESCE(h.user_id, 0), h.via_claude, COALESCE(NULLIF(u.name, ''), u.email, ''), h.via_claude = 1 AND h.user_id IS ?, h.new, h.was_set IS 1
		FROM history h LEFT JOIN users u ON u.id = h.user_id
		WHERE (h.batch = ? OR h.id = ?) AND h.undone_at IS NULL ORDER BY h.id`,
		t.p.UserID, sql.NullString{String: batch, Valid: batch != ""}, entry)
	if err != nil {
		return m, err
	}
	defer rows.Close() //nolint:errcheck // read-only
	var all []undone
	// A batch is one person's.
	var by string
	var own bool
	for rows.Next() {
		var h undone
		var user int64
		var via bool
		var name string
		if err := rows.Scan(&h.id, &h.doc, &h.field, &h.old, &user, &via, &name, &own, &h.new, &h.chosen); err != nil {
			return m, err
		}
		all, by = append(all, h), t.madeBy(user, via, name)
	}
	// Closed first: what follows reads on the same pool.
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return m, err
	}
	open, err := t.undoable(ctx, all)
	if err != nil || len(open) == 0 {
		return m, err
	}
	if own {
		return t.sharingAgain(ctx, open)
	}
	var docs, trashed []int64
	back := map[int64][]int64{} // documents by the collection they would return to
	for _, h := range open {
		docs = append(docs, h.doc)
		switch h.field {
		case "trash":
			trashed = append(trashed, h.doc)
		case "collection":
			to := oldValue(h.old).ID
			back[to] = append(back[to], h.doc)
		}
	}
	slices.Sort(docs)
	docs = slices.Compact(docs)
	if m, err = t.restoring(ctx, trashed); err != nil {
		return m, err
	}
	for to, ids := range back {
		r, err := t.refiling(ctx, ids, to)
		if err != nil {
			return m, err
		}
		m.moved, m.shared = append(m.moved, r.moved...), append(m.shared, r.shared...)
	}
	slices.Sort(m.moved)
	slices.Sort(m.shared)
	them, list, err := t.naming(ctx, docs)
	if err != nil {
		return m, err
	}
	if list != "" {
		list = " (" + list + ")"
	}
	words, err := t.comesBack(ctx, open, len(docs) == 1)
	if err != nil {
		return m, err
	}
	m.undoes = fmt.Sprintf("Claude wants to undo a change %s made to %s%s: %s.", by, them, list, words)
	if n := len(m.shared); n > 0 {
		what := "it"
		if len(docs) > 1 {
			what = fmt.Sprintf("%d of them", n)
		}
		m.undoes += " Other people will be able to read " + what + "."
	}
	return m, nil
}

// sharingAgain is the moves of Claude undoing its own entries.
func (t *tools) sharingAgain(ctx context.Context, own []undone) (m moves, err error) {
	m.how = "bring back"
	var entries []int64
	for _, h := range own {
		entries = append(entries, h.id)
	}
	shares, err := t.Store.SharesAgain(ctx, t.p, entries)
	if err != nil {
		return m, err
	}
	to := map[string]bool{}
	var others []undone // the details that go back with it
	for _, h := range own {
		if h.field != "collection" && h.field != "trash" {
			others = append(others, h)
			m.changed = append(m.changed, h.doc)
		}
		if !shares[h.id] {
			continue
		}
		m.shared = append(m.shared, h.doc)
		m.into = "" // the Trash does not say where a document returns to
		if h.field == "collection" {
			m.into, err = t.collectionName(ctx, oldValue(h.old).ID)
			if err != nil {
				return m, err
			}
		}
		to[m.into] = true
	}
	if len(to) > 1 {
		m.into = ""
	}
	slices.Sort(m.shared)
	m.moved = m.shared
	slices.Sort(m.changed)
	m.changed = slices.Compact(m.changed)
	back, err := t.comesBack(ctx, others, len(m.changed) == 1)
	m.lose = [2]string{"change ", ": " + back}
	return m, err
}

// undoable keeps the entries on documents the person sees that their history
// offers to undo; the store refuses the others.
func (t *tools) undoable(ctx context.Context, all []undone) ([]undone, error) {
	var docs []int64
	for _, h := range all {
		docs = append(docs, h.doc)
	}
	sees := map[int64]bool{}
	for _, which := range []authz.Which{authz.Live, authz.InTrash} {
		found, err := t.seen(ctx, which, docs, "1")
		if err != nil {
			return nil, err
		}
		for _, d := range found {
			sees[d.id] = true
		}
	}
	var out []undone
	for _, h := range all {
		if !sees[h.doc] {
			continue
		}
		ok, err := t.Store.OffersUndo(ctx, t.p, []int64{h.id})
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, h)
		}
	}
	return out, nil
}

type recorded struct {
	ID      int64
	Name    string
	Waiting bool
}

func oldValue(old sql.NullString) (v recorded) {
	_ = json.Unmarshal([]byte(old.String), &v)
	return v
}

// comesBack says what undoing the entries puts back, on one document or many.
func (t *tools) comesBack(ctx context.Context, entries []undone, one bool) (string, error) {
	// Every one of them: the history these entries are from names them already.
	set, err := attributes.Load(ctx, t.DB.R)
	if err != nil {
		return "", err
	}
	var parts, fields []string
	seen := map[string]bool{}
	for _, h := range entries {
		if seen[h.field] {
			continue
		}
		seen[h.field] = true
		switch h.field {
		case "trash":
			parts = append(parts, pick(one, "it comes out of the Trash", "they come out of the Trash"))
		case "confirmed":
			parts = append(parts, pick(one, "it needs a look again", "they need a look again"))
		case "collection":
			switch v := oldValue(h.old); {
			case !one:
				parts = append(parts, "they go back to the collections they were in")
			case v.Waiting || v.Name == "":
				parts = append(parts, "it waits for its collection again")
			default:
				parts = append(parts, "it goes back to "+shown(v.Name))
			}
		default:
			if one && store.SamePeople(h.field, h.old, h.new) {
				// With the mark there before, the entry took an answer back.
				parts = append(parts, "its people stay as they are, and the AI may "+pick(h.chosen, "not change them", "name them again"))
				break
			}
			if !one {
				fields = append(fields, noun(set, h.field))
				break
			}
			a, _ := set.ByKey(attributes.KeyOfHistoryField(h.field))
			list := a.Kind == attributes.Several
			back := h.old
			var err error
			if list {
				if back, err = t.Store.ListAfterUndo(ctx, t.p, h.id); err != nil {
					return "", err
				}
			}
			was, err := t.oldWords(ctx, a, back)
			if err != nil {
				return "", err
			}
			// The first four go by a plain word, in the plural where they hold several.
			word := noun(set, h.field)
			if was != "" {
				parts = append(parts, "its "+word+pick(list, " go", " goes")+" back to "+was)
			} else {
				parts = append(parts, "its "+word+pick(list, " are", " is")+" cleared")
			}
		}
	}
	if len(fields) > 0 {
		parts = append(parts, "they get back their earlier "+every(fields))
	}
	return strings.Join(parts, ", "), nil
}

func pick(one bool, singular, plural string) string {
	if one {
		return singular
	}
	return plural
}

// oldWords shows the value of a that a history entry recorded, or nothing for
// none. a is the zero attribute where the entry is of the title or the date.
func (t *tools) oldWords(ctx context.Context, a attributes.Attribute, old sql.NullString) (string, error) {
	if a.Kind == attributes.Amount {
		var v struct {
			Amount   int64
			Currency string
		}
		if !old.Valid || old.String == "null" || json.Unmarshal([]byte(old.String), &v) != nil {
			return "", nil
		}
		return shown(money.Format(v.Amount, v.Currency)), nil
	}
	var text string
	if json.Unmarshal([]byte(old.String), &text) == nil {
		if text == "" {
			return "", nil
		}
		return shown(text), nil
	}
	var list []recorded
	if json.Unmarshal([]byte(old.String), &list) != nil {
		list = []recorded{oldValue(old)}
	}
	var names []string
	for _, v := range list {
		if v.Name == "" {
			continue
		}
		// An account's entry holds the document's own ID, not its name.
		if a.Kind == attributes.ID {
			names = append(names, shown(v.Name))
			continue
		}
		called, err := t.called(ctx, a, v.ID, v.Name)
		if err != nil {
			return "", err
		}
		names = append(names, called)
	}
	return few(names), nil
}
