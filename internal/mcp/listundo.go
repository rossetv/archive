package mcp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/rossetv/archive/internal/taxonomy"
)

// changedOut answers a change to a list; its batch is what undoes it.
type changedOut struct {
	OK    bool   `json:"ok"`
	Batch string `json:"batch,omitempty"`
}

type listUndoneOut struct {
	Notice        string `json:"notice"`
	OK            bool   `json:"ok"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Restored      int    `json:"restored"`
	Skipped       int    `json:"skipped"`
	OutOfReach    int    `json:"out_of_reach"`
	AlreadyUndone bool   `json:"already_undone"`
}

// lastList is the person's newest list change made by Claude.
func (t *tools) lastList(ctx context.Context) (batch string, err error) {
	err = t.DB.R.QueryRowContext(ctx, "SELECT batch FROM value_changes WHERE user_id = ? AND via_claude = 1 ORDER BY id DESC LIMIT 1", t.p.UserID).Scan(&batch)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return batch, err
}

// madeSince is the batch of a list change recorded after before, or nothing.
// The change is made: a failure to read it must not lose the answer.
func (t *tools) madeSince(ctx context.Context, before string) string {
	batch, err := t.lastList(ctx)
	if err != nil {
		slog.Error("mcp: read the change's batch", "err", err)
	}
	if batch == before {
		return ""
	}
	return batch
}

func (t *tools) isList(ctx context.Context, batch string) (yes bool, err error) {
	err = t.DB.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM value_changes WHERE batch = ?)", batch).Scan(&yes)
	return yes, err
}

func (t *tools) undoList(ctx context.Context, batch string) (any, error) {
	if err := t.listsCapped(ctx); err != nil {
		return nil, err
	}
	u, err := t.Taxonomy.Undo(ctx, t.p, batch)
	var later *taxonomy.LaterChangeError
	var taken *taxonomy.NameTakenError
	switch {
	case errors.As(err, &later):
		return nil, badInput(laterFirst(later.Later))
	case errors.As(err, &taken):
		return nil, badInput("another value is now called " + shown(taken.Name) + ", so this cannot be undone")
	case errors.Is(err, taxonomy.ErrNotUndoable):
		return nil, badInput("an undo cannot be undone")
	case err != nil:
		return nil, err
	}
	c := u.Change
	if !u.AlreadyUndone {
		t.logValueChange(ctx, c.Kind, "undo", 0, map[string]any{"name": c.OldName})
	}
	return listUndoneOut{Notice: untrustedNotice, OK: true, Kind: c.Kind, Name: c.OldName,
		Restored: u.Restored, Skipped: u.Skipped, OutOfReach: u.OutOfReach, AlreadyUndone: u.AlreadyUndone}, nil
}

// laterFirst names the change to undo first, without names the person may not hear.
func laterFirst(c taxonomy.Change) string {
	if c.Batch == "" {
		return "a later change has to be undone first, by whoever made it"
	}
	what := fmt.Sprintf("the merge of %s into %s", shown(c.OldName), shown(c.NewName))
	switch c.Action {
	case taxonomy.ActionRename:
		what = fmt.Sprintf("the rename of %s to %s", shown(c.OldName), shown(c.NewName))
	case taxonomy.ActionDelete:
		what = "the deleting of " + shown(c.OldName)
	}
	return "undo " + what + " first (batch " + c.Batch + ")"
}
