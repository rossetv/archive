package mcp

import (
	"context"
	"fmt"
	"time"
)

// What Claude may change for one person in an hour. The app itself has no such caps.
const (
	listCap   = 60
	trashCap  = 200
	moveCap   = 200
	rereadCap = 300
)

func overCap(used, n, limit int, what string) error {
	if n == 0 || used+n <= limit {
		return nil
	}
	return badInput(fmt.Sprintf("Claude may %s %d in an hour and has used %d of them, so nothing was changed. "+
		"The Archive app has no such cap: the person can do this there, or ask again later.", what, limit, used))
}

// listsCapped refuses n more changes to the lists past the cap.
func (t *tools) listsCapped(ctx context.Context, n int) error {
	if !t.p.Admin() {
		return nil // the change itself is refused
	}
	used, err := t.Taxonomy.CountByClaude(ctx, t.p.UserID, t.now().Add(-time.Hour))
	if err != nil {
		return err
	}
	attribute, err := t.Attributes.CountByClaude(ctx, t.p.UserID, t.now().Add(-time.Hour))
	if err != nil {
		return err
	}
	return overCap(used+attribute, n, listCap, "make list changes (attribute changes, renames, merges, deletes and their undos), at most")
}

// The index of Claude's own changes, or SQLite would read all of the person's.
const countDone = `SELECT COUNT(*) FROM history INDEXED BY history_claude WHERE via_claude = 1 AND user_id = ? AND at >= ? AND field IN (?, ?)`

// done counts Claude's history entries of these fields for the person in the last hour.
func (t *tools) done(ctx context.Context, fields ...any) (int, error) {
	var n int
	err := t.DB.R.QueryRowContext(ctx, countDone,
		append([]any{t.p.UserID, t.now().Add(-time.Hour).Unix()}, fields...)...).Scan(&n)
	return n, err
}

func (t *tools) movesCapped(ctx context.Context, m moves) error {
	if n := len(m.trash); n > 0 {
		used, err := t.done(ctx, "trash", "trash")
		if err != nil {
			return err
		}
		if err := overCap(used, n, trashCap, "move documents to the Trash, at most"); err != nil {
			return err
		}
	}
	if n := len(m.moved); n > 0 {
		used, err := t.done(ctx, "collection", "restored")
		if err != nil {
			return err
		}
		return overCap(used, n, moveCap, "move or restore documents, at most")
	}
	return nil
}

func (t *tools) rereadsCapped(ctx context.Context, n int) error {
	used, err := t.done(ctx, "reread", "reclassify")
	if err != nil {
		return err
	}
	return overCap(used, n, rereadCap, "have documents read or classified again, at most")
}
