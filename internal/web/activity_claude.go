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

// claudeDocuments are Claude's bulk edits, and its single moves to the Trash or
// to another collection, on the documents p sees.
func (d *Docs) claudeDocuments(ctx context.Context, p authz.Principal, limit int) ([]claudeChange, error) {
	var may []string
	if p.Has(authz.Edit) {
		may = append(may, "h.field <> 'trash'")
	}
	if p.Has(authz.Trash) || p.Has(authz.Restore) {
		may = append(may, "h.field = 'trash'")
	}
	if !p.Has(authz.View) || may == nil {
		return nil, nil
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	if p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash) {
		trash, trashArgs := authz.Visible(p, "d", authz.InTrash)
		vis, args = "("+vis+" OR "+trash+")", append(args, trashArgs...)
	}
	// The one max() makes the bare columns come from the newest entry, passing over one a rule made by the way.
	//nolint:gosec // may is fixed text and vis comes from authz.Visible, which binds its values
	rows, err := d.DB.R.QueryContext(ctx, `SELECT MAX(h.id + 1000000000000 * (COALESCE(h.new, '') NOT LIKE '%"by_list":true%' AND COALESCE(h.old, '') NOT LIKE '%"by_list":true%')),
		h.id, COALESCE(h.batch, ''), h.field, MAX(h.at), COALESCE(h.user_id, 0), COALESCE(NULLIF(u.name, ''), u.email, ''),
		h.old, h.new, COALESCE(NULLIF(d.title, ''), d.filename), COUNT(DISTINCT h.document_id),
		SUM(h.undone_at IS NULL AND NOT EXISTS (SELECT 1 FROM history o WHERE o.document_id = h.document_id AND o.field = h.field AND o.id > h.id AND o.undone_at IS NULL)),
		SUM(h.undone_at IS NOT NULL)
		FROM history h JOIN documents d ON d.id = h.document_id LEFT JOIN users u ON u.id = h.user_id
		WHERE h.via_claude = 1 AND (h.batch IS NOT NULL OR h.field IN ('trash', 'collection'))
			AND NOT EXISTS (SELECT 1 FROM value_changes v WHERE v.batch = h.batch)
			AND (`+strings.Join(may, " OR ")+`) AND `+vis+`
		GROUP BY COALESCE(h.batch, h.id) ORDER BY MAX(h.at) DESC, MAX(h.id) DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []claudeChange
	for rows.Next() {
		var pick, id, at, user int64
		var batch, field, who, title string
		var old, now sql.NullString
		var docs, pending, undone int
		if err := rows.Scan(&pick, &id, &batch, &field, &at, &user, &who, &old, &now, &title, &docs, &pending, &undone); err != nil {
			return nil, err
		}
		row := claudeChange{ID: batch, At: settingsTime(at), What: documentWords(p, field, old.String, now.String, title, docs),
			Documents: docs, Who: who, Trash: field == "trash", Undone: pending == 0 && undone > 0, Replaced: pending == 0 && undone == 0, user: user}
		undo := "/api/bulk/" + batch + "/undo"
		if batch == "" {
			// id is that of the newest entry too: a group without a batch has only one.
			row.ID = "h" + strconv.FormatInt(id, 10)
			undo = "/api/history/" + strconv.FormatInt(id, 10) + "/undo"
		}
		need := authz.Edit
		if row.Trash {
			need = authz.Restore
		}
		if pending > 0 && p.Has(need) {
			row.Undo = undo
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func inQuotes(name string) string { return "‘" + cleantext.Line(name, 200) + "’" }

// documentWords says what a change to documents did, from one of its history entries.
func documentWords(p authz.Principal, field, old, now, title string, docs int) string {
	them := "documents"
	if docs == 1 {
		them = inQuotes(title)
	}
	var value struct {
		ID   int64
		Name string
	}
	_ = json.Unmarshal([]byte(now), &value)
	switch field {
	case "trash":
		return "Moved " + them + " to Trash"
	case "collection":
		to := "another collection"
		if value.Name != "" && (p.AllCollections || slices.Contains(p.Collections, value.ID)) {
			to = inQuotes(value.Name)
		}
		return "Moved " + them + " to " + to
	case "tags":
		var before, after []struct{ Name string }
		_ = json.Unmarshal([]byte(old), &before)
		_ = json.Unmarshal([]byte(now), &after)
		verb, from, to := "Added", after, before
		if len(after) < len(before) {
			verb, from, to = "Removed", before, after
		}
		for _, t := range from {
			if !slices.Contains(to, t) {
				return verb + " tag " + inQuotes(t.Name) + onDocument(docs, title)
			}
		}
		return "Changed tags" + onDocument(docs, title)
	default:
		if value.Name == "" {
			return "Cleared the " + field + onDocument(docs, title)
		}
		return "Set " + field + " to " + inQuotes(value.Name) + onDocument(docs, title)
	}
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
