package web

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/taxonomy"
)

const (
	claudeFirst = 5
	claudeMost  = 200
)

// claudeChange is one row of Activity's list of what Claude changed. Undo is
// the address that takes it back, empty where the reader is offered none.
type claudeChange struct {
	ID        string `json:"id"`
	At        string `json:"at"`
	What      string `json:"what"`
	Documents int    `json:"documents"`
	Who       string `json:"who,omitempty"`
	Trash     bool   `json:"trash,omitempty"`
	Undone    bool   `json:"undone,omitempty"`
	Undo      string `json:"undo,omitempty"`
	// Replaced: later changes stand over all of it, so there is nothing to undo yet.
	Replaced bool `json:"replaced,omitempty"`

	user int64
}

type claudeChanges struct {
	Rows []claudeChange `json:"rows"`
	More bool           `json:"more,omitempty"`
}

type undoneChange struct {
	Message    string `json:"message"`
	OutOfReach int    `json:"out_of_reach,omitempty"`
}

// claudeChanged lists, newest first, what Claude changed that p may hear of, or
// nil when there is nothing.
func (d *Docs) claudeChanged(ctx context.Context, p authz.Principal, limit int) (*claudeChanges, error) {
	limit = min(max(limit, claudeFirst), claudeMost)
	rows, err := d.claudeDocuments(ctx, p, limit+1)
	if err != nil {
		return nil, err
	}
	if p.Admin() {
		lists, err := d.Taxonomy.Changes(ctx, p, true, limit+1)
		if err != nil {
			return nil, err
		}
		for _, c := range lists {
			row := claudeChange{ID: c.Batch, At: settingsTime(c.At.Unix()), What: listWords(c), Documents: c.Documents, Who: c.Who, Undone: c.Undone, user: c.UserID}
			if !c.Undone && c.Action != taxonomy.ActionUndo {
				row.Undo = "/api/changes/" + c.Batch + "/undo"
			}
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	slices.SortStableFunc(rows, func(a, b claudeChange) int { return cmp.Compare(b.At, a.At) })
	// Names tell people apart, so they show only where there is more than one.
	if !slices.ContainsFunc(rows, func(r claudeChange) bool { return r.user != rows[0].user }) {
		for i := range rows {
			rows[i].Who = ""
		}
	}
	out := &claudeChanges{Rows: rows}
	if len(rows) > limit {
		out.Rows, out.More = rows[:limit], limit < claudeMost
	}
	return out, nil
}

// claudeDocuments are Claude's bulk edits, and its single moves to or from the
// Trash or to another collection, on the documents p sees.
func (d *Docs) claudeDocuments(ctx context.Context, p authz.Principal, limit int) ([]claudeChange, error) {
	var may []string
	if p.Has(authz.Edit) {
		may = append(may, "h.field NOT IN ('trash', 'restored')")
	}
	if p.Has(authz.Trash) || p.Has(authz.Restore) {
		may = append(may, "h.field IN ('trash', 'restored')")
	}
	if !p.Has(authz.View) || may == nil {
		return nil, nil
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	if p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash) {
		trash, trashArgs := authz.Visible(p, "d", authz.InTrash)
		vis, args = "("+vis+" OR "+trash+")", append(args, trashArgs...)
	}
	where := `h.via_claude = 1 AND (h.batch IS NOT NULL OR h.field IN ('trash', 'restored', 'collection'))
		AND NOT EXISTS (SELECT 1 FROM value_changes v WHERE v.batch = h.batch)
		AND (` + strings.Join(may, " OR ") + `) AND ` + vis
	batches, singles, err := d.claudeNewest(ctx, where, args, limit)
	if err != nil || len(batches)+len(singles) == 0 {
		return nil, err
	}
	//nolint:gosec // where is fixed text and authz.Visible's condition, which binds its values
	rows, err := d.DB.R.QueryContext(ctx, `SELECT h.id, COALESCE(h.batch, ''), h.field, g.at, COALESCE(h.user_id, 0), COALESCE(NULLIF(u.name, ''), u.email, ''),
		h.old, h.new, g.fields, g.moved, COALESCE(NULLIF(d.title, ''), d.filename), g.docs, g.open, g.undone
		FROM (SELECT MAX(h.id) AS id, MAX(h.at) AS at, COUNT(DISTINCT h.document_id) AS docs,
				'[' || COALESCE(group_concat(CASE WHEN h.undone_at IS NULL AND NOT EXISTS (SELECT 1 FROM history o WHERE o.document_id = h.document_id AND o.field = h.field AND o.id > h.id AND o.undone_at IS NULL) THEN h.id END), '') || ']' AS open,
				SUM(h.undone_at IS NOT NULL) AS undone,
				group_concat(DISTINCT h.field) AS fields, MAX(CASE WHEN h.field = 'collection' THEN h.new END) AS moved
			FROM history h CROSS JOIN documents d ON d.id = h.document_id
			WHERE h.id IN (SELECT value FROM json_each(?) UNION ALL SELECT id FROM history WHERE batch IN (SELECT value FROM json_each(?)))
				AND `+where+`
			GROUP BY COALESCE(h.batch, h.id)) g
		JOIN history h ON h.id = g.id JOIN documents d ON d.id = h.document_id LEFT JOIN users u ON u.id = h.user_id
		ORDER BY g.at DESC, g.id DESC`,
		append([]any{jsonList(singles), jsonList(batches)}, args...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []claudeChange
	var open [][]int64 // of each row, the entries neither undone nor replaced
	for rows.Next() {
		var id, at, user int64
		var batch, field, fields, who, title string
		var old, now, moved sql.NullString
		var list string
		var docs, undone int
		if err := rows.Scan(&id, &batch, &field, &at, &user, &who, &old, &now, &fields, &moved, &title, &docs, &list, &undone); err != nil {
			return nil, err
		}
		var pending []int64
		if err := json.Unmarshal([]byte(list), &pending); err != nil {
			return nil, err
		}
		what := documentWords(p, field, old.String, now.String, title, docs)
		if names := strings.Split(fields, ","); len(names) > 1 {
			what = severalWords(p, names, moved.String, title, docs)
		}
		row := claudeChange{ID: batch, At: settingsTime(at), What: what,
			Documents: docs, Who: who, Trash: field == "trash", Undone: len(pending) == 0 && undone > 0, Replaced: len(pending) == 0 && undone == 0, user: user}
		row.Undo = "/api/bulk/" + batch + "/undo"
		if batch == "" {
			// A group without a batch has only one entry.
			row.ID = "h" + strconv.FormatInt(id, 10)
			row.Undo = "/api/history/" + strconv.FormatInt(id, 10) + "/undo"
		}
		out, open = append(out, row), append(open, pending)
	}
	// Closed first: what follows reads on the same pool.
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range out {
		offered, err := d.Store.OffersUndo(ctx, p, open[i])
		if err != nil {
			return nil, err
		}
		if !offered {
			out[i].Undo = ""
		}
	}
	return out, nil
}

// claudeNewest picks the newest limit changes among the entries where keeps,
// reading no further back than the last of them.
func (d *Docs) claudeNewest(ctx context.Context, where string, args []any, limit int) (batches []string, singles []int64, err error) {
	//nolint:gosec // as in claudeDocuments
	rows, err := d.DB.R.QueryContext(ctx, `SELECT h.id, COALESCE(h.batch, '')
		FROM history h INDEXED BY history_claude CROSS JOIN documents d ON d.id = h.document_id
		WHERE `+where+` ORDER BY h.at DESC, h.id DESC`, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]bool{}
	for len(batches)+len(singles) < limit && rows.Next() {
		var id int64
		var batch string
		if err := rows.Scan(&id, &batch); err != nil {
			return nil, nil, err
		}
		switch {
		case batch == "":
			singles = append(singles, id)
		case !seen[batch]:
			seen[batch] = true
			batches = append(batches, batch)
		}
	}
	return batches, singles, rows.Err()
}

// jsonList is v as json_each reads it.
func jsonList[T int64 | string](v []T) string {
	b, _ := json.Marshal(append([]T{}, v...))
	return string(b)
}

func inQuotes(name string) string { return "‘" + cleantext.Line(name, 200) + "’" }

// documentWords says what a change to documents did, from one of its history entries.
func documentWords(p authz.Principal, field, old, now, title string, docs int) string {
	them := "documents"
	if docs == 1 {
		them = inQuotes(title)
	}
	value := readValue(now)
	switch field {
	case "trash":
		return "Moved " + them + " to Trash"
	case "restored":
		return "Took " + them + " out of the Trash"
	case "collection":
		return "Moved " + them + " to " + collectionWords(p, value)
	case "tags":
		var before, after []struct{ Name string }
		_ = json.Unmarshal([]byte(old), &before)
		_ = json.Unmarshal([]byte(now), &after)
		missing := func(from, in []struct{ Name string }) []struct{ Name string } {
			return slices.DeleteFunc(slices.Clone(from), func(t struct{ Name string }) bool { return slices.Contains(in, t) })
		}
		added, removed := missing(after, before), missing(before, after)
		switch {
		case len(added) == 1 && len(removed) == 0:
			return "Added tag " + inQuotes(added[0].Name) + onDocument(docs, title)
		case len(removed) == 1 && len(added) == 0:
			return "Removed tag " + inQuotes(removed[0].Name) + onDocument(docs, title)
		}
		return "Changed tags" + onDocument(docs, title)
	default:
		if value.Name == "" {
			return "Cleared the " + field + onDocument(docs, title)
		}
		return "Set " + field + " to " + inQuotes(value.Name) + onDocument(docs, title)
	}
}

type historyValue struct {
	ID   int64
	Name string
}

func readValue(recorded string) (v historyValue) {
	_ = json.Unmarshal([]byte(recorded), &v)
	return v
}

// collectionWords names a collection only to those who see it.
func collectionWords(p authz.Principal, to historyValue) string {
	if to.Name != "" && (p.AllCollections || slices.Contains(p.Collections, to.ID)) {
		return inQuotes(to.Name)
	}
	return "another collection"
}

// severalWords names every detail a change to documents touched, a move first
// as it decides who can read them.
func severalWords(p authz.Principal, fields []string, moved, title string, docs int) string {
	var names []string
	for _, f := range []string{"title", "date", "sender", "type", "person", "note", "tags"} {
		if slices.Contains(fields, f) {
			names = append(names, f)
		}
	}
	list := names[len(names)-1]
	if len(names) > 1 {
		list = strings.Join(names[:len(names)-1], ", ") + " and " + list
	}
	them, their := inQuotes(title), "its"
	if docs != 1 {
		them, their = "documents", "their"
	}
	if !slices.Contains(fields, "collection") {
		return "Changed the " + list + " of " + them
	}
	return "Moved " + them + " to " + collectionWords(p, readValue(moved)) + ", and changed " + their + " " + list
}

// onDocument names the document where there is only one.
func onDocument(docs int, title string) string {
	if docs != 1 {
		return ""
	}
	return " on " + inQuotes(title)
}

func listWords(c taxonomy.Change) string {
	value := c.Kind + " " + inQuotes(c.OldName)
	switch c.Action {
	case taxonomy.ActionRename:
		return "Renamed " + value + " to " + inQuotes(c.NewName)
	case taxonomy.ActionMerge:
		return "Merged " + value + " into " + inQuotes(c.NewName)
	case taxonomy.ActionDelete:
		return "Deleted " + value
	}
	if c.NewName == "" {
		return "Undid the deleting of " + value
	}
	return "Undid the change of " + value + " to " + inQuotes(c.NewName)
}

// laterWords names the change to take back first, leaving out names the reader may not hear.
func laterWords(c taxonomy.Change) string {
	switch {
	case c.OldName == "":
		return "A later change has to be undone first"
	case c.Action == taxonomy.ActionDelete:
		return "Undo the deleting of " + inQuotes(c.OldName) + " first"
	case c.Action == taxonomy.ActionMerge:
		return "Undo " + inQuotes(c.OldName) + " merged into " + inQuotes(c.NewName) + " first"
	}
	return "Undo " + inQuotes(c.OldName) + " renamed to " + inQuotes(c.NewName) + " first"
}

func undoneWords(u taxonomy.Undone) string {
	if u.AlreadyUndone {
		return "Already undone"
	}
	out := "Brought back " + inQuotes(u.Change.OldName)
	switch {
	case u.Restored == 1:
		out += " on 1 document"
	case u.Restored > 1:
		out += fmt.Sprintf(" on %d documents", u.Restored)
	}
	if u.Skipped == 1 {
		out += ". 1 was changed since and stays as it is"
	} else if u.Skipped > 1 {
		out += fmt.Sprintf(". %d were changed since and stay as they are", u.Skipped)
	}
	if u.OutOfReach == 1 {
		out += ". 1 document is not yours to change"
	} else if u.OutOfReach > 1 {
		out += fmt.Sprintf(". %d documents are not yours to change", u.OutOfReach)
	}
	return out
}

func (d *Docs) changeUndo(w http.ResponseWriter, r *http.Request) {
	u, err := d.Taxonomy.Undo(r.Context(), docsPrincipal(r), r.PathValue("batch"))
	var later *taxonomy.LaterChangeError
	var taken *taxonomy.NameTakenError
	switch {
	case errors.As(err, &later):
		Error(w, http.StatusConflict, laterWords(later.Later))
	case errors.As(err, &taken):
		Error(w, http.StatusConflict, "Another value is now called "+inQuotes(taken.Name)+", so this can’t be undone")
	case errors.Is(err, taxonomy.ErrNotUndoable):
		Error(w, http.StatusBadRequest, "An undo can’t be undone")
	case errors.Is(err, taxonomy.ErrNameUnusable):
		Error(w, http.StatusConflict, taxonomy.NameUnusableText)
	case err != nil:
		docsFail(w, err)
	default:
		if !u.AlreadyUndone {
			d.audit(r, seclog.SettingChanged, map[string]any{"setting": "taxonomy", "kind": u.Change.Kind, "action": "undo", "name": u.Change.OldName})
		}
		JSON(w, http.StatusOK, undoneChange{Message: undoneWords(u), OutOfReach: u.OutOfReach})
	}
}
