package mcp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/taxonomy"
)

// changedOut answers a change to a list; its batch is what undoes it.
type changedOut struct {
	OK      bool   `json:"ok"`
	Batch   string `json:"batch,omitempty"`
	Message string `json:"message,omitempty"`
}

type listUndoneOut struct {
	Notice        string `json:"notice"`
	OK            bool   `json:"ok"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Restored      *int   `json:"restored,omitempty"`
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

// between joins the batches of one call, each a list change of its own.
const between = "+"

// listBatches are the list changes batch stands for, or none.
func (t *tools) listBatches(ctx context.Context, batch string) ([]string, error) {
	all := strings.Split(batch, between)
	if len(all) > listMost {
		return nil, nil
	}
	for _, b := range all {
		var yes bool
		if err := t.DB.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM value_changes WHERE batch = ?)", b).Scan(&yes); err != nil || !yes {
			return nil, err
		}
	}
	return all, nil
}

// undoLists takes back the list changes of one call, the last made first.
func (t *tools) undoLists(ctx context.Context, in undoIn, batches []string) (any, error) {
	// Before anything names a value of theirs.
	if err := t.usableLists(ctx, batches); err != nil {
		return nil, err
	}
	if err := t.listsCapped(ctx, len(batches)); err != nil {
		return nil, err
	}
	if foreign, err := t.othersLists(ctx, batches); err != nil {
		return nil, err
	} else if len(foreign) > 0 {
		if !canAsk(ctx) {
			return nil, badInput(notYours)
		}
		words := "Claude wants to undo " + strings.Join(foreign, "; ") + "."
		if res, err := t.consent(ctx, "undo", in, foreign, words); res != nil || err != nil {
			return res, err
		}
	}
	var out listsUndoneOut
	for _, batch := range slices.Backward(batches) {
		u, err := t.undoList(ctx, batch)
		switch {
		case err != nil && len(out.Changes) == 0:
			return nil, err
		case err != nil:
			out.Message = "stopped part way: " + errorText("undo", err)
			return out, nil
		case len(batches) == 1:
			return u, nil
		}
		out.Notice, out.Changes = untrustedNotice, append(out.Changes, u)
	}
	out.OK = true
	return out, nil
}

// usableLists refuses the undo of changes to a list whose attribute is off or
// deleted.
func (t *tools) usableLists(ctx context.Context, batches []string) error {
	set, err := t.attrs(ctx)
	if err != nil {
		return err
	}
	for _, batch := range batches {
		var kind string
		if err := t.DB.R.QueryRowContext(ctx, "SELECT kind FROM value_changes WHERE batch = ? LIMIT 1", batch).Scan(&kind); err != nil {
			return err
		}
		if a, ok := set.ByKey(kind); ok {
			if err := usable(a); err != nil {
				return err
			}
		}
	}
	return nil
}

type listsUndoneOut struct {
	Notice  string          `json:"notice"`
	OK      bool            `json:"ok"`
	Changes []listUndoneOut `json:"changes"`
	Message string          `json:"message,omitempty"`
}

// othersLists says what each of the changes that Claude did not make for this
// person was. One already undone is left out: nothing more happens to it.
func (t *tools) othersLists(ctx context.Context, batches []string) ([]string, error) {
	if !t.p.Admin() {
		return nil, nil // the undo itself is refused
	}
	known, err := t.Taxonomy.Changes(ctx, t.p, false, 0)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, batch := range batches {
		i := slices.IndexFunc(known, func(c taxonomy.Change) bool { return c.Batch == batch })
		if i < 0 {
			out = append(out, "a change to a list that someone else made")
			continue
		}
		c := known[i]
		if c.ViaClaude && c.UserID == t.p.UserID || c.Undone || c.Action == taxonomy.ActionUndo || c.Action == taxonomy.ActionSplit {
			continue
		}
		words := fmt.Sprintf("a change %s made: %s", t.madeBy(c.UserID, c.ViaClaude, c.Who), changeWords(c))
		// The count holds documents then in the Trash.
		if attrchange.SeesTrash(t.p) {
			words += " (" + counted(c.Documents) + ")"
		}
		out = append(out, words)
	}
	return out, nil
}

func (t *tools) undoList(ctx context.Context, batch string) (out listUndoneOut, err error) {
	u, err := t.Taxonomy.Undo(ctx, t.p, batch)
	var later *taxonomy.LaterChangeError
	var taken *taxonomy.NameTakenError
	switch {
	case errors.As(err, &later):
		return out, badInput(laterFirst(later.Later))
	case errors.As(err, &taken):
		return out, badInput("another value is now called " + shown(taken.Name) + ", so this cannot be undone")
	case errors.Is(err, taxonomy.ErrNotUndoable):
		return out, badInput("an undo cannot be undone")
	case err != nil:
		return out, err
	}
	c := u.Change
	if !u.AlreadyUndone {
		t.logValueChange(ctx, c.Kind, "undo", 0, map[string]any{"name": c.OldName})
	}
	out = listUndoneOut{Notice: untrustedNotice, OK: true, Kind: c.Kind, Name: c.OldName,
		Skipped: u.Skipped, OutOfReach: u.OutOfReach, AlreadyUndone: u.AlreadyUndone}
	// Without the Trash, none seen is not none restored, so it is left unsaid.
	if u.Restored > 0 || attrchange.SeesTrash(t.p) {
		out.Restored = &u.Restored
	}
	return out, nil
}

// laterFirst names the change to undo first, without names the person may not hear.
func laterFirst(c taxonomy.Change) string {
	if c.Batch == "" {
		return "a later change has to be undone first, by whoever made it"
	}
	return "undo " + changeWords(c) + " first (batch " + c.Batch + ")"
}

func changeWords(c taxonomy.Change) string {
	// Only an account is without a name here: one the person may not know.
	named := func(name, otherwise string) string {
		if name == "" {
			return otherwise
		}
		return shown(name)
	}
	old := named(c.OldName, "an account")
	switch c.Action {
	case taxonomy.ActionRename:
		return fmt.Sprintf("the rename of %s to %s", old, named(c.NewName, "another name"))
	case taxonomy.ActionDelete:
		return "the deleting of " + old
	}
	return fmt.Sprintf("the merge of %s into %s", old, named(c.NewName, "another"))
}
