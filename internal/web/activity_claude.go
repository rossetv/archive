package web

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/money"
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
	// Run is the reprocessing the row is about, one of those of its press.
	Run   int64          `json:"run,omitempty"`
	Again []api.RunAgain `json:"again,omitempty"`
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
	attr     *attrchange.Change
	run      *claudeChange // the row of a reprocessing, already worded
	claude   bool          // set for a run, and for what lately merges
	nameless bool          // lately leaves out who made it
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
// p may hear of, newest first: the changes to lists, attributes and many
// documents or where they are, and the edits of one document's details. A list
// with nothing is nil.
func (d *Docs) claudeChanged(ctx context.Context, p authz.Principal, page, editsPage int) (matter, edits *claudeChanges, err error) {
	set, err := attributes.Load(ctx, d.DB.R)
	if err != nil {
		return nil, nil, err
	}
	where, args := claudeScope(p, set)
	var read [2][]claudeEntry
	var pages, need [2]int
	for i, asked := range []int{page, editsPage} {
		pages[i], need[i] = pageNeed(asked)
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
		attrs, err := d.Attributes.Changes(ctx, p, true, need[0])
		if err != nil {
			return nil, nil, err
		}
		read[0] = mergeChanges(read[0], lists, attrs)
	}
	// Names tell people apart, so they show only where there is more than one.
	all := slices.Concat(read[0], read[1])
	several := slices.ContainsFunc(all, func(c claudeEntry) bool { return c.user != all[0].user })
	var out [2]*claudeChanges
	for i, entries := range read {
		shown, more, ok := pageOf(entries, pages[i])
		if !ok {
			continue
		}
		rows, err := d.claudeRows(ctx, p, set, where, args, shown)
		if err != nil {
			return nil, nil, err
		}
		if !several {
			for j := range rows {
				rows[j].Who = ""
			}
		}
		out[i] = &claudeChanges{Rows: rows, More: more}
	}
	return out[0], out[1], nil
}

// peopleChanged is one page of what people changed in attributes and their
// values, newest first, each with who did it; nil with nothing.
func (d *Docs) peopleChanged(ctx context.Context, p authz.Principal, asked int) (*api.ChangeList, error) {
	if !p.Admin() {
		return nil, nil
	}
	set, err := attributes.Load(ctx, d.DB.R)
	if err != nil {
		return nil, err
	}
	page, need := pageNeed(asked)
	lists, err := d.Taxonomy.PeopleChanges(ctx, p, need)
	if err != nil {
		return nil, err
	}
	attrs, err := d.Attributes.Changes(ctx, p, false, need)
	if err != nil {
		return nil, err
	}
	runs, err := d.runChanges(ctx, p)
	if err != nil {
		return nil, err
	}
	// First among those of one second: a run is started after what it is about.
	entries := append(runs, mergeChanges(nil, lists, attrs)...)
	slices.SortStableFunc(entries, func(a, b claudeEntry) int { return cmp.Compare(b.at, a.at) })
	shown, more, ok := pageOf(entries, page)
	if !ok {
		return nil, nil
	}
	rows, err := d.claudeRows(ctx, p, set, "", nil, shown)
	if err != nil {
		return nil, err
	}
	out := &api.ChangeList{Rows: []api.ChangeRow{}, More: more}
	for _, r := range rows {
		out.Rows = append(out.Rows, changeRow(r))
	}
	return out, nil
}

// changeRow is r as the API gives it.
func changeRow(r claudeChange) api.ChangeRow {
	return api.ChangeRow{ID: r.ID, At: r.At, What: r.What, Documents: r.Documents, Who: r.Who, Undone: r.Undone, Undo: r.Undo, Replaced: r.Replaced, Run: r.Run, Again: r.Again}
}

// runChanges is a row for each press that reprocessed something p sees.
func (d *Docs) runChanges(ctx context.Context, p authz.Principal) ([]claudeEntry, error) {
	if d.Reprocess == nil {
		return nil, nil
	}
	list, err := d.Reprocess.List(ctx, p)
	if err != nil {
		return nil, err
	}
	byID := map[int64]api.Run{}
	for _, r := range list {
		byID[r.ID] = r
	}
	var out []claudeEntry
	seen := map[int64]bool{}
	for _, r := range list {
		if seen[r.ID] {
			continue
		}
		members := []api.Run{r}
		for _, id := range r.Together {
			if o, ok := byID[id]; ok {
				members = append(members, o)
			}
		}
		slices.SortFunc(members, func(a, b api.Run) int { return cmp.Compare(a.ID, b.ID) })
		row := claudeChange{ID: "r" + strconv.FormatInt(members[0].ID, 10), Documents: r.Changed, What: runWords(members, r.Changed), Run: members[0].ID}
		for _, m := range members {
			seen[m.ID] = true
			row.Undone = row.Undone || m.Undone
			if slices.Contains(m.Can, "undo") {
				row.Undo = "/api/reprocess/" + strconv.FormatInt(m.ID, 10) + "/undo"
			}
			for _, do := range []string{"carry_on", "retry"} {
				if !m.Undone && slices.Contains(m.Can, do) {
					name := m.Name
					// An instruction's run is named by all its words.
					if m.Key == "" && len(m.Rules) == 1 {
						name = instructionName(m.Rules[0])
					}
					row.Again = append(row.Again, api.RunAgain{ID: m.ID, Do: do, Name: name, Rest: m.Rest, Known: m.Known})
				}
			}
		}
		// A press that changed nothing p sees says nothing to p, unless it can still be taken up.
		if r.Changed == 0 && len(row.Again) == 0 {
			continue
		}
		at, err := time.Parse(time.RFC3339, members[0].StartedAt)
		if err != nil {
			return nil, err
		}
		var user int64
		var claude bool
		if err := d.DB.R.QueryRowContext(ctx, `SELECT COALESCE(r.user_id, 0), COALESCE(NULLIF(u.name, ''), u.email, ''), r.via_claude
			FROM reprocess_runs r LEFT JOIN users u ON u.id = r.user_id WHERE r.id = ?`, members[0].ID).Scan(&user, &row.Who, &claude); err != nil {
			return nil, err
		}
		out = append(out, claudeEntry{at: at.Unix(), user: user, batch: row.ID, run: &row, claude: claude})
	}
	return out, nil
}

// instructionName is what an instruction is called: the words before its colon,
// or else its first 40 characters, with a mark where more followed.
func instructionName(rule string) string {
	name, _, found := strings.Cut(rule, ":")
	if !found || strings.TrimSpace(name) == "" {
		name = rule
	}
	name, cut := cleantext.Cut(cleantext.Blanks(name), 40)
	name = strings.TrimSpace(name)
	if cut {
		name += "…"
	}
	return "“" + cleantext.PlainQuotes(name) + "”"
}

// runWords says what the runs of one press did, or, where they changed nothing,
// only that they were started or stopped.
func runWords(runs []api.Run, changed int) string {
	var filled, rules, again []string
	for _, r := range runs {
		switch {
		case r.Key == "" && len(r.Rules) == 1:
			again = append(again, "by the instruction "+instructionName(r.Rules[0]))
		case r.Key == "":
			again = append(again, fmt.Sprintf("by %d instructions", len(r.Rules)))
		case r.Way == "redo":
			rules = append(rules, cleantext.Line(r.Name, 200))
		default:
			filled = append(filled, cleantext.Line(r.Name, 200))
		}
	}
	for _, name := range rules {
		again = append(again, "by the rule of "+name)
	}
	fill, file, first := "filled in", "filed again", ""
	if changed == 0 {
		fill, file, first = "filling in", "filing again", "started "
		is := func(state string) func(api.Run) bool { return func(r api.Run) bool { return r.State == state } }
		if slices.ContainsFunc(runs, is("stopped")) && !slices.ContainsFunc(runs, is("running")) {
			first = "stopped "
		}
	}
	var out []string
	if len(filled) > 0 {
		out = append(out, fill+" "+strings.Join(filled, " and "))
	}
	if len(again) > 0 {
		out = append(out, file+" "+strings.Join(again, " and "))
	}
	words := first + strings.Join(out, " and ")
	return strings.ToUpper(words[:1]) + words[1:]
}

// pageNeed is the page asked for and how many of the newest changes it takes to
// cut it, one past it telling whether there is an older one.
func pageNeed(asked int) (page, need int) {
	// Bounded so that the arithmetic cannot overflow.
	page = min(max(asked, 0), 1<<20)
	return page, claudeFirst + page*claudeStep + 1
}

// pageOf cuts one page from entries, newest first; ok is false for a first page
// with nothing at all.
func pageOf(entries []claudeEntry, page int) (shown []claudeEntry, more, ok bool) {
	if len(entries) == 0 && page == 0 {
		return nil, false, false
	}
	since := time.Now().Add(-claudeRecent).Unix()
	from, to := 0, 0
	for to < min(claudeFirst, len(entries)) && entries[to].at >= since {
		to++
	}
	if page > 0 {
		from = to + (page-1)*claudeStep
		to = from + claudeStep
	}
	return entries[min(from, len(entries)):min(to, len(entries))], len(entries) > to, true
}

// mergeChanges puts the changes to lists and to attributes among entries, newest first.
func mergeChanges(entries []claudeEntry, lists []taxonomy.Change, attrs []attrchange.Change) []claudeEntry {
	for _, c := range lists {
		entries = append(entries, claudeEntry{at: c.At.Unix(), user: c.UserID, batch: c.Batch, list: &c})
	}
	for _, c := range attrs {
		entries = append(entries, claudeEntry{at: c.At.Unix(), user: c.UserID, batch: c.Batch, attr: &c})
	}
	slices.SortStableFunc(entries, func(a, b claudeEntry) int { return cmp.Compare(b.at, a.at) })
	return entries
}

// claudeScope is the condition on the entries of Claude's changes to documents
// that p may hear of, empty where p may hear of none. Claude's changes are its
// edits under a batch, and its single moves to or from the Trash or to another
// collection.
func claudeScope(p authz.Principal, set attributes.Set) (string, []any) {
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
	// The entries of an attribute that is off or deleted are left out.
	return `h.via_claude = 1 AND h.field NOT IN (SELECT value FROM json_each(?))
		AND (h.batch IS NOT NULL OR h.field IN ('trash', 'restored', 'collection'))
		AND NOT EXISTS (SELECT 1 FROM value_changes v WHERE v.batch = h.batch)
		AND NOT EXISTS (SELECT 1 FROM attribute_changes c WHERE c.batch = h.batch)
		AND (` + strings.Join(may, " OR ") + `) AND ` + vis, append([]any{jsonList(offFields(set))}, args...)
}

// offFields are the history fields of the attributes that are off or deleted.
func offFields(set attributes.Set) []string {
	var out []string
	for _, a := range set {
		if !a.On() {
			out = append(out, attributes.HistoryField(a.Key))
		}
	}
	return out
}

// claudeRows words the entries of one page, in their order.
func (d *Docs) claudeRows(ctx context.Context, p authz.Principal, set attributes.Set, where string, args []any, entries []claudeEntry) ([]claudeChange, error) {
	var batches []string
	var singles []int64
	for _, c := range entries {
		switch {
		case c.list != nil || c.attr != nil || c.run != nil:
		case c.batch == "":
			singles = append(singles, c.id)
		default:
			batches = append(batches, c.batch)
		}
	}
	documents := map[string]claudeChange{}
	if len(batches)+len(singles) > 0 {
		found, err := d.claudeDocuments(ctx, p, set, where, args, batches, singles)
		if err != nil {
			return nil, err
		}
		for _, row := range found {
			documents[row.ID] = row
		}
	}
	rows := []claudeChange{}
	// The count of a change to a list or an attribute holds documents then in the Trash.
	seesTrash := attrchange.SeesTrash(p)
	count := func(n int) int {
		if !seesTrash {
			return 0
		}
		return n
	}
	for _, c := range entries {
		if l := c.list; l != nil {
			row := claudeChange{ID: l.Batch, At: settingsTime(c.at), What: listWords(set, *l), Documents: count(l.Documents), Who: l.Who, Undone: l.Undone}
			if !l.Undone && l.Action != taxonomy.ActionUndo && l.Action != taxonomy.ActionSplit {
				row.Undo = "/api/changes/" + l.Batch + "/undo"
			}
			rows = append(rows, row)
		} else if a := c.attr; a != nil {
			row := claudeChange{ID: a.Batch, At: settingsTime(c.at), What: attributeWords(*a), Documents: count(a.Documents), Who: a.Who, Undone: a.Undone}
			if a.CanUndo {
				row.Undo = "/api/changes/" + a.Batch + "/undo"
			}
			rows = append(rows, row)
		} else if c.run != nil {
			row := *c.run
			row.At = settingsTime(c.at)
			rows = append(rows, row)
		} else if row, ok := documents[c.row()]; ok {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// claudeDocuments reads the changes to documents under these batches and entries.
func (d *Docs) claudeDocuments(ctx context.Context, p authz.Principal, set attributes.Set, where string, args []any, batches []string, singles []int64) ([]claudeChange, error) {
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
		what := documentWords(p, set, field, old.String, now.String, title, docs)
		if docs > 1 {
			what = wordsForAll(p, set, field, what, each, docs)
		}
		if names := strings.Split(fields, ","); len(names) > 1 {
			what = severalWords(p, set, names, moved.String, was.String, titled.String, title, docs)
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
func documentWords(p authz.Principal, set attributes.Set, field, old, now, title string, docs int) string {
	them := "documents"
	if docs == 1 {
		them = inQuotes(title)
	}
	switch field {
	case "trash":
		return "Moved " + them + " to Trash"
	case "restored":
		return "Took " + them + " out of the Trash"
	case "collection":
		return "Moved " + them + " to " + collectionWords(p, readValue(now))
	case "title":
		if before := readText(old); before != "" {
			return "Changed the title of " + inQuotes(before) + " to " + inQuotes(readText(now))
		}
		return "Set title to " + inQuotes(readText(now))
	}
	a, _ := set.ByKey(attributes.KeyOfHistoryField(field))
	word := set.Word(field)
	var written string // what the entry set, as a sentence shows it
	switch {
	case field == "date" || a.Kind == attributes.Text || a.Kind == attributes.Date:
		if s := readText(now); s != "" {
			written = inQuotes(s)
		}
	case a.Kind == attributes.Several:
		return severalNamesWords(word, old, now, title, docs)
	case a.Kind == attributes.Amount:
		var m struct {
			Amount   *int64
			Currency string
		}
		if _ = json.Unmarshal([]byte(now), &m); m.Amount != nil {
			written = money.Format(*m.Amount, m.Currency)
		}
	default:
		v := readValue(now)
		if name := cmp.Or(v.Printed, v.Name); name != "" {
			written = inQuotes(name)
		}
	}
	if written == "" {
		return "Cleared the " + word + onDocument(docs, title)
	}
	return "Set " + word + " to " + written + onDocument(docs, title)
}

// severalNamesWords says what a change to an attribute of several names did.
func severalNamesWords(word, old, now, title string, docs int) string {
	var before, after []struct{ Name string }
	_ = json.Unmarshal([]byte(old), &before)
	_ = json.Unmarshal([]byte(now), &after)
	missing := func(from, in []struct{ Name string }) []struct{ Name string } {
		return slices.DeleteFunc(slices.Clone(from), func(t struct{ Name string }) bool { return slices.Contains(in, t) })
	}
	added, removed := missing(after, before), missing(before, after)
	switch {
	case len(added) == 1 && len(removed) == 0:
		if word == "tags" {
			return "Added tag " + inQuotes(added[0].Name) + onDocument(docs, title)
		}
		return "Added " + inQuotes(added[0].Name) + " to " + word + onDocument(docs, title)
	case len(removed) == 1 && len(added) == 0:
		if word == "tags" {
			return "Removed tag " + inQuotes(removed[0].Name) + onDocument(docs, title)
		}
		return "Removed " + inQuotes(removed[0].Name) + " from " + word + onDocument(docs, title)
	}
	return "Changed " + word + onDocument(docs, title)
}

// wordsForAll is what, the words for one document's entry of a change to
// several, where they are true of every one, and else words that are. each holds
// what every entry records before and after, as JSON.
func wordsForAll(p authz.Principal, set attributes.Set, field, what, each string, docs int) string {
	var lists [][2]string
	_ = json.Unmarshal([]byte(each), &lists)
	if !slices.ContainsFunc(lists, func(l [2]string) bool { return documentWords(p, set, field, l[0], l[1], "", docs) != what }) {
		return what
	}
	if field == "collection" {
		return "Moved documents"
	}
	word := set.Word(field)
	if a, _ := set.ByKey(attributes.KeyOfHistoryField(field)); a.Kind == attributes.Several && word != "tags" {
		var to []struct{ Name string }
		_ = json.Unmarshal([]byte(lists[0][1]), &to)
		switch same := !slices.ContainsFunc(lists, func(l [2]string) bool { return l[1] != lists[0][1] }); {
		case same && len(to) == 0:
			return "Cleared " + word
		case same && len(to) == 1:
			return "Set " + word + " to " + inQuotes(to[0].Name)
		}
	}
	return "Changed " + word
}

// readText reads a title, date or note, which history holds as plain strings
// where it holds the other details as values of a list.
func readText(recorded string) (s string) {
	_ = json.Unmarshal([]byte(recorded), &s)
	return s
}

type historyValue struct {
	ID      int64
	Name    string
	Printed string // of an ID, as the document prints it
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
func severalWords(p authz.Principal, set attributes.Set, fields []string, moved, was, titled, title string, docs int) string {
	var names []string
	for _, f := range []string{"title", "date"} {
		if slices.Contains(fields, f) {
			names = append(names, f)
		}
	}
	for _, a := range set {
		if f := attributes.HistoryField(a.Key); a.On() && slices.Contains(fields, f) {
			names = append(names, set.Word(f))
		}
	}
	list := ""
	if n := len(names); n > 1 {
		list = strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	} else if n == 1 {
		list = names[0]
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
	to := "Moved " + them + comma + " to " + collectionWords(p, readValue(moved))
	if list == "" {
		return to
	}
	return to + ", and changed " + their + " " + list
}

// onDocument names the document where there is only one.
func onDocument(docs int, title string) string {
	if docs != 1 {
		return ""
	}
	return " on " + inQuotes(title)
}

// kindWord is what a sentence calls one value of the list: sender, type, tag and
// person while they have their own names, else the attribute's name.
func kindWord(set attributes.Set, kind string) string {
	if word := set.Word(kind); word != kind && word != "tags" && word != "people" {
		return word
	}
	return kind
}

// nameless stands for a value whose name the reader may not know, as an
// account's can be.
func nameless(set attributes.Set, kind string) string {
	word := kindWord(set, kind)
	if word == "Account" {
		word = "account"
	}
	if strings.ContainsRune("aeiouAEIOU", []rune(word)[0]) {
		return "an " + word
	}
	return "a " + word
}

func listWords(set attributes.Set, c taxonomy.Change) string {
	one := func(name string) string {
		if name == "" {
			return nameless(set, c.Kind)
		}
		return kindWord(set, c.Kind) + " " + inQuotes(name)
	}
	to := func(word, name string) string {
		if name == "" {
			return ""
		}
		return word + inQuotes(name)
	}
	switch c.Action {
	case taxonomy.ActionRename:
		return "Renamed " + one(c.OldName) + to(" to ", c.NewName)
	case taxonomy.ActionMerge:
		return "Merged " + one(c.OldName) + " into " + cmp.Or(to("", c.NewName), "another")
	case taxonomy.ActionDelete:
		return "Deleted " + one(c.OldName)
	case taxonomy.ActionSplit:
		return "Split " + one(c.NewName) + " off " + cmp.Or(to("", c.OldName), "another")
	}
	a, _ := set.ByKey(c.Kind)
	switch {
	// An account's new name can be hidden, so nothing says it was a delete.
	case c.OldName == "" || c.NewName == "" && a.Kind == attributes.ID:
		return "Undid a change to " + one(c.OldName)
	case c.NewName == "":
		return "Undid the deleting of " + one(c.OldName)
	}
	return "Undid the change of " + one(c.OldName) + " to " + inQuotes(c.NewName)
}

// laterWords names the change to take back first, leaving out names the reader may not hear.
func laterWords(set attributes.Set, c taxonomy.Change) string {
	name := nameless(set, c.Kind)
	if c.OldName != "" {
		name = inQuotes(c.OldName)
	}
	switch {
	case c.Action == taxonomy.ActionDelete:
		return "Undo the deleting of " + name + " first"
	case c.Action == taxonomy.ActionMerge && c.OldName == "":
		return "Undo the merge of " + name + " first"
	case c.Action == taxonomy.ActionMerge && c.NewName == "":
		return "Undo " + name + " merged into another first"
	case c.Action == taxonomy.ActionMerge:
		return "Undo " + name + " merged into " + inQuotes(c.NewName) + " first"
	case c.OldName == "" || c.NewName == "":
		return "Undo the renaming of " + name + " first"
	}
	return "Undo " + name + " renamed to " + inQuotes(c.NewName) + " first"
}

func undoneWords(set attributes.Set, u taxonomy.Undone) string {
	if u.AlreadyUndone {
		return "Already undone"
	}
	out := "Brought back " + nameless(set, u.Change.Kind)
	if u.Change.OldName != "" {
		out = "Brought back " + inQuotes(u.Change.OldName)
	}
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

// attributeWords says what a change to the attributes did.
func attributeWords(c attrchange.Change) string {
	name := "the attribute " + inQuotes(c.Name)
	switch c.Action {
	case "add":
		return "Added " + name
	case "delete":
		return "Deleted " + name
	case "merge":
		return "Merged " + name + " into " + inQuotes(c.Into)
	case "put_back":
		return "Put back " + name
	case "undo":
		// Bringing back reads as the message of the undo did.
		if was := c.New.Undid; was == "delete" || was == "merge" {
			c.Action = was
			return attributeUndoneWords(c)
		}
		return "Undid a change to " + name
	}
	switch p := c.New; {
	case p.Name != nil && c.Old.Name != nil:
		return "Renamed the attribute " + inQuotes(*c.Old.Name) + " to " + inQuotes(*p.Name)
	case p.On != nil && *p.On:
		return "Turned on " + inQuotes(c.Name)
	case p.On != nil:
		return "Turned off " + inQuotes(c.Name)
	}
	var settings []string
	for _, s := range []struct {
		changed bool
		word    string
	}{
		{c.New.Rule != nil, "rule"},
		{c.New.Everywhere != nil || c.New.Collections != nil, "collections"},
		{c.New.Ask != nil, "answer when unsure"},
		{c.New.OnRows != nil, "place on rows"},
	} {
		if s.changed {
			settings = append(settings, s.word)
		}
	}
	n := len(settings)
	if n == 0 {
		return "Changed " + name
	}
	list := settings[n-1]
	if n > 1 {
		list = strings.Join(settings[:n-1], ", ") + " and " + list
	}
	return "Changed the " + list + " of " + name
}

// attributeUndoneWords says what taking c back did.
func attributeUndoneWords(c attrchange.Change) string {
	name := "the attribute " + inQuotes(c.Name)
	switch c.Action {
	case "delete":
		return "Brought back " + name
	case "add", "put_back":
		return "Deleted " + name
	case "merge":
		return "Took " + name + " out of " + inQuotes(c.Into) + " again"
	}
	return "Undid the change to " + name
}

func (d *Docs) changeUndo(w http.ResponseWriter, r *http.Request) {
	var req api.UndoRequest
	// A change that needs no confirmation is undone with no body.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, docsMaxJSON))
	if err != nil || len(body) > 0 && json.Unmarshal(body, &req) != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p, batch := docsPrincipal(r), r.PathValue("batch")
	// Undo answers a change that was undone before as it does one it undoes now.
	var already bool
	if err := d.DB.R.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM attribute_changes WHERE batch = ? AND undone_at IS NOT NULL)`, batch).Scan(&already); err != nil {
		docsFail(w, err)
		return
	}
	c, err := d.Attributes.Undo(r.Context(), p, batch, req.Confirm)
	var impact *attrchange.ImpactError
	var refusal *attrchange.Refusal
	switch {
	case errors.As(err, &impact):
		impactRefusal(w, p, impact)
	case errors.As(err, &refusal):
		Error(w, http.StatusConflict, refusal.Text())
	case errors.Is(err, store.ErrNotFound):
		d.listUndo(w, r)
	case err != nil:
		docsFail(w, err)
	default:
		if already {
			JSON(w, http.StatusOK, undoneChange{Message: "Already undone"})
			return
		}
		d.audit(r, seclog.SettingChanged, map[string]any{"setting": "attribute", "action": "undo", "name": c.Name, "key": c.Key})
		words := attributeUndoneWords(c)
		if c.Action == "delete" || c.Action == "merge" {
			// The undo is done: what cannot be read now only leaves this unsaid.
			if set, err := attributes.Load(context.WithoutCancel(r.Context()), d.DB.R); err == nil {
				words += leftOff(set, c)
			}
		}
		JSON(w, http.StatusOK, undoneChange{Message: words})
	}
}

// leftOff says that what an undo brought back had no room among those on.
func leftOff(set attributes.Set, c attrchange.Change) string {
	on, off := 0, false
	for _, a := range set {
		if a.On() {
			on++
		} else if a.Key == c.Key {
			off = true
		}
	}
	if !off || on < limits.AttributesOn {
		return ""
	}
	return fmt.Sprintf(". %s is turned off: %d attributes are on already", inQuotes(c.Name), limits.AttributesOn)
}

// listUndo takes back a change to the values of a list.
func (d *Docs) listUndo(w http.ResponseWriter, r *http.Request) {
	u, err := d.Taxonomy.Undo(r.Context(), docsPrincipal(r), r.PathValue("batch"))
	var later *taxonomy.LaterChangeError
	var taken *taxonomy.NameTakenError
	var worded interface{ Text() string }
	// Only the words of an answer need the attributes' names.
	set, loadErr := attributes.Load(context.WithoutCancel(r.Context()), d.DB.R)
	if loadErr != nil {
		docsFail(w, loadErr)
		return
	}
	switch {
	case errors.As(err, &later):
		Error(w, http.StatusConflict, laterWords(set, later.Later))
	case errors.As(err, &taken):
		Error(w, http.StatusConflict, "Another value is now called "+inQuotes(taken.Name)+", so this can’t be undone")
	case errors.Is(err, taxonomy.ErrNotUndoable):
		Error(w, http.StatusBadRequest, "An undo can’t be undone")
	case errors.Is(err, taxonomy.ErrNameUnusable):
		Error(w, http.StatusConflict, taxonomy.NameUnusableText)
	case errors.As(err, &worded):
		Error(w, http.StatusConflict, worded.Text())
	case err != nil:
		docsFail(w, err)
	default:
		if !u.AlreadyUndone {
			d.audit(r, seclog.SettingChanged, map[string]any{"setting": "taxonomy", "kind": kindWord(set, u.Change.Kind), "action": "undo", "name": u.Change.OldName})
		}
		JSON(w, http.StatusOK, undoneChange{Message: undoneWords(set, u), OutOfReach: u.OutOfReach})
	}
}
