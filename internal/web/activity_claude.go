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
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// The first page of each list is short and holds only recent changes; the pages
// after it are longer and go on from where it ends.
const (
	claudeFirst  = 5
	claudeStep   = 20
	claudeRecent = 7 * 24 * time.Hour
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
}

type claudeChanges struct {
	Rows []claudeChange `json:"rows"`
	More bool           `json:"more,omitempty"`
}

type undoneChange struct {
	Message    string `json:"message"`
	OutOfReach int    `json:"out_of_reach,omitempty"`
}

// claudeEntry is a change before the words for it are read.
type claudeEntry struct {
	at, user int64
	batch    string
	id       int64 // of a change to documents without a batch
	list     *taxonomy.Change
}

func (c claudeEntry) row() string {
	if c.batch == "" {
		return "h" + strconv.FormatInt(c.id, 10)
	}
	return c.batch
}

// claudeMatters holds for the entries of trashings, restores, moves and edits
// of several documents, as against edits of one document's details.
const claudeMatters = `(h.field IN ('trash', 'restored', 'collection') OR EXISTS (SELECT 1 FROM history o
	WHERE o.batch = h.batch AND (o.field IN ('trash', 'restored', 'collection') OR o.document_id <> h.document_id)))`

// claudeChanged answers with one page of each list of what Claude changed that
// p may hear of, newest first: the changes to lists and to many documents or
// where they are, and the edits of one document's details. A list with nothing
// is nil.
func (d *Docs) claudeChanged(ctx context.Context, p authz.Principal, page, editsPage int) (matter, edits *claudeChanges, err error) {
	where, args := claudeScope(p)
	var read [2][]claudeEntry
	var pages, need [2]int
	for i, asked := range []int{page, editsPage} {
		// Bounded so that the arithmetic cannot overflow.
		pages[i] = min(max(asked, 0), 1<<20)
		// One past the page tells whether there is an older one.
		need[i] = claudeFirst + pages[i]*claudeStep + 1
		keep := claudeMatters
		if i == 1 {
			keep = "NOT " + keep
		}
		if where != "" {
			if read[i], err = d.claudeNewest(ctx, where+" AND "+keep, args, need[i]); err != nil {
				return nil, nil, err
			}
		}
	}
	if p.Admin() {
		lists, err := d.Taxonomy.Changes(ctx, p, true, need[0])
		if err != nil {
			return nil, nil, err
		}
		for _, c := range lists {
			read[0] = append(read[0], claudeEntry{at: c.At.Unix(), user: c.UserID, batch: c.Batch, list: &c})
		}
		slices.SortStableFunc(read[0], func(a, b claudeEntry) int { return cmp.Compare(b.at, a.at) })
	}
	// Names tell people apart, so they show only where there is more than one.
	all := slices.Concat(read[0], read[1])
	several := slices.ContainsFunc(all, func(c claudeEntry) bool { return c.user != all[0].user })
	var out [2]*claudeChanges
	since := time.Now().Add(-claudeRecent).Unix()
	for i, entries := range read {
		if len(entries) == 0 && pages[i] == 0 {
			continue
		}
		from, to := 0, 0
		for to < min(claudeFirst, len(entries)) && entries[to].at >= since {
			to++
		}
		if pages[i] > 0 {
			from = to + (pages[i]-1)*claudeStep
			to = from + claudeStep
		}
		rows, err := d.claudeRows(ctx, p, where, args, entries[min(from, len(entries)):min(to, len(entries))])
		if err != nil {
			return nil, nil, err
		}
		if !several {
			for j := range rows {
				rows[j].Who = ""
			}
		}
		out[i] = &claudeChanges{Rows: rows, More: len(entries) > to}
	}
	return out[0], out[1], nil
}

// claudeScope is the condition on the entries of Claude's changes to documents
// that p may hear of, empty where p may hear of none. Claude's changes are its
// edits under a batch, and its single moves to or from the Trash or to another
// collection.
func claudeScope(p authz.Principal) (string, []any) {
	var may []string
	if p.Has(authz.Edit) {
		may = append(may, "h.field NOT IN ('trash', 'restored')")
	}
	if p.Has(authz.Trash) || p.Has(authz.Restore) {
		may = append(may, "h.field IN ('trash', 'restored')")
	}
	if !p.Has(authz.View) || may == nil {
		return "", nil
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	if p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash) {
		trash, trashArgs := authz.Visible(p, "d", authz.InTrash)
		vis, args = "("+vis+" OR "+trash+")", append(args, trashArgs...)
	}
	return `h.via_claude = 1 AND (h.batch IS NOT NULL OR h.field IN ('trash', 'restored', 'collection'))
		AND NOT EXISTS (SELECT 1 FROM value_changes v WHERE v.batch = h.batch)
		AND (` + strings.Join(may, " OR ") + `) AND ` + vis, args
}

// claudeRows words the entries of one page, in their order.
func (d *Docs) claudeRows(ctx context.Context, p authz.Principal, where string, args []any, entries []claudeEntry) ([]claudeChange, error) {
	var batches []string
	var singles []int64
	for _, c := range entries {
		switch {
		case c.list != nil:
		case c.batch == "":
			singles = append(singles, c.id)
		default:
			batches = append(batches, c.batch)
		}
	}
	documents := map[string]claudeChange{}
	if len(batches)+len(singles) > 0 {
		found, err := d.claudeDocuments(ctx, p, where, args, batches, singles)
		if err != nil {
			return nil, err
		}
		for _, row := range found {
			documents[row.ID] = row
		}
	}
	rows := []claudeChange{}
	for _, c := range entries {
		if l := c.list; l != nil {
			row := claudeChange{ID: l.Batch, At: settingsTime(c.at), What: listWords(*l), Documents: l.Documents, Who: l.Who, Undone: l.Undone}
			if !l.Undone && l.Action != taxonomy.ActionUndo {
				row.Undo = "/api/changes/" + l.Batch + "/undo"
			}
			rows = append(rows, row)
		} else if row, ok := documents[c.row()]; ok {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// claudeDocuments reads the changes to documents under these batches and entries.
func (d *Docs) claudeDocuments(ctx context.Context, p authz.Principal, where string, args []any, batches []string, singles []int64) ([]claudeChange, error) {
	//nolint:gosec // where is fixed text and authz.Visible's condition, which binds its values
	rows, err := d.DB.R.QueryContext(ctx, `SELECT h.id, COALESCE(h.batch, ''), h.field, g.at, COALESCE(NULLIF(u.name, ''), u.email, ''),
		h.old, h.new, g.fields, g.moved, g.was, g.titled, COALESCE(NULLIF(d.title, ''), d.filename), g.docs, g.open, g.undone, g.each, h.was_set IS 1
		FROM (SELECT MAX(h.id) AS id, MAX(h.at) AS at, COUNT(DISTINCT h.document_id) AS docs,
				'[' || COALESCE(group_concat(CASE WHEN h.undone_at IS NULL AND NOT EXISTS (SELECT 1 FROM history o WHERE o.document_id = h.document_id AND o.field = h.field AND o.id > h.id AND o.undone_at IS NULL) THEN h.id END), '') || ']' AS open,
				SUM(h.undone_at IS NOT NULL) AS undone,
				group_concat(DISTINCT h.field) AS fields, MAX(CASE WHEN h.field = 'collection' THEN h.new END) AS moved,
				MAX(CASE WHEN h.field = 'title' THEN h.old END) AS was, MAX(CASE WHEN h.field = 'title' THEN h.new END) AS titled,
				'[' || group_concat(DISTINCT json_array(h.old, h.new)) || ']' AS each
			FROM history h CROSS JOIN documents d ON d.id = h.document_id
			WHERE h.id IN (SELECT value FROM json_each(?) UNION ALL SELECT id FROM history WHERE batch IN (SELECT value FROM json_each(?)))
				AND `+where+`
			GROUP BY COALESCE(h.batch, h.id)) g
		JOIN history h ON h.id = g.id JOIN documents d ON d.id = h.document_id LEFT JOIN users u ON u.id = h.user_id`,
		append([]any{jsonList(singles), jsonList(batches)}, args...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []claudeChange
	var open [][]int64 // of each row, the entries neither undone nor replaced
	for rows.Next() {
		var id, at int64
		var batch, field, fields, who, title string
		var old, now, moved, was, titled sql.NullString
		var list, each string
		var docs, undone int
		var chosen bool
		if err := rows.Scan(&id, &batch, &field, &at, &who, &old, &now, &fields, &moved, &was, &titled, &title, &docs, &list, &undone, &each, &chosen); err != nil {
			return nil, err
		}
		var pending []int64
		if err := json.Unmarshal([]byte(list), &pending); err != nil {
			return nil, err
		}
		what := documentWords(p, field, old.String, now.String, title, docs)
		if docs > 1 {
			what = wordsForAll(p, field, what, each, docs)
		}
		if names := strings.Split(fields, ","); len(names) > 1 {
			what = severalWords(p, names, moved.String, was.String, titled.String, title, docs)
		} else if docs == 1 && chosen && store.SamePeople(field, old, now) {
			what = store.TookBackAnswer + onDocument(docs, title)
		}
		row := claudeChange{ID: batch, At: settingsTime(at), What: what,
			Documents: docs, Who: who, Trash: field == "trash", Undone: len(pending) == 0 && undone > 0, Replaced: len(pending) == 0 && undone == 0}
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
func (d *Docs) claudeNewest(ctx context.Context, where string, args []any, limit int) ([]claudeEntry, error) {
	//nolint:gosec // as in claudeDocuments
	rows, err := d.DB.R.QueryContext(ctx, `SELECT h.id, COALESCE(h.batch, ''), h.at, COALESCE(h.user_id, 0)
		FROM history h INDEXED BY history_claude CROSS JOIN documents d ON d.id = h.document_id
		WHERE `+where+` ORDER BY h.at DESC, h.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []claudeEntry
	seen := map[string]bool{}
	for len(out) < limit && rows.Next() {
		var c claudeEntry
		if err := rows.Scan(&c.id, &c.batch, &c.at, &c.user); err != nil {
			return nil, err
		}
		if !seen[c.row()] {
			seen[c.row()] = true
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// jsonList is v as json_each reads it.
func jsonList[T int64 | string](v []T) string {
	b, _ := json.Marshal(append([]T{}, v...))
	return string(b)
}

func inQuotes(name string) string {
	return "‘" + cleantext.PlainQuotes(cleantext.Line(name, 200)) + "’"
}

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
	case "tags", "person":
		var before, after []struct{ Name string }
		_ = json.Unmarshal([]byte(old), &before)
		_ = json.Unmarshal([]byte(now), &after)
		missing := func(from, in []struct{ Name string }) []struct{ Name string } {
			return slices.DeleteFunc(slices.Clone(from), func(t struct{ Name string }) bool { return slices.Contains(in, t) })
		}
		added, removed := missing(after, before), missing(before, after)
		switch {
		case field == "person" && len(added) == 1 && len(removed) == 0:
			return "Added " + inQuotes(added[0].Name) + " to people" + onDocument(docs, title)
		case field == "person" && len(removed) == 1 && len(added) == 0:
			return "Removed " + inQuotes(removed[0].Name) + " from people" + onDocument(docs, title)
		case field == "person":
			return "Changed people" + onDocument(docs, title)
		case len(added) == 1 && len(removed) == 0:
			return "Added tag " + inQuotes(added[0].Name) + onDocument(docs, title)
		case len(removed) == 1 && len(added) == 0:
			return "Removed tag " + inQuotes(removed[0].Name) + onDocument(docs, title)
		}
		return "Changed tags" + onDocument(docs, title)
	case "title":
		if before := readText(old); before != "" {
			return "Changed the title of " + inQuotes(before) + " to " + inQuotes(readText(now))
		}
		return "Set title to " + inQuotes(readText(now))
	case "date", "note":
		value.Name = readText(now)
	}
	if value.Name == "" {
		return "Cleared the " + field + onDocument(docs, title)
	}
	return "Set " + field + " to " + inQuotes(value.Name) + onDocument(docs, title)
}

// wordsForAll is what, the words for one document's entry of a change to
// several, where they are true of every one, and else words that are. each holds
// what every entry records before and after, as JSON.
func wordsForAll(p authz.Principal, field, what, each string, docs int) string {
	var lists [][2]string
	_ = json.Unmarshal([]byte(each), &lists)
	if !slices.ContainsFunc(lists, func(l [2]string) bool { return documentWords(p, field, l[0], l[1], "", docs) != what }) {
		return what
	}
	switch field {
	case "collection":
		return "Moved documents"
	case "person":
		var to []struct{ Name string }
		_ = json.Unmarshal([]byte(lists[0][1]), &to)
		switch same := !slices.ContainsFunc(lists, func(l [2]string) bool { return l[1] != lists[0][1] }); {
		case same && len(to) == 0:
			return "Cleared people"
		case same && len(to) == 1:
			return "Set people to " + inQuotes(to[0].Name)
		}
		return "Changed people"
	}
	return "Changed " + field
}

// readText reads a title, date or note, which history holds as plain strings
// where it holds the other details as values of a list.
func readText(recorded string) (s string) {
	_ = json.Unmarshal([]byte(recorded), &s)
	return s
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
func severalWords(p authz.Principal, fields []string, moved, was, titled, title string, docs int) string {
	var names []string
	for _, f := range []string{"title", "date", "sender", "type", "person", "note", "tags"} {
		if !slices.Contains(fields, f) {
			continue
		}
		if f == "person" {
			f = "people"
		}
		names = append(names, f)
	}
	list := names[len(names)-1]
	if len(names) > 1 {
		list = strings.Join(names[:len(names)-1], ", ") + " and " + list
	}
	them, their := inQuotes(title), "its"
	// A retitled document is named by what it was called too.
	comma := ""
	if before := readText(was); before != "" && docs == 1 {
		them, comma = inQuotes(before)+", now "+inQuotes(readText(titled)), ","
	}
	if docs != 1 {
		them, their = "documents", "their"
	}
	if !slices.Contains(fields, "collection") {
		return "Changed the " + list + " of " + them
	}
	return "Moved " + them + comma + " to " + collectionWords(p, readValue(moved)) + ", and changed " + their + " " + list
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
