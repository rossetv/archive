package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/authz"
)

// moves is what one call would do to documents that a person may want to stop:
// put them in the Trash, or bring them where other people read.
type moves struct {
	trash int
	// moved go to another collection or out of the Trash; shared are those of
	// them that arrive where others read.
	moved  int
	shared int
	// how reads "move", "restore" or "bring back"; into is the one collection
	// moved into, where there is one.
	how, into string
}

// mayMove asks about or refuses moves past askAfter. When the result is nil and
// there is no error the call may go on, and calls done once the change is made.
func (t *tools) mayMove(ctx context.Context, tool string, args any, m moves) (res *sdk.CallToolResult, done func(), err error) {
	if err := t.movesCapped(ctx, m); err != nil {
		return nil, nil, err
	}
	was := t.g.counted(t.p.UserID, t.now())
	overTrash := m.trash > 0 && was.trashed+m.trash > askAfter
	overShared := m.shared > 0 && was.shared+m.shared > askAfter
	now := tally{was.trashed + m.trash, was.shared + m.shared, was.from}
	done = func() { t.g.count(t.p.UserID, now) }
	if !overTrash && !overShared {
		return nil, done, nil
	}
	if !canAsk(ctx) {
		if overShared {
			return nil, nil, badInput(fmt.Sprintf("Claude may move or restore at most %d documents a day into collections other people read without the person's yes, "+
				"and this app cannot ask them. Nothing was changed: the person can do this in Archive now, or Claude can tomorrow.", askAfter))
		}
		return nil, done, nil
	}
	var words []string
	if overTrash {
		words = append(words, fmt.Sprintf("Claude wants to move %s to the Trash. In the last day, since you last said yes, it has moved %d there. You can undo this in Activity.",
			counted(m.trash), was.trashed))
	}
	if overShared {
		where := "collections that other people read"
		if m.into != "" {
			where = shown(m.into) + ", which other people read"
		}
		words = append(words, fmt.Sprintf("Claude wants to %s %s into %s. In the last day, since you last said yes, it has put %d where others read. What they read cannot be taken back.",
			m.how, counted(m.shared), where, was.shared))
		now.shared = 0
	}
	if overTrash {
		now.trashed = 0
	}
	res, err = t.consent(ctx, tool, args, strings.Join(words, " "))
	return res, done, err
}

// readByOthers reports whether someone else can view the collection's documents.
func (t *tools) readByOthers(ctx context.Context, collection int64) (bool, error) {
	var yes bool
	err := t.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users u WHERE u.id <> ? AND u.disabled = 0
		AND EXISTS (SELECT 1 FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = u.id AND g.perms & ? <> 0)
		AND EXISTS (SELECT 1 FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = u.id
			AND (g.all_collections OR EXISTS (SELECT 1 FROM group_collections c WHERE c.group_id = g.id AND c.collection_id = ?))))`,
		t.p.UserID, int64(authz.View), collection).Scan(&yes)
	return yes, err
}

// where counts, of the documents among ids that the person sees in that place,
// those for which keep holds of their collection.
func (t *tools) where(ctx context.Context, which authz.Which, ids []int64, keep func(collection int64) (bool, error)) (int, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	vis, args := authz.Visible(t.p, "d", which)
	//nolint:gosec // vis is built by authz.Visible and binds its values
	rows, err := t.DB.R.QueryContext(ctx, "SELECT d.collection_id FROM documents d WHERE d.id IN (SELECT value FROM json_each(?)) AND "+vis,
		append([]any{string(list)}, args...)...)
	if err != nil {
		return 0, err
	}
	var cols []int64
	for rows.Next() {
		var c sql.NullInt64
		if err := rows.Scan(&c); err != nil {
			_ = rows.Close()
			return 0, err
		}
		cols = append(cols, c.Int64)
	}
	// Closed first: keep reads on the same pool.
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	n := 0
	for _, c := range cols {
		ok, err := keep(c)
		if err != nil {
			return 0, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// trashing is the moves of a call that puts ids in the Trash. Without the right
// to, there are none: the store then refuses the call.
func (t *tools) trashing(ctx context.Context, ids []int64) (m moves, err error) {
	if !t.p.Has(authz.Trash) {
		return m, nil
	}
	m.trash, err = t.where(ctx, authz.Live, ids, func(int64) (bool, error) { return true, nil })
	return m, err
}

// refiling is the moves of a call that puts ids in the collection to.
func (t *tools) refiling(ctx context.Context, ids []int64, to int64) (m moves, err error) {
	m.how = "move"
	if !t.p.Has(authz.Edit) || t.checkCollection(ctx, to) != nil {
		return m, nil
	}
	m.moved, err = t.where(ctx, authz.Live, ids, func(from int64) (bool, error) { return from != to, nil })
	if err != nil {
		return m, err
	}
	shared, err := t.readByOthers(ctx, to)
	if err != nil || !shared {
		return m, err
	}
	m.shared = m.moved
	if err := t.DB.R.QueryRowContext(ctx, "SELECT name FROM collections WHERE id = ?", to).Scan(&m.into); err != nil {
		return m, err
	}
	return m, nil
}

// restoring is the moves of a call that takes ids out of the Trash.
func (t *tools) restoring(ctx context.Context, ids []int64) (m moves, err error) {
	m.how = "restore"
	if !t.p.Has(authz.Restore) {
		return m, nil
	}
	if m.moved, err = t.where(ctx, authz.InTrash, ids, func(int64) (bool, error) { return true, nil }); err != nil {
		return m, err
	}
	m.shared, err = t.where(ctx, authz.InTrash, ids, func(c int64) (bool, error) { return t.readByOthers(ctx, c) })
	return m, err
}

// undoing is the moves of undoing a batch or one history entry: what it would
// take out of the Trash or put back in an earlier collection where others read.
// No hourly cap holds back taking a change back.
func (t *tools) undoing(ctx context.Context, batch string, entry int64) (moves, error) {
	m := moves{how: "bring back"}
	rows, err := t.DB.R.QueryContext(ctx, `SELECT h.document_id, h.field, COALESCE(CASE WHEN json_valid(h.old) THEN h.old ->> 'id' END, 0)
		FROM history h WHERE (h.batch = ? OR h.id = ?) AND h.undone_at IS NULL AND h.field IN ('trash', 'collection')`, sql.NullString{String: batch, Valid: batch != ""}, entry)
	if err != nil {
		return m, err
	}
	var trashed []int64
	back := map[int64][]int64{} // documents by the collection they would return to
	for rows.Next() {
		var doc, was int64
		var field string
		if err := rows.Scan(&doc, &field, &was); err != nil {
			_ = rows.Close()
			return m, err
		}
		if field == "trash" {
			trashed = append(trashed, doc)
		} else {
			back[was] = append(back[was], doc)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return m, err
	}
	out, err := t.restoring(ctx, trashed)
	if err != nil {
		return m, err
	}
	m.shared = out.shared
	for to, ids := range back {
		r, err := t.refiling(ctx, ids, to)
		if err != nil {
			return m, err
		}
		m.shared += r.shared
	}
	return m, nil
}
