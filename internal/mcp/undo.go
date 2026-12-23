package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/authz"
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
}

// undoing is the moves of undoing a batch or one history entry. Taking back what
// Claude did for this person is none: it only puts things where they were.
func (t *tools) undoing(ctx context.Context, batch string, entry int64) (m moves, err error) {
	rows, err := t.DB.R.QueryContext(ctx, `SELECT h.id, h.document_id, h.field, h.old, COALESCE(h.user_id, 0), h.via_claude, COALESCE(NULLIF(u.name, ''), u.email, '')
		FROM history h LEFT JOIN users u ON u.id = h.user_id
		WHERE (h.batch = ? OR h.id = ?) AND h.undone_at IS NULL AND NOT (h.via_claude = 1 AND h.user_id IS ?) ORDER BY h.id`,
		sql.NullString{String: batch, Valid: batch != ""}, entry, t.p.UserID)
	if err != nil {
		return m, err
	}
	defer rows.Close() //nolint:errcheck // read-only
	var all []undone
	var by string // a batch is one person's
	for rows.Next() {
		var h undone
		var user int64
		var via bool
		var name string
		if err := rows.Scan(&h.id, &h.doc, &h.field, &h.old, &user, &via, &name); err != nil {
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
	m.undoes = fmt.Sprintf("Claude wants to undo a change %s made to %s%s: %s.", by, them, list, comesBack(open, len(docs) == 1))
	if n := len(m.shared); n > 0 {
		what := "it"
		if len(docs) > 1 {
			what = fmt.Sprintf("%d of them", n)
		}
		m.undoes += " Other people will be able to read " + what + "."
	}
	return m, nil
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
func comesBack(entries []undone, one bool) string {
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
			if !one {
				fields = append(fields, h.field)
			} else if was := oldWords(h.old); was != "" {
				parts = append(parts, "its "+h.field+pick(h.field != "tags", " goes", " go")+" back to "+was)
			} else {
				parts = append(parts, pick(h.field != "tags", "its "+h.field+" is cleared", "its tags are cleared"))
			}
		}
	}
	if len(fields) > 0 {
		parts = append(parts, "they get back their earlier "+few(fields))
	}
	return strings.Join(parts, ", ")
}

func pick(one bool, singular, plural string) string {
	if one {
		return singular
	}
	return plural
}

// oldWords shows the value a history entry recorded, or nothing for none.
func oldWords(old sql.NullString) string {
	var text string
	if json.Unmarshal([]byte(old.String), &text) == nil {
		if text == "" {
			return ""
		}
		return shown(text)
	}
	var list []recorded
	if json.Unmarshal([]byte(old.String), &list) != nil {
		list = []recorded{oldValue(old)}
	}
	var names []string
	for _, v := range list {
		if v.Name != "" {
			names = append(names, shown(v.Name))
		}
	}
	return few(names)
}
