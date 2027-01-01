package web

import (
	"cmp"
	"context"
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
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// claudeChange is the row of a reprocessing, once worded. Undo is the address
// that takes it back, empty where the reader is offered none.
type claudeChange struct {
	What      string
	Documents int
	Who       string
	Undone    bool
	Undo      string
	// Run is the reprocessing the row is about, one of those of its press.
	Run   int64
	Again []api.RunAgain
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
	claude   bool          // Claude made it
	scan     bool          // Archive chose which of two scans to keep
	nameless bool          // who made it is left out
}

func (c claudeEntry) row() string {
	if c.batch == "" {
		return "h" + strconv.FormatInt(c.id, 10)
	}
	return c.batch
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
		row := claudeChange{Documents: r.Changed, What: runWords(members, r.Changed), Run: members[0].ID}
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
		out = append(out, claudeEntry{at: at.Unix(), user: user, batch: "r" + strconv.FormatInt(members[0].ID, 10), run: &row, claude: claude})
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
	vis, args := papersInReach(p)
	// The entries of an attribute that is off or deleted are left out.
	return `h.via_claude = 1 AND h.field NOT IN (SELECT value FROM json_each(?))
		AND (h.batch IS NOT NULL OR h.field IN ('trash', 'restored', 'collection'))
		AND NOT EXISTS (SELECT 1 FROM value_changes v WHERE v.batch = h.batch)
		AND NOT EXISTS (SELECT 1 FROM attribute_changes c WHERE c.batch = h.batch)
		AND (` + strings.Join(may, " OR ") + `) AND ` + vis, append([]any{jsonList(offFields(set))}, args...)
}

// scanScope is the condition on Archive's choices between two scans that p may
// hear of, each by its entry on the paper it kept, empty where p may hear of none.
func scanScope(p authz.Principal) (string, []any) {
	if !p.Has(authz.View) {
		return "", nil
	}
	seen, args := store.CopyEntryVisible(p, "h")
	vis, more := papersInReach(p)
	// The first two terms are written out for the index of these entries to serve.
	return `h.field = 'copy' AND h.user_id IS NULL AND h.user_gone = 0 AND h.via_claude = 0
		AND h.new ->> '$.answer' = h.new ->> '$.this' AND ` + seen + " AND " + vis, append(args, more...)
}

// heardEntries is the condition on the entries a line of changes to documents is
// worded from: Claude's, by claudeScope's where and args, and Archive's choices.
func heardEntries(p authz.Principal, where string, args []any) (string, []any) {
	choice, more := scanScope(p)
	switch {
	case where == "" && choice == "":
		return "0", nil
	case where == "":
		return choice, more
	case choice == "":
		return where, args
	}
	return "((" + where + ") OR (" + choice + "))", slices.Concat(args, more)
}

// scanNewest are the newest limit choices of a scan that p may hear of.
func (d *Docs) scanNewest(ctx context.Context, p authz.Principal, limit int) ([]claudeEntry, error) {
	where, args := scanScope(p)
	if where == "" {
		return nil, nil
	}
	//nolint:gosec // fixed text and scanScope's condition, which binds its values
	rows, err := d.DB.R.QueryContext(ctx, `SELECT h.id, h.at FROM history h INDEXED BY history_copy_by_archive
		CROSS JOIN documents d ON d.id = h.document_id WHERE `+where+` ORDER BY h.at DESC, h.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []claudeEntry
	for rows.Next() {
		c := claudeEntry{scan: true}
		if err := rows.Scan(&c.id, &c.at); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// papersInReach is the condition on documents d that p may hear of changes to
// them.
func papersInReach(p authz.Principal) (string, []any) {
	vis, args := authz.Visible(p, "d", authz.Live)
	if p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash) {
		trash, trashArgs := authz.Visible(p, "d", authz.InTrash)
		vis, args = "("+vis+" OR "+trash+")", append(args, trashArgs...)
	}
	return "(" + vis + ")", args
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

// collectionWords names a folder only to those who see it.
func collectionWords(p authz.Principal, to historyValue) string {
	if to.Name != "" && (p.AllCollections || slices.Contains(p.Collections, to.ID)) {
		return inQuotes(to.Name)
	}
	return "another folder"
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
		out += " on 1 paper"
	case u.Restored > 1:
		out += fmt.Sprintf(" on %d papers", u.Restored)
	}
	if u.Skipped == 1 {
		out += ". 1 was changed since and stays as it is"
	} else if u.Skipped > 1 {
		out += fmt.Sprintf(". %d were changed since and stay as they are", u.Skipped)
	}
	if u.OutOfReach == 1 {
		out += ". 1 paper is not yours to change"
	} else if u.OutOfReach > 1 {
		out += fmt.Sprintf(". %d papers are not yours to change", u.OutOfReach)
	}
	return out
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
	req, ok := undoBody(w, r)
	if !ok {
		return
	}
	p, batch := docsPrincipal(r), r.PathValue("batch")
	if r.URL.Query().Has("all") {
		d.undoThing(w, r, batch, req.Confirm)
		return
	}
	// The address of all the saves of a thing asks less than this one.
	if !p.Admin() {
		Error(w, http.StatusForbidden, "forbidden")
		return
	}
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

// undoBody reads what an undo was asked with; one that needs no confirmation
// may come with no body.
func undoBody(w http.ResponseWriter, r *http.Request) (req api.UndoRequest, ok bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, docsMaxJSON))
	if err != nil || len(body) > 0 && json.Unmarshal(body, &req) != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return req, false
	}
	return req, true
}

// listRefusal is how the refusal of an undo of a change to a list is answered,
// and status 0 where err is none.
func listRefusal(set attributes.Set, err error) (status int, words string) {
	var later *taxonomy.LaterChangeError
	var taken *taxonomy.NameTakenError
	var deleted *taxonomy.DeletedError
	switch {
	case errors.As(err, &later):
		return http.StatusConflict, laterWords(set, later.Later)
	case errors.As(err, &taken):
		return http.StatusConflict, "Another value is now called " + inQuotes(taken.Name) + ", so this can’t be undone"
	case errors.As(err, &deleted):
		return http.StatusConflict, deleted.Text()
	case errors.Is(err, taxonomy.ErrNotUndoable):
		return http.StatusBadRequest, "An undo can’t be undone"
	case errors.Is(err, taxonomy.ErrNameUnusable):
		return http.StatusConflict, taxonomy.NameUnusableText
	}
	return 0, ""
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
	// Only the words of an answer need the attributes' names.
	set, loadErr := attributes.Load(context.WithoutCancel(r.Context()), d.DB.R)
	if loadErr != nil {
		docsFail(w, loadErr)
		return
	}
	status, words := listRefusal(set, err)
	switch {
	case status != 0:
		Error(w, status, words)
	case err != nil:
		docsFail(w, err)
	default:
		if !u.AlreadyUndone {
			d.audit(r, seclog.SettingChanged, map[string]any{"setting": "taxonomy", "kind": kindWord(set, u.Change.Kind), "action": "undo", "name": u.Change.OldName})
		}
		JSON(w, http.StatusOK, undoneChange{Message: undoneWords(set, u), OutOfReach: u.OutOfReach})
	}
}
