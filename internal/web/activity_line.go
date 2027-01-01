package web

// A line of Changed is one change, or a run of them by one maker. Here they are
// grouped, worded and taken apart into the things they changed.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/money"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

const (
	// Changes one maker made this close together are one line, and the reader's
	// own quiet ones that much further apart. No line spans more than a day.
	lineGap   = 10 * 60
	quietGap  = 6 * 60 * 60
	lineSpan  = 24 * 60 * 60
	deskLines = 4
	// What matters to the desk is this new, and the reader's own quiet line is
	// looked for no further back than what can still be undone.
	deskRecent = 3 * lineSpan
	deskOwn    = 30 * lineSpan
	// How many papers one thing lists at a time.
	thingPapers = 50
	// A longer sentence is cut short on a narrow note.
	noteHolds = 48
)

// changeDetail answers GET /api/changes/{id}/{first} (perm view): the line, what
// undoing all of it does, or why nothing can, and the things it changed,
// heaviest first. It answers 404 for a line the reader is not shown.
type changeDetail struct {
	api.ChangeLine
	Undo   *lineUndo      `json:"undo"`
	Stays  string         `json:"stays,omitempty"`
	Things []changedThing `json:"changes"`
}

// lineUndo is the Undo of a whole line. Can of the Of things that stand can be
// undone. Does says what it does; where DoesBefore is set the page adds " before
// <time>" to its first sentence, in the reader's clock. At is where to post.
type lineUndo struct {
	At         string `json:"at"`
	Can        int    `json:"can"`
	Of         int    `json:"of"`
	Does       string `json:"does"`
	DoesBefore string `json:"does_before,omitempty"`
}

// changedThing is one attribute's settings, one name or one paper of a line, or
// the papers of one change: its saves are one. Where Rule is set, Was and Now
// are the words of a rule. Steps are its saves, newest first, where there are
// several. Documents are the papers of a change to papers, 50 at most, and Next
// the after of GET /api/changes/{id}/papers. Unseen means some of its papers are
// not the reader's to see. Undo is empty where it cannot be undone now, and Why
// says why. Deletes means undoing it deletes something.
type changedThing struct {
	ID        string                    `json:"id"`
	What      string                    `json:"what"`
	Tally     string                    `json:"tally,omitempty"`
	Rule      bool                      `json:"rule,omitempty"`
	Was       string                    `json:"was,omitempty"`
	Now       string                    `json:"now,omitempty"`
	Steps     []changeStep              `json:"steps,omitempty"`
	Documents []api.ReprocessedDocument `json:"documents,omitempty"`
	Next      string                    `json:"next,omitempty"`
	Unseen    bool                      `json:"unseen,omitempty"`
	Undo      string                    `json:"undo"`
	Why       string                    `json:"why,omitempty"`
	Deletes   bool                      `json:"deletes,omitempty"`
	Undone    bool                      `json:"undone"`
}

// changeStep is one save of a thing.
type changeStep struct {
	ID     string `json:"id"`
	At     string `json:"at"`
	Was    string `json:"was,omitempty"`
	Now    string `json:"now,omitempty"`
	Undo   string `json:"undo"`
	Undone bool   `json:"undone"`
}

// paperPage answers GET /api/changes/{id}/papers?after= (perm view): the next
// papers of a thing.
type paperPage struct {
	Documents []api.ReprocessedDocument `json:"documents"`
	Next      string                    `json:"next"`
	Unseen    bool                      `json:"unseen"`
}

// changeLine is the changes of one line, newest first.
type changeLine struct {
	changes []claudeEntry
	quiet   bool
	// closed: no older change can join it.
	closed bool
	// What the line has changed, and what others have changed since it began.
	things, others map[string]bool
}

func (l *changeLine) newest() claudeEntry { return l.changes[0] }
func (l *changeLine) oldest() claudeEntry { return l.changes[len(l.changes)-1] }

func (l *changeLine) add(c claudeEntry) {
	l.changes = append(l.changes, c)
	if l.quiet {
		for _, t := range c.things() {
			l.things[t] = true
		}
	}
}

// parts reports whether c removes, merges or splits something.
func (c claudeEntry) parts() bool {
	switch {
	case c.list != nil:
		return c.list.Action == taxonomy.ActionDelete || c.list.Action == taxonomy.ActionMerge || c.list.Action == taxonomy.ActionSplit
	case c.attr != nil:
		return c.attr.Action == "delete" || c.attr.Action == "merge"
	}
	return false
}

// things names the attributes and names of a list that c changed.
func (c claudeEntry) things() []string {
	var out []string
	if a := c.attr; a != nil {
		out = append(out, "a:"+a.Key)
		if a.IntoKey != "" {
			out = append(out, "a:"+a.IntoKey)
		}
	}
	if l := c.list; l != nil {
		for _, name := range []string{l.OldName, l.NewName} {
			if name != "" {
				out = append(out, "n:"+l.Kind+":"+strings.ToLower(name))
			}
		}
	}
	return out
}

// sameMaker reports whether older is by whoever made newer.
func sameMaker(newer, older claudeEntry) bool {
	// Where names are left out, one person alone uses Claude.
	same := newer.nameless || newer.user == older.user && (newer.claude || newer.user != 0)
	return same && newer.claude == older.claude
}

// groupLines splits the changes, newest first, into lines, newest first. The
// reader's own quiet changes make lines of their own, which others' changes run
// past. exhausted says there is no older change than these.
func groupLines(changes []claudeEntry, reader int64, exhausted bool) []*changeLine {
	var lines []*changeLine
	var open, quiet *changeLine
	join := func(l *changeLine, c claudeEntry, gap int64) bool {
		return l != nil && l.oldest().at-c.at <= gap && l.newest().at-c.at <= lineSpan
	}
	start := func(c claudeEntry, own bool) *changeLine {
		l := &changeLine{quiet: own, things: map[string]bool{}, others: map[string]bool{}}
		l.add(c)
		lines = append(lines, l)
		return l
	}
	for _, c := range changes {
		// The undo of an add is a delete that no later one is to bring back.
		if c.run != nil || c.attr != nil && c.attr.New.Undid != "" {
			start(c, false).closed = true
			open = nil
			continue
		}
		if reader != 0 && c.user == reader && !c.claude && !c.parts() {
			// Its net must not claim what another did to the same thing in between.
			claims := quiet != nil && slices.ContainsFunc(c.things(), func(t string) bool { return quiet.things[t] && quiet.others[t] })
			if !claims && join(quiet, c, quietGap) {
				quiet.add(c)
			} else {
				quiet = start(c, true)
			}
			continue
		}
		if quiet != nil && (c.claude || c.user != reader) {
			for _, t := range c.things() {
				quiet.others[t] = true
			}
		}
		if join(open, c, lineGap) && sameMaker(open.oldest(), c) {
			open.add(c)
		} else {
			open = start(c, false)
		}
	}
	last := int64(0)
	if len(changes) > 0 {
		last = changes[len(changes)-1].at
	}
	for _, l := range lines {
		gap := int64(lineGap)
		if l.quiet {
			gap = quietGap
		}
		current := l == open || l == quiet
		l.closed = l.closed || exhausted || !current || last < l.oldest().at-gap || last < l.newest().at-lineSpan
	}
	return lines
}

// matters reports whether the desk shows the line before the reader's own.
func (l *changeLine) matters(reader int64) bool {
	return slices.ContainsFunc(l.changes, func(c claudeEntry) bool {
		return c.takeable() || c.claude || c.parts() || c.user != reader
	})
}

func (c claudeEntry) takeable() bool { return c.run != nil && len(c.run.Again) > 0 }

// pickDesk is the desk's lines of these, newest first: up to three that matter
// of the last days, a run that can be taken up before the others, then the
// reader's own newest quiet one, then what is left.
func pickDesk(lines []*changeLine, now, reader int64) []*changeLine {
	var matter []*changeLine
	for _, l := range lines {
		if l.newest().at >= now-deskRecent && l.matters(reader) {
			matter = append(matter, l)
		}
	}
	slices.SortStableFunc(matter, func(a, b *changeLine) int {
		return cmp.Compare(btoi(b.newest().takeable()), btoi(a.newest().takeable()))
	})
	out := matter[:min(len(matter), deskLines-1)]
	if i := slices.IndexFunc(lines, func(l *changeLine) bool { return l.quiet && l.newest().at >= now-deskOwn }); i >= 0 {
		out = append(out, lines[i])
	}
	for _, l := range lines {
		if len(out) == deskLines {
			break
		}
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// paperEntry is one history entry of a change to papers.
type paperEntry struct {
	id, doc         int64
	row, field, who string
	old, new        sql.NullString
	title           string
	folderID        int64
	// next is the oldest later entry of the same paper and field that stands, 0
	// where there is none.
	next                 int64
	chosen, undone, open bool
	trashed              bool // the paper is in the Trash
}

// lineFacts is what wording the lines takes beside the changes themselves.
type lineFacts struct {
	p      authz.Principal
	set    attributes.Set
	papers map[string][]paperEntry // by row, oldest first
	listed map[string][]int64      // the papers a change to a list or an attribute wrote, by batch
	// Why a change to a list or an attribute can't be undone on its own, once
	// reasons has asked.
	why    map[string]string
	folder map[int64]string
}

func (d *Docs) lineFacts(ctx context.Context, p authz.Principal, set attributes.Set, where string, args []any, lines []*changeLine) (*lineFacts, error) {
	f := &lineFacts{p: p, set: set, papers: map[string][]paperEntry{}, listed: map[string][]int64{}, why: map[string]string{}, folder: map[int64]string{}}
	var batches, lists, attrs []string
	var singles []int64
	for _, l := range lines {
		for _, c := range l.changes {
			switch {
			case c.list != nil:
				lists = append(lists, c.batch)
			case c.attr != nil:
				attrs = append(attrs, c.batch)
			case c.run != nil:
			case c.batch == "":
				singles = append(singles, c.id)
			default:
				batches = append(batches, c.batch)
			}
		}
	}
	if len(batches)+len(singles) > 0 {
		if err := d.paperEntries(ctx, f, where, args, batches, singles); err != nil {
			return nil, err
		}
	}
	if len(lists)+len(attrs) > 0 {
		if err := d.listedPapers(ctx, f, slices.Concat(lists, attrs)); err != nil {
			return nil, err
		}
	}
	// The sheet of a line of several asks after them itself.
	var alone []claudeEntry
	for _, l := range lines {
		if len(l.changes) == 1 {
			alone = append(alone, l.changes...)
		}
	}
	if err := d.reasons(ctx, f, alone); err != nil {
		return nil, err
	}
	rows, err := d.DB.R.QueryContext(ctx, `SELECT id, name FROM collections`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		f.folder[id] = name
	}
	return f, rows.Err()
}

// reasons learns why each of the changes to lists and attributes can't be undone
// on its own.
func (d *Docs) reasons(ctx context.Context, f *lineFacts, changes []claudeEntry) error {
	var lists, attrs []string
	for _, c := range changes {
		switch {
		case c.list != nil:
			lists = append(lists, c.batch)
		case c.attr != nil:
			attrs = append(attrs, c.batch)
		}
	}
	if len(lists) > 0 {
		why, err := d.Taxonomy.Undoable(ctx, d.DB.R, lists)
		if err != nil {
			return err
		}
		maps.Copy(f.why, why)
	}
	if len(attrs) > 0 {
		why, err := d.Attributes.Undoable(ctx, d.DB.R, attrs)
		if err != nil {
			return err
		}
		maps.Copy(f.why, why)
	}
	return nil
}

// paperEntries reads the entries of these changes that claudeScope or scanScope
// keeps.
func (d *Docs) paperEntries(ctx context.Context, f *lineFacts, where string, args []any, batches []string, singles []int64) error {
	where, args = heardEntries(f.p, where, args)
	//nolint:gosec // fixed text, and heardEntries' condition, which binds its values
	rows, err := d.DB.R.QueryContext(ctx, `SELECT h.id, h.document_id, COALESCE(h.batch, 'h' || h.id), h.field, COALESCE(NULLIF(u.name, ''), u.email, ''),
		h.old, h.new, COALESCE(NULLIF(d.title, ''), d.filename), COALESCE(d.collection_id, 0), h.was_set IS 1, h.undone_at IS NOT NULL, d.trashed_at IS NOT NULL,
		COALESCE((SELECT MIN(o.id) FROM history o WHERE o.document_id = h.document_id AND o.field = h.field AND o.id > h.id AND o.undone_at IS NULL), 0)
		FROM history h CROSS JOIN documents d ON d.id = h.document_id LEFT JOIN users u ON u.id = h.user_id
		WHERE h.id IN (SELECT value FROM json_each(?) UNION ALL SELECT id FROM history WHERE batch IN (SELECT value FROM json_each(?)))
			AND `+where+` ORDER BY h.id`, append([]any{jsonList(singles), jsonList(batches)}, args...)...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e paperEntry
		if err := rows.Scan(&e.id, &e.doc, &e.row, &e.field, &e.who, &e.old, &e.new, &e.title, &e.folderID, &e.chosen, &e.undone, &e.trashed, &e.next); err != nil {
			return err
		}
		e.open = !e.undone && e.next == 0
		f.papers[e.row] = append(f.papers[e.row], e)
	}
	return rows.Err()
}

// listedPapers reads which papers the reader may see each change to a list or an
// attribute wrote on.
func (d *Docs) listedPapers(ctx context.Context, f *lineFacts, batches []string) error {
	vis, args := authz.Visible(f.p, "d", authz.Live)
	if attrchange.SeesTrash(f.p) {
		trash, trashArgs := authz.Visible(f.p, "d", authz.InTrash)
		vis, args = "("+vis+" OR "+trash+")", append(args, trashArgs...)
	}
	//nolint:gosec // fixed text and authz.Visible's condition, which binds its values
	rows, err := d.DB.R.QueryContext(ctx, `SELECT DISTINCT h.batch, h.document_id FROM history h CROSS JOIN documents d ON d.id = h.document_id
		WHERE h.batch IN (SELECT value FROM json_each(?)) AND `+vis, append([]any{jsonList(batches)}, args...)...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var batch string
		var doc int64
		if err := rows.Scan(&batch, &doc); err != nil {
			return err
		}
		f.listed[batch] = append(f.listed[batch], doc)
	}
	return rows.Err()
}

// offered is the address that takes back the change to papers as a whole, "" where
// p may not.
func (d *Docs) offered(ctx context.Context, f *lineFacts, row string) (string, error) {
	var open []int64
	for _, e := range f.papers[row] {
		if e.open {
			open = append(open, e.id)
		}
	}
	ok, err := d.Store.OffersUndo(ctx, f.p, open)
	if err != nil || !ok {
		return "", err
	}
	if strings.HasPrefix(row, "h") {
		if _, err := strconv.ParseInt(row[1:], 10, 64); err == nil {
			return "/api/history/" + row[1:] + "/undo", nil
		}
	}
	return "/api/bulk/" + row + "/undo", nil
}

// state is what has become of one change.
type state struct{ undone, replaced bool }

func (f *lineFacts) state(c claudeEntry) state {
	switch {
	case c.list != nil:
		return state{undone: c.list.Undone}
	case c.attr != nil:
		return state{undone: c.attr.Undone}
	case c.run != nil:
		return state{undone: c.run.Undone}
	}
	var open, undone int
	for _, e := range f.papers[c.row()] {
		open += btoi(e.open)
		undone += btoi(e.undone)
	}
	return state{undone: open == 0 && undone > 0, replaced: open == 0 && undone == 0}
}

// undo is the address that takes back the change c alone, "" where nothing can
// be undone now, and why.
func (d *Docs) undoAddress(ctx context.Context, f *lineFacts, c claudeEntry) (address, why string, err error) {
	s := f.state(c)
	switch {
	case s.undone:
		return "", "", nil
	case c.run != nil:
		return c.run.Undo, "", nil
	case c.list != nil || c.attr != nil:
		if why = f.barred(c, f.why[c.batch]); why != "" {
			return "", why, nil
		}
		return "/api/changes/" + c.batch + "/undo", "", nil
	case s.replaced:
		return "", whyLater, nil
	}
	if why, err = d.heldOff(ctx, f, c.batch); err != nil || why != "" {
		return "", why, err
	}
	address, err = d.offered(ctx, f, c.row())
	if err == nil && address == "" {
		why = f.whyNotOffered(c)
	}
	return address, why, err
}

// whyNotOffered is why nothing that stands of c, a change to papers, can be
// undone now.
func (f *lineFacts) whyNotOffered(c claudeEntry) string {
	if f.folderGone(c) {
		return whyFolder
	}
	why := whyNever
	for _, e := range f.papers[c.row()] {
		switch {
		// Taking a paper out of the Trash has no undo.
		case e.undone || e.field == "restored":
		case e.field == "trash" && !f.p.Has(authz.Restore), e.field == "copy" && !f.p.Has(authz.Edit|authz.Trash):
			return whyOther
		case e.field != "trash" && e.trashed:
			why = whyTrash
		}
	}
	return why
}

// folderGone reports whether c moved a paper out of a folder that has been
// deleted since, for who sees every folder.
func (f *lineFacts) folderGone(c claudeEntry) bool {
	return f.p.AllCollections && slices.ContainsFunc(f.papers[c.row()], func(e paperEntry) bool {
		_, there := f.folder[readValue(e.old.String).ID]
		return e.field == "collection" && !e.undone && e.old.Valid && !there
	})
}

// heldOff says that some of a batch of changes to papers that stands is of an
// attribute that is off or deleted, for which its undo is refused whole. One the
// reader does not hear of is passed over.
func (d *Docs) heldOff(ctx context.Context, f *lineFacts, batch string) (why string, err error) {
	if batch == "" {
		return "", nil
	}
	rows, err := d.DB.R.QueryContext(ctx, `SELECT DISTINCT field FROM history WHERE batch = ? AND undone_at IS NULL`, batch)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var off []attributes.Attribute
	for rows.Next() {
		var field string
		if err := rows.Scan(&field); err != nil {
			return "", err
		}
		if a, ok := f.set.ByKey(attributes.KeyOfHistoryField(field)); ok && !a.On() {
			off = append(off, a)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	for _, a := range off {
		if heard, err := store.HearsKey(ctx, d.DB.R, f.p, a); err != nil {
			return "", err
		} else if heard && a.DeletedAt != 0 {
			return whyDeleted, nil
		} else if heard {
			return whyOff, nil
		}
	}
	return "", nil
}

// barred is why a change to a list or an attribute can't be undone, given what
// its package says of it.
func (f *lineFacts) barred(c claudeEntry, why string) string {
	switch a := c.attr; {
	case why == whyTaken && c.list != nil && !seesEverything(f.p):
		// By a value the reader may not see, perhaps.
		return whyNever
	case why != "":
		return why
	case c.list != nil && c.list.Action == taxonomy.ActionSplit:
		return whyNever
	case a == nil:
		return ""
	case !a.CanUndo:
		return "Older than 30 days"
	// Deleting or taking apart an attribute reaches into every folder.
	case !seesEverything(f.p) && (a.Action == "add" || a.Action == "put_back" || a.Action == "merge"):
		return whyOther
	}
	return ""
}

// unit is one thing a sentence counts: an attribute's settings, one other change
// to it or to a list, or one paper.
type unit struct {
	weight int
	group  string
	name   string // of the attribute, the value or the paper; "" where hidden
	other  string // the new name, or what it was merged into or split off
	kind   string // the list's attribute
	paper  *paperNet
	turned string // "on" or "off" where that was saved with other settings
}

const (
	weightTrash = iota
	weightDelete
	weightMerge
	weightSplit
	weightMove
	weightAdd
	weightRename
	weightOn
	weightRule
	weightRest
)

// units are what the changes of a line, newest first, are counted as.
func (f *lineFacts) units(changes []claudeEntry) []unit {
	var out []unit
	edits := map[string]int{}
	var editOf [][]*attrchange.Change
	var papers []claudeEntry
	var at []int // where each attribute's edits stand in out
	for _, c := range changes {
		switch {
		case c.attr != nil && c.attr.Action == "edit":
			i, ok := edits[c.attr.Key]
			if !ok {
				i = len(editOf)
				edits[c.attr.Key], editOf, at = i, append(editOf, nil), append(at, len(out))
				out = append(out, unit{})
			}
			editOf[i] = append(editOf[i], c.attr)
		case c.attr != nil:
			u := unit{name: c.attr.Name, other: c.attr.Into, kind: c.attr.Key, group: "attr." + c.attr.Action, weight: weightAdd}
			switch c.attr.Action {
			case "delete":
				u.weight = weightDelete
			case "merge":
				u.weight = weightMerge
			}
			out = append(out, u)
		case c.list != nil:
			l := c.list
			u := unit{name: l.OldName, other: l.NewName, kind: l.Kind, group: "list." + l.Action}
			switch l.Action {
			case taxonomy.ActionDelete:
				u.weight = weightDelete
			case taxonomy.ActionMerge:
				u.weight = weightMerge
			case taxonomy.ActionSplit:
				u.weight, u.name, u.other = weightSplit, l.NewName, l.OldName
			default:
				u.weight = weightRename
				// An earlier rename of the same value: it went from that name to the last.
				later := func(x unit) bool { return x.group == u.group && x.kind == u.kind && u.other != "" && x.name == u.other }
				if i := slices.IndexFunc(out, later); i >= 0 {
					out[i].name = u.name
					continue
				}
			}
			out = append(out, u)
		case c.run == nil:
			papers = append(papers, c)
		}
	}
	for i, saves := range editOf {
		out[at[i]] = editUnit(saves)
	}
	for i, u := range out {
		if u.group == "list."+taxonomy.ActionRename && u.name != "" && u.name == u.other {
			out[i].group, out[i].weight = "list.back", weightRest
		}
	}
	return append(out, f.paperUnits(papers)...)
}

// netPatch is the oldest old and the newest new of each setting the saves,
// newest first, changed.
func netPatch(saves []*attrchange.Change) (was, now attrchange.Patch) {
	for _, s := range saves {
		o, n := s.Old, s.New
		if n.Name != nil {
			was.Name, now.Name = o.Name, cmp.Or(now.Name, n.Name)
		}
		if n.Rule != nil {
			was.Rule, now.Rule = o.Rule, cmp.Or(now.Rule, n.Rule)
		}
		if n.On != nil {
			was.On, now.On = o.On, cmp.Or(now.On, n.On)
		}
		if n.Unsure != nil {
			was.Unsure, now.Unsure = o.Unsure, cmp.Or(now.Unsure, n.Unsure)
		}
		if n.OnRows != nil {
			was.OnRows, now.OnRows = o.OnRows, cmp.Or(now.OnRows, n.OnRows)
		}
		if n.Everywhere != nil {
			was.Everywhere, now.Everywhere = o.Everywhere, cmp.Or(now.Everywhere, n.Everywhere)
		}
		if n.Collections != nil {
			was.Collections, now.Collections = o.Collections, cmp.Or(now.Collections, n.Collections)
		}
	}
	return was, now
}

// patched lists what a patch changed, without what came back to what it was,
// or all of it where nothing else did.
func patched(was, now attrchange.Patch) (words []string, back bool) {
	var same []string
	add := func(word string, changed, again bool) {
		switch {
		case changed && again:
			same = append(same, word)
		case changed:
			words = append(words, word)
		}
	}
	add("name", now.Name != nil, equal(was.Name, now.Name))
	add("rule", now.Rule != nil, equal(was.Rule, now.Rule))
	add("on", now.On != nil, equal(was.On, now.On))
	collections := was.Collections != nil && now.Collections != nil && slices.Equal(*was.Collections, *now.Collections)
	add("collections", now.Everywhere != nil || now.Collections != nil,
		(now.Everywhere == nil || equal(was.Everywhere, now.Everywhere)) && (now.Collections == nil || collections))
	add("answer when unsure", now.Unsure != nil, equal(was.Unsure, now.Unsure))
	add("place on rows", now.OnRows != nil, equal(was.OnRows, now.OnRows))
	if len(words) == 0 {
		return same, len(same) > 0
	}
	return words, false
}

func equal[T comparable](a, b *T) bool { return a != nil && b != nil && *a == *b }

func editUnit(saves []*attrchange.Change) unit {
	was, now := netPatch(saves)
	words, back := patched(was, now)
	u := unit{name: saves[0].Name, kind: saves[0].Key, weight: weightRest, group: "edit.many"}
	switch {
	case back:
		u.group = "edit.back"
	case len(words) == 1:
		switch words[0] {
		case "name":
			u.group, u.weight, u.name, u.other = "edit.name", weightRename, deref(was.Name), deref(now.Name)
		case "rule":
			u.group, u.weight = "edit.rule", weightRule
			switch {
			case deref(was.Rule) == "":
				u.other = "wrote"
			case deref(now.Rule) == "":
				u.other = "removed"
			}
		case "on":
			u.group, u.weight = "edit.off", weightOn
			if now.On != nil && *now.On {
				u.group = "edit.on"
			}
		case "collections":
			u.group = "edit.where"
		case "answer when unsure":
			u.group, u.other = "edit.ask", "to leave it empty"
			switch *now.Unsure {
			case attributes.Guess:
				u.other = "to use its best guess"
			case attributes.AskMe:
				u.other = "to ask"
			}
		default:
			u.group, u.other = "edit.rows", "off"
			if now.OnRows != nil && *now.OnRows {
				u.other = "on"
			}
		}
	case len(words) > 1:
		if slices.Contains(words, "on") && now.On != nil && !equal(was.On, now.On) {
			u.turned = "off"
			if *now.On {
				u.turned = "on"
			}
			words = slices.DeleteFunc(words, func(w string) bool { return w == "on" })
		}
		// "The on of" an attribute says nothing: only these read as parts of it.
		if !slices.ContainsFunc(words, func(w string) bool { return w != "name" && w != "rule" && w != "collections" }) {
			u.other = join(words)
		}
		if slices.Contains(words, "rule") {
			u.weight = weightRule
		}
	}
	return u
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// join is "a", "a and b" or "a, b and c".
func join(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// sentence says what the changes, newest first, did: the heaviest of it, and how
// many other things, as many as the sheet has rows for them.
func (f *lineFacts) sentence(changes []claudeEntry) string {
	if changes[0].run != nil {
		return changes[0].run.What
	}
	units := f.units(changes)
	if len(units) == 0 {
		return "Changed something"
	}
	same := heaviest(units)
	if _, alike := f.besides(same); alike && len(same) == len(units) {
		return f.say(same, true)
	}
	things := f.lineThings(changes)
	group := heaviest(f.units(things[0].changes))[0].group
	told := map[string]bool{}
	rest := 0
	for _, t := range things {
		if heaviest(f.units(t.changes))[0].group != group {
			rest++
			continue
		}
		for _, c := range t.changes {
			told[c.row()] = true
		}
	}
	units = f.units(slices.DeleteFunc(slices.Clone(changes), func(c claudeEntry) bool { return !told[c.row()] }))
	same = heaviest(units)
	rest += btoi(len(units) > len(same))
	if _, alike := f.besides(same); !alike {
		for i := range same {
			more, _ := f.besides(same[i : i+1])
			rest += btoi(more != "")
		}
	}
	out := f.say(same, rest == 0)
	if rest == 1 {
		out += ", and 1 more change"
	} else if rest > 1 {
		out += fmt.Sprintf(", and %d more changes", rest)
	}
	return out
}

// heaviest are the units that are of one group with the heaviest, the first of
// its weight.
func heaviest(units []unit) (same []unit) {
	first := slices.MinFunc(units, func(a, b unit) int { return cmp.Compare(a.weight, b.weight) })
	for _, u := range units {
		if u.group == first.group {
			same = append(same, u)
		}
	}
	return same
}

// besides names what else was changed on papers that went to the Trash or came
// out of it, where that is alike on all of them.
func (f *lineFacts) besides(units []unit) (details string, alike bool) {
	for i, u := range units {
		var names string
		if u.group == "trash" || u.group == "restored" {
			names = f.detailNames(u.paper)
			if names == "" && u.paper.net["collection"] != nil {
				names = "folder"
			}
		}
		if i > 0 && names != details {
			return "", false
		}
		details = names
	}
	return details, true
}

// claudeSays is a sentence of what Claude did; a run keeps its own words.
func claudeSays(sentence string) string {
	r, n := utf8.DecodeRuneInString(sentence)
	return "Claude " + string(unicode.ToLower(r)) + sentence[n:]
}

// plural is what a list's values are called, two or more.
func (f *lineFacts) plural(kind string) string {
	switch word := f.kindWord(kind); word {
	case "person":
		return "people"
	case "Account", "account":
		return "accounts"
	case "sender", "type", "tag":
		return word + "s"
	default:
		return word + " names"
	}
}

func (f *lineFacts) kindWord(kind string) string { return kindWord(f.set, kind) }

// some lists two of the names and how many more, or all of up to three. A name
// that is hidden is never listed.
func some(units []unit) string {
	var names []string
	for _, u := range units {
		if u.name != "" {
			names = append(names, u.name)
		}
	}
	for i := range names {
		names[i] = plain(names[i])
	}
	if len(units) > 3 && len(names) > 2 {
		names = names[:2]
	}
	if more := len(units) - len(names); more > 0 && len(names) > 0 {
		names = append(names, fmt.Sprintf("%d more", more))
	}
	return join(names)
}

func plain(name string) string {
	q := inQuotes(name)
	return strings.TrimSuffix(strings.TrimPrefix(q, "‘"), "’")
}

// say words the units of one group; listed lets it name them.
func (f *lineFacts) say(units []unit, listed bool) string {
	u, n := units[0], len(units)
	if u.paper != nil {
		return f.sayPapers(units)
	}
	allSame := func(of func(unit) string) bool {
		return !slices.ContainsFunc(units, func(x unit) bool { return of(x) != of(u) })
	}
	attrs := fmt.Sprintf("%d attributes", n)
	named := func(verb string) string {
		if !listed {
			return verb + " " + attrs
		}
		return verb + " " + attrs + ": " + some(units)
	}
	switch u.group {
	case "attr.add", "attr.put_back", "attr.delete", "attr.merge":
		verb := map[string]string{"attr.add": "Added", "attr.put_back": "Put back", "attr.delete": "Deleted", "attr.merge": "Merged"}[u.group]
		if u.group == "attr.merge" {
			into := func(x unit) string { return x.other }
			switch {
			case n == 1:
				return "Merged the attribute " + inQuotes(u.name) + " into " + inQuotes(u.other)
			case allSame(into):
				return "Merged " + attrs + " into " + inQuotes(u.other)
			}
			return "Merged " + attrs
		}
		if n == 1 {
			return verb + " the attribute " + inQuotes(u.name)
		}
		return named(verb)
	case "edit.back":
		if n == 1 {
			return "Changed " + inQuotes(u.name) + " and put it back"
		}
		return "Changed " + attrs + " and put them back"
	case "edit.name":
		if n == 1 {
			return "Renamed the attribute " + inQuotes(u.name) + " to " + inQuotes(u.other)
		}
		return "Renamed " + attrs
	case "edit.rule":
		verb := "Reworded"
		if u.other == "wrote" && allSame(func(x unit) string { return x.other }) {
			verb = "Wrote"
		} else if u.other == "removed" && allSame(func(x unit) string { return x.other }) {
			verb = "Removed"
		}
		if n == 1 {
			switch verb {
			case "Wrote":
				return "Wrote a rule for " + inQuotes(u.name)
			case "Removed":
				return "Removed the rule of " + inQuotes(u.name)
			}
			return "Reworded the rule of " + inQuotes(u.name)
		}
		switch verb {
		case "Wrote":
			return "Wrote rules for " + attrs
		case "Removed":
			return "Removed the rules of " + attrs
		}
		return "Rewrote the rules of " + attrs
	case "edit.on", "edit.off":
		verb := map[string]string{"edit.on": "Turned on ", "edit.off": "Turned off "}[u.group]
		if n == 1 {
			return verb + inQuotes(u.name)
		}
		return verb + attrs
	case "edit.where":
		if n == 1 {
			return "Changed where " + inQuotes(u.name) + " is used"
		}
		return "Changed where " + attrs + " are used"
	case "edit.ask":
		if n == 1 {
			return "Set " + inQuotes(u.name) + " " + u.other + " when unsure"
		}
		return "Changed when " + attrs + " ask"
	case "edit.rows":
		if n > 1 {
			return "Changed what the rows show"
		}
		if u.other == "on" {
			return "Put " + inQuotes(u.name) + " on the rows"
		}
		return "Took " + inQuotes(u.name) + " off the rows"
	case "edit.many":
		if n > 1 {
			return "Changed " + attrs
		}
		if u.turned != "" {
			return "Turned " + u.turned + " " + inQuotes(u.name) + " and changed its " + cmp.Or(u.other, "settings")
		}
		if u.other == "" {
			return "Changed the attribute " + inQuotes(u.name)
		}
		return "Changed the " + u.other + " of " + inQuotes(u.name)
	}
	return f.sayList(units, listed)
}

func (f *lineFacts) sayList(units []unit, listed bool) string {
	u, n := units[0], len(units)
	one := func(name string) string {
		if name == "" {
			return nameless(f.set, u.kind)
		}
		return f.kindWord(u.kind) + " " + inQuotes(name)
	}
	oneList := !slices.ContainsFunc(units, func(x unit) bool { return x.kind != u.kind })
	names := func(n int) string {
		if oneList {
			return fmt.Sprintf("%d %s", n, f.plural(u.kind))
		}
		return fmt.Sprintf("%d names", n)
	}
	sameOther := u.other != "" && oneList && !slices.ContainsFunc(units, func(x unit) bool { return x.other != u.other })
	to := func(word, name string) string {
		if name == "" {
			return ""
		}
		return word + inQuotes(name)
	}
	switch u.group {
	case "list." + taxonomy.ActionRename:
		if n == 1 {
			return "Renamed " + one(u.name) + to(" to ", u.other)
		}
		return "Renamed " + names(n)
	case "list.back":
		if n == 1 {
			return "Renamed " + one(u.name) + " and put it back"
		}
		return "Renamed " + names(n) + " and put them back"
	case "list." + taxonomy.ActionMerge:
		switch {
		case n == 1:
			return "Merged " + one(u.name) + " into " + cmp.Or(to("", u.other), "another")
		case sameOther:
			return "Merged " + names(n) + " into " + inQuotes(u.other)
		}
		return "Merged " + names(n)
	case "list." + taxonomy.ActionDelete:
		if n == 1 {
			return "Deleted " + one(u.name)
		}
		if !oneList {
			kinds := map[string]bool{}
			for _, x := range units {
				kinds[x.kind] = true
			}
			return fmt.Sprintf("Deleted %d names from %d lists", n, len(kinds))
		}
		if list := some(units); listed && list != "" {
			return "Deleted " + names(n) + ": " + list
		}
		return "Deleted " + names(n)
	}
	switch {
	case n == 1:
		return "Split " + one(u.name) + " off " + cmp.Or(to("", u.other), "another")
	case sameOther:
		return "Split " + names(n) + " off " + inQuotes(u.other)
	}
	return "Split " + names(n)
}

// paperNet is what the line did to one paper: of each field, what it held before
// and after.
type paperNet struct {
	doc    int64
	title  string
	folder string
	// fields in the order they were first changed, and whether each was chosen.
	fields []string
	net    map[string]*fieldNet
}

type fieldNet struct {
	old, new sql.NullString
	chosen   bool
	// last is the newest entry of the field.
	last int64
}

// paperNets is the papers the changes, newest first, wrote on, newest first. What
// was undone is left out where some of it stands.
func (f *lineFacts) paperNets(changes []claudeEntry) []*paperNet {
	var entries []paperEntry
	for _, c := range changes {
		entries = append(entries, f.papers[c.row()]...)
	}
	if slices.ContainsFunc(entries, func(e paperEntry) bool { return e.open }) {
		entries = slices.DeleteFunc(entries, func(e paperEntry) bool { return e.undone })
	}
	slices.SortStableFunc(entries, func(a, b paperEntry) int { return cmp.Compare(a.id, b.id) })
	byDoc := map[int64]*paperNet{}
	var out []*paperNet
	for _, e := range entries {
		p := byDoc[e.doc]
		if p == nil {
			p = &paperNet{doc: e.doc, title: e.title, folder: f.bareFolder(historyValue{ID: e.folderID, Name: f.folder[e.folderID]}), net: map[string]*fieldNet{}}
			byDoc[e.doc], out = p, append(out, p)
		}
		n := p.net[e.field]
		if n == nil {
			n = &fieldNet{old: e.old}
			p.net[e.field], p.fields = n, append(p.fields, e.field)
		}
		n.new, n.chosen, n.last = e.new, e.chosen, e.id
	}
	for _, p := range out {
		// Of a move to the Trash and back, the later says where the paper is.
		if gone, back := p.net["trash"], p.net["restored"]; gone != nil && back != nil {
			earlier := "trash"
			if back.last < gone.last {
				earlier = "restored"
			}
			delete(p.net, earlier)
			p.fields = slices.DeleteFunc(p.fields, func(field string) bool { return field == earlier })
		}
		// What came back to what it was is no change beside what did not.
		changed := slices.DeleteFunc(slices.Clone(p.fields), func(field string) bool { return p.net[field].same() })
		if len(changed) == 0 {
			continue
		}
		for _, field := range p.fields {
			if !slices.Contains(changed, field) && field != "trash" && field != "restored" {
				delete(p.net, field)
			}
		}
		p.fields = slices.DeleteFunc(p.fields, func(field string) bool { return p.net[field] == nil })
	}
	slices.Reverse(out)
	return out
}

func (n *fieldNet) same() bool { return n.old.Valid && n.new.Valid && n.old.String == n.new.String }

// bareFolder names a folder, without quotes, only to those who see it.
func (f *lineFacts) bareFolder(v historyValue) string {
	if v.Name != "" && (f.p.AllCollections || slices.Contains(f.p.Collections, v.ID)) {
		return plain(v.Name)
	}
	return "another folder"
}

func (f *lineFacts) paperUnits(changes []claudeEntry) []unit {
	var out []unit
	for _, p := range f.paperNets(changes) {
		u := unit{name: p.title, paper: p, weight: weightRest}
		_, trashed := p.net["trash"]
		_, restored := p.net["restored"]
		_, moved := p.net["collection"]
		_, titled := p.net["title"]
		single := len(p.fields) == 1
		back := !slices.ContainsFunc(p.fields, func(field string) bool { return !p.net[field].same() })
		switch {
		case p.net["copy"] != nil:
			u.group = "scan"
		case trashed:
			u.group, u.weight = "trash", weightTrash
		case restored:
			u.group = "restored"
		case single && p.net[p.fields[0]].chosen && store.SamePeople(p.fields[0], p.net[p.fields[0]].old, p.net[p.fields[0]].new):
			u.group = "tookback"
		case back:
			u.group = "back"
		case moved && single:
			u.group, u.weight = "move", weightMove
		case moved:
			u.group, u.weight = "move:"+f.detailNames(p), weightMove
		case single && titled:
			u.group, u.weight = "title", weightRename
		case single:
			u.group = "field:" + p.fields[0]
		default:
			u.group = "details:" + f.detailNames(p)
		}
		out = append(out, u)
	}
	return out
}

// detailNames names the details, other than the folder, changed on p.
func (f *lineFacts) detailNames(p *paperNet) string {
	var names []string
	for _, field := range []string{"title", "date"} {
		if p.net[field] != nil {
			names = append(names, field)
		}
	}
	for _, a := range f.set {
		if field := attributes.HistoryField(a.Key); field != "title" && field != "date" && p.net[field] != nil {
			names = append(names, f.set.Word(field))
		}
	}
	return join(names)
}

func (f *lineFacts) sayPapers(units []unit) string {
	u, n := units[0], len(units)
	them, their, its := inQuotes(u.name), "its", "it"
	if n > 1 {
		them, their, its = fmt.Sprintf("%d papers", n), "their", "them"
	}
	all := func(of func(*paperNet) string) (string, bool) {
		first := of(u.paper)
		return first, !slices.ContainsFunc(units, func(x unit) bool { return of(x.paper) != first })
	}
	target := func(p *paperNet) string {
		return collectionWords(f.p, readValue(p.net["collection"].new.String))
	}
	besides := ""
	if details, _ := f.besides(units); details != "" {
		besides = " and changed " + their + " " + details
	}
	switch group, detail, _ := strings.Cut(u.group, ":"); group {
	case "scan":
		return "Kept one of two scans of " + them
	case "trash":
		return "Moved " + them + " to Trash" + besides
	case "restored":
		return "Took " + them + " out of the Trash" + besides
	case "back":
		return "Changed " + them + " and put " + its + " back"
	case "tookback":
		return "Took back the answer about people on " + them
	case "move":
		to, same := all(target)
		switch {
		case detail != "":
			if !same {
				to = "other folders"
			}
			return "Moved " + them + " to " + to + " and changed " + their + " " + detail
		case n == 1:
			from := collectionWords(f.p, readValue(u.paper.net["collection"].old.String))
			return "Moved " + them + " from " + from + " to " + to
		case same:
			return "Moved " + them + " to " + to
		}
		return "Moved " + them + " to other folders"
	case "title":
		if n > 1 {
			return "Renamed " + them
		}
		was := readText(u.paper.net["title"].old.String)
		now := readText(u.paper.net["title"].new.String)
		if was == "" {
			return "Set the title to " + inQuotes(now)
		}
		return "Renamed " + inQuotes(was) + " to " + inQuotes(now)
	case "details":
		return "Changed the " + detail + " of " + them
	}
	return f.sayField(units, u.paper.fields[0], them)
}

func (f *lineFacts) sayField(units []unit, field, them string) string {
	u, n := units[0], len(units)
	net := u.paper.net[field]
	key := attributes.KeyOfHistoryField(field)
	a, _ := f.set.ByKey(key)
	word := f.set.Word(field)
	if field == "note" || a.Builtin == "note" {
		subject := "note of " + them
		if n > 1 {
			subject = "notes of " + them
		}
		switch {
		case !slices.ContainsFunc(units, func(x unit) bool { return readText(x.paper.net[field].new.String) != "" }):
			return "Cleared the " + subject
		case n == 1 && readText(net.old.String) == "":
			return "Wrote the " + subject
		}
		return "Rewrote the " + subject
	}
	if a.Kind == attributes.Several {
		return f.sayNames(units, field, them)
	}
	if n > 1 {
		now := f.value(field, u.paper.net[field].new)
		same := !slices.ContainsFunc(units, func(x unit) bool { return f.value(field, x.paper.net[field].new) != now })
		empty := !slices.ContainsFunc(units, func(x unit) bool { return f.value(field, x.paper.net[field].new) != "" })
		switch {
		case empty:
			return "Cleared the " + word + " of " + them
		case same:
			return "Set the " + word + " of " + them + " to " + f.quoted(field, now)
		}
		return "Changed the " + word + " of " + them
	}
	was, now := f.value(field, net.old), f.value(field, net.new)
	switch {
	case now == "":
		return "Cleared the " + word + " of " + them
	case was == "":
		return "Set the " + word + " of " + them + " to " + f.quoted(field, now)
	}
	return "Changed the " + word + " of " + them + " from " + f.quoted(field, was) + " to " + f.quoted(field, now)
}

func (f *lineFacts) sayNames(units []unit, field, them string) string {
	word := f.kindWord(attributes.KeyOfHistoryField(field))
	var added, removed []string
	for i, u := range units {
		n := u.paper.net[field]
		a, r := nameDiff(n.old.String, n.new.String)
		if i > 0 && (!slices.Equal(a, added) || !slices.Equal(r, removed)) {
			return "Changed the " + f.set.Word(field) + " of " + them
		}
		added, removed = a, r
	}
	switch {
	case len(added) == 1 && len(removed) == 0:
		return "Added " + word + " " + inQuotes(added[0]) + " to " + them
	case len(removed) == 1 && len(added) == 0:
		return "Took " + word + " " + inQuotes(removed[0]) + " off " + them
	}
	return "Changed the " + f.set.Word(field) + " of " + them
}

// nameDiff is the names that came and that went.
func nameDiff(old, now string) (added, removed []string) {
	before, after := refNamesOf(old), refNamesOf(now)
	missing := func(from, in []string) []string {
		return slices.DeleteFunc(slices.Clone(from), func(n string) bool { return slices.Contains(in, n) })
	}
	return missing(after, before), missing(before, after)
}

func refNamesOf(recorded string) []string {
	var refs []struct{ Name string }
	_ = json.Unmarshal([]byte(recorded), &refs)
	out := []string{}
	for _, r := range refs {
		out = append(out, r.Name)
	}
	return out
}

// value is what a field's recorded value holds, "" for nothing.
func (f *lineFacts) value(field string, recorded sql.NullString) string {
	raw := recorded.String
	a, _ := f.set.ByKey(attributes.KeyOfHistoryField(field))
	switch {
	case field == "date" || a.Kind == attributes.Date:
		s := readText(raw)
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t.Format("2 Jan 2006")
		}
		return s
	case field == "title" || field == "note" || a.Kind == attributes.Text:
		return readText(raw)
	case a.Kind == attributes.Several:
		return strings.Join(refNamesOf(raw), ", ")
	case a.Kind == attributes.Amount:
		var m struct {
			Amount   *int64
			Currency string
		}
		if _ = json.Unmarshal([]byte(raw), &m); m.Amount == nil {
			return ""
		}
		return money.Format(*m.Amount, m.Currency)
	}
	v := readValue(raw)
	return cmp.Or(v.Printed, v.Name)
}

// quoted puts a name or text of a detail in quotes; dates and amounts go bare.
func (f *lineFacts) quoted(field, value string) string {
	a, _ := f.set.ByKey(attributes.KeyOfHistoryField(field))
	if field == "date" || a.Kind == attributes.Date || a.Kind == attributes.Amount {
		return value
	}
	return inQuotes(value)
}

// wholeLine is the line as the API gives it. Several changes are taken back from
// the sheet, which alone says how to.
func (d *Docs) wholeLine(ctx context.Context, f *lineFacts, l *changeLine) (api.ChangeLine, error) {
	newest, oldest, told := l.newest(), l.oldest(), f.told(l.changes)
	out := api.ChangeLine{ID: newest.row(), First: oldest.row(), At: settingsTime(newest.at), From: settingsTime(oldest.at),
		Claude: newest.claude, Changes: len(l.changes), What: f.sentence(told)}
	if newest.claude && newest.run == nil {
		out.What = claudeSays(out.What)
	}
	if !newest.nameless {
		out.Maker = newest.user
		out.Who = f.who(newest)
	}
	replaced := 0
	standing := false
	for _, c := range l.changes {
		s := f.state(c)
		out.TakenBack += btoi(s.undone)
		replaced += btoi(s.replaced)
		standing = standing || !s.undone && !s.replaced
	}
	out.Undone = out.TakenBack > 0 && !standing
	out.Replaced = replaced == len(l.changes)

	out.Documents = len(f.lineDocuments(told))
	out.Trash = slices.ContainsFunc(f.paperNets(told), func(p *paperNet) bool { return p.net["trash"] != nil })
	if r := newest.run; r != nil {
		out.Run, out.Again, out.Documents = r.Run, r.Again, r.Documents
		if r.Documents > 0 {
			out.Tally = papersTally(r.Documents)
		}
	}
	out.Tally = cmp.Or(out.Tally, f.tally(l.changes, out.Documents))
	out.See = newest.run == nil && f.see(l.changes, out.Documents)

	if len(l.changes) > 1 {
		return out, nil
	}
	if e := f.papers[newest.row()]; newest.scan && len(e) > 0 {
		out.Scan = e[0].doc
	}
	address, why, err := d.undoAddress(ctx, f, newest)
	out.Undo = address
	// Its sheet says why, and a sentence in full that a note cuts short.
	out.See = out.See || newest.run == nil && (why != "" || utf8.RuneCountInString(out.What) > noteHolds)
	return out, err
}

func (f *lineFacts) who(c claudeEntry) string {
	switch {
	case c.scan:
		return "Archive"
	case c.list != nil:
		return c.list.Who
	case c.attr != nil:
		return c.attr.Who
	case c.run != nil:
		return c.run.Who
	}
	if e := f.papers[c.row()]; len(e) > 0 {
		return e[0].who
	}
	return ""
}

// lineDocuments are the papers the reader is told of, each once. A change the
// history does not record, as a rename of a list's name, is counted by its
// record only for whoever sees every paper, and none are given where such a count
// may hold papers that another change has too.
func (f *lineFacts) lineDocuments(changes []claudeEntry) map[int64]bool {
	out := map[int64]bool{}
	unrecorded, counts := 0, 0
	sees := f.p.AllCollections && attrchange.SeesTrash(f.p)
	for _, c := range changes {
		var n int
		switch {
		case c.list != nil:
			n = c.list.Documents
		case c.attr != nil:
			n = c.attr.Documents
		default:
			for _, e := range f.papers[c.row()] {
				out[e.doc] = true
			}
			continue
		}
		if len(f.listed[c.batch]) == 0 && sees {
			unrecorded += n
			counts += btoi(n > 0)
		}
		for _, id := range f.listed[c.batch] {
			out[id] = true
		}
	}
	if counts > 1 || counts == 1 && len(out) > 0 {
		return nil
	}
	// Under ids no paper has.
	for i := range unrecorded {
		out[int64(-1-i)] = true
	}
	return out
}

func papersTally(n int) string {
	if n == 1 {
		return "1 paper"
	}
	return fmt.Sprintf("%d papers", n)
}

// tally is the small words beside a line's sentence, "" where the sentence has
// said it.
func (f *lineFacts) tally(changes []claudeEntry, documents int) string {
	lists, edits := true, true
	for _, c := range changes {
		lists = lists && c.list != nil
		edits = edits && c.attr != nil && c.attr.Action == "edit"
	}
	switch {
	case edits && len(changes) > len(f.units(changes)):
		return fmt.Sprintf("%d saves", len(changes))
	case lists && documents > 0:
		return papersTally(documents)
	}
	return ""
}

// see reports whether See changes has more to show than the sentence.
func (f *lineFacts) see(changes []claudeEntry, documents int) bool {
	if len(changes) > 1 {
		return true
	}
	c := changes[0]
	if a := c.attr; a != nil && a.Action == "edit" {
		words, _ := patched(a.Old, a.New)
		return len(words) > 1 || a.New.Rule != nil || a.New.Everywhere != nil || a.New.Collections != nil
	}
	papers := f.paperNets(changes)
	return documents > 1 || len(papers) == 1 && (len(papers[0].fields) > 1 || f.untold(papers[0], papers[0].fields[0]))
}

// untold reports whether the sentence of a change to one field of p leaves out
// what the field held: a note, and names where several came or went.
func (f *lineFacts) untold(p *paperNet, field string) bool {
	a, _ := f.set.ByKey(attributes.KeyOfHistoryField(field))
	if field == "note" || a.Builtin == "note" {
		return true
	}
	added, removed := nameDiff(p.net[field].old.String, p.net[field].new.String)
	return a.Kind == attributes.Several && len(added)+len(removed) != 1
}

// lineThing is one thing of a line: the saves of one attribute's settings, one
// other change, or the changes to one paper or one batch of them.
type lineThing struct {
	changes []claudeEntry
}

// things takes the line apart, heaviest first and then newest first.
func (f *lineFacts) lineThings(changes []claudeEntry) []lineThing {
	var out []lineThing
	at := map[string]int{}
	for _, c := range changes {
		key := c.row()
		if a := c.attr; a != nil && a.Action == "edit" {
			words, _ := patched(a.Old, a.New)
			key = "a:" + a.Key + ":" + strings.Join(words, ",")
		} else if e := f.papers[c.row()]; c.list == nil && len(e) > 0 && !slices.ContainsFunc(e, func(x paperEntry) bool { return x.doc != e[0].doc }) {
			key = fmt.Sprintf("d:%d", e[0].doc)
		}
		i, ok := at[key]
		if !ok {
			i, at[key], out = len(out), len(out), append(out, lineThing{})
		}
		out[i].changes = append(out[i].changes, c)
	}
	weigh := func(t lineThing) int {
		w := weightRest
		for _, u := range f.units(t.changes) {
			w = min(w, u.weight)
		}
		return w
	}
	slices.SortStableFunc(out, func(a, b lineThing) int { return cmp.Compare(weigh(a), weigh(b)) })
	return out
}

// thing words one thing of a line. What undoes it is said of one change alone,
// and of each of its saves.
func (d *Docs) thing(ctx context.Context, f *lineFacts, t lineThing) (changedThing, error) {
	newest := t.changes[0]
	out := changedThing{ID: newest.row(), What: f.sentence(f.told(t.changes)), Undone: true}
	var standing []claudeEntry
	for _, c := range t.changes {
		if s := f.state(c); !s.undone {
			out.Undone = false
			standing = append(standing, c)
		}
	}
	if len(t.changes) == 1 && len(standing) > 0 {
		var err error
		if out.Undo, out.Why, err = d.undoAddress(ctx, f, newest); err != nil {
			return out, err
		}
	}
	if a := newest.attr; a != nil && a.Action == "edit" {
		of := standing
		if len(of) == 0 {
			of = t.changes
		}
		var saves []*attrchange.Change
		for _, c := range of {
			saves = append(saves, c.attr)
		}
		was, now := netPatch(saves)
		out.Rule = now.Rule != nil && a.New == (attrchange.Patch{Rule: a.New.Rule})
		if !unknownFolders(was) {
			out.Was, out.Now = f.shown(was), f.shown(now)
		}
		if len(t.changes) > 1 {
			newestStanding := ""
			if len(standing) > 0 {
				newestStanding = standing[0].row()
			}
			for _, c := range t.changes {
				step := changeStep{ID: c.row(), At: settingsTime(c.at), Undone: f.state(c).undone}
				if !unknownFolders(c.attr.Old) {
					step.Was, step.Now = f.shown(c.attr.Old), f.shown(c.attr.New)
				}
				// A save that has no two sides to show is told in words.
				if step.Was == "" && step.Now == "" {
					step.Now = f.sentence([]claudeEntry{c})
				}
				if c.row() == newestStanding {
					var err error
					if step.Undo, _, err = d.undoAddress(ctx, f, c); err != nil {
						return out, err
					}
				}
				out.Steps = append(out.Steps, step)
			}
		}
	} else if len(t.changes) > 1 {
		for _, c := range t.changes {
			address, _, err := d.undoAddress(ctx, f, c)
			if err != nil {
				return out, err
			}
			out.Steps = append(out.Steps, changeStep{ID: c.row(), At: settingsTime(c.at), Now: f.sentence([]claudeEntry{c}), Undo: address, Undone: f.state(c).undone})
		}
	}
	switch {
	case len(t.changes) > 1:
		out.Tally = fmt.Sprintf("%d saves", len(t.changes))
	default:
		// A sentence that counts the papers is not followed by the count.
		if n := len(f.lineDocuments(t.changes)); (n > 1 || n == 1 && newest.batchOfNames()) && !strings.Contains(out.What, papersTally(n)) {
			out.Tally = papersTally(n)
		}
	}
	if newest.list == nil && newest.attr == nil && newest.run == nil {
		page, err := d.thingPage(ctx, f, t.changes, 0)
		if err != nil {
			return out, err
		}
		out.Documents, out.Next, out.Unseen = page.Documents, page.Next, page.Unseen
	}
	return out, nil
}

func (c claudeEntry) batchOfNames() bool { return c.list != nil || c.attr != nil }

// adds reports whether undoing these deletes an attribute they added.
func adds(changes []claudeEntry) bool {
	return slices.ContainsFunc(changes, func(c claudeEntry) bool {
		return c.attr != nil && (c.attr.Action == "add" || c.attr.Action == "put_back")
	})
}

// unknownFolders reports whether an edit kept that an attribute was not used
// everywhere and not where it was, as older records did.
func unknownFolders(was attrchange.Patch) bool {
	return was.Everywhere != nil && !*was.Everywhere && was.Collections == nil
}

// shown is a setting of an edit, for the two sides of it: the words of a rule or
// the folders an attribute is used in.
func (f *lineFacts) shown(p attrchange.Patch) string {
	switch {
	case p.Rule != nil:
		return *p.Rule
	case p.Everywhere != nil && *p.Everywhere:
		return "Every folder"
	case p.Collections != nil:
		var names []string
		for _, id := range *p.Collections {
			names = append(names, f.bareFolder(historyValue{ID: id, Name: f.folder[id]}))
		}
		return strings.Join(names, ", ")
	}
	return ""
}

// thingPage is a page of the papers a thing of changes to papers wrote on, by id,
// after the one given.
func (d *Docs) thingPage(ctx context.Context, f *lineFacts, changes []claudeEntry, after int64) (paperPage, error) {
	out := paperPage{Documents: []api.ReprocessedDocument{}}
	papers := f.paperNets(changes)
	slices.SortFunc(papers, func(a, b *paperNet) int { return cmp.Compare(a.doc, b.doc) })
	for _, p := range papers {
		if p.doc <= after {
			continue
		}
		if len(out.Documents) == thingPapers {
			out.Next = strconv.FormatInt(out.Documents[thingPapers-1].ID, 10)
			break
		}
		doc := api.ReprocessedDocument{ID: p.doc, Title: p.title, Changes: []api.ReprocessedChange{}}
		for _, field := range p.fields {
			// A choice of a scan changed no detail to show.
			if field == "copy" {
				continue
			}
			doc.Changes = append(doc.Changes, f.detail(p, field))
		}
		out.Documents = append(out.Documents, doc)
	}
	var batches []string
	var singles []int64
	for _, c := range changes {
		if c.batch == "" {
			singles = append(singles, c.id)
		} else {
			batches = append(batches, c.batch)
		}
	}
	vis, args := papersInReach(f.p)
	//nolint:gosec // fixed text and authz.Visible's condition, which binds its values
	err := d.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history h JOIN documents d ON d.id = h.document_id
		WHERE (h.id IN (SELECT value FROM json_each(?)) OR h.batch IN (SELECT value FROM json_each(?))) AND NOT `+vis+`)`,
		append([]any{jsonList(singles), jsonList(batches)}, args...)...).Scan(&out.Unseen)
	return out, err
}

// detail is what one field of a paper held before and after.
func (f *lineFacts) detail(p *paperNet, field string) api.ReprocessedChange {
	n := p.net[field]
	switch field {
	case "trash":
		return api.ReprocessedChange{Detail: "Folder", Before: p.folder, After: "Trash"}
	case "restored":
		return api.ReprocessedChange{Detail: "Folder", Before: "Trash", After: p.folder}
	case "collection":
		return api.ReprocessedChange{Detail: "Folder", Before: f.bareFolder(readValue(n.old.String)), After: f.bareFolder(readValue(n.new.String))}
	}
	name := map[string]string{"title": "Title", "date": "Date"}[field]
	if a, ok := f.set.ByKey(attributes.KeyOfHistoryField(field)); ok {
		name = a.Name
	}
	return api.ReprocessedChange{Detail: name, Before: f.value(field, n.old), After: f.value(field, n.new)}
}

// standing is a thing of a line that is not undone, and why it would stay if the
// whole line were taken back. papers are those it wrote on that nobody has put
// back since, and trashed says that every one of them it moved to the Trash. asks
// says that deleting what it added will be asked about first.
type standing struct {
	changedThing
	why     string
	papers  []int64
	trashed bool
	asks    bool
	// called is what several names of its list are called, "" for no name.
	called string
}

func (f *lineFacts) standingThing(t lineThing, thing changedThing, why string) standing {
	out := standing{changedThing: thing, why: why, trashed: true}
	if l := t.changes[0].list; l != nil {
		out.called = f.plural(l.Kind)
	}
	changes := f.standing(t.changes)
	stands := map[int64]bool{}
	for _, c := range changes {
		for _, e := range f.papers[c.row()] {
			stands[e.doc] = stands[e.doc] || !e.undone
		}
	}
	for _, p := range f.paperNets(changes) {
		if !stands[p.doc] {
			continue
		}
		out.papers = append(out.papers, p.doc)
		out.trashed = out.trashed && p.net["trash"] != nil
	}
	out.trashed = out.trashed && len(out.papers) > 0
	return out
}

// standing are the changes that are not undone.
func (f *lineFacts) standing(changes []claudeEntry) []claudeEntry {
	return slices.DeleteFunc(slices.Clone(changes), func(c claudeEntry) bool { return f.state(c).undone })
}

// told are the changes a sentence speaks of: those not undone, or all where later
// changes stand over what is left.
func (f *lineFacts) told(changes []claudeEntry) []claudeEntry {
	standing := f.standing(changes)
	if slices.ContainsFunc(standing, func(c claudeEntry) bool { return !f.state(c).replaced }) {
		return standing
	}
	return changes
}

// idle reports whether the changes together left everything as it was.
func (f *lineFacts) idle(changes []claudeEntry) bool {
	units := f.units(changes)
	return len(units) > 0 && !slices.ContainsFunc(units, func(u unit) bool {
		return u.group != "edit.back" && u.group != "list.back" && u.group != "back"
	})
}

// sortOf reports what all of these are: rules, papers moved to the Trash, or
// deleted names of lists. papers is how many papers they are of, without those
// that stay as got has it.
func sortOf(things []standing, got takenBack) (rules, trash, names bool, papers int) {
	rules, trash, names = true, true, true
	seen := map[int64]bool{}
	for _, t := range things {
		rules = rules && t.Rule
		trash = trash && t.trashed
		names = names && strings.HasPrefix(t.What, "Deleted ") && !strings.HasPrefix(t.What, "Deleted the attribute") && len(t.Documents) == 0
		for _, id := range t.papers {
			if !got.stay(id) {
				seen[id] = true
			}
		}
	}
	return rules, trash, names, len(seen)
}

// does says what undoing the things that can go does, and what stays. timed says
// that the page is to add since when. got is what trying it did.
func does(things []standing, got takenBack, partly bool) (words string, timed bool) {
	var able, stays []standing
	for _, t := range things {
		if t.why == "" {
			able = append(able, t)
		} else {
			stays = append(stays, t)
		}
	}
	rules, trash, names, papers := sortOf(able, got)
	deletes := ""
	for _, t := range able {
		if t.Deletes {
			name := strings.TrimPrefix(strings.TrimPrefix(t.What, "Added "), "Put back ")
			deletes += " " + strings.ToUpper(name[:1]) + name[1:] + " goes"
			if t.asks {
				deletes += ", which is asked about first"
			}
			deletes += "."
		}
	}
	switch {
	case len(stays) > 0:
		words = fmt.Sprintf("Puts back %d of the %d.", len(able), len(things))
		for _, t := range stays[:min(len(stays), 2)] {
			words += " " + t.What + " stays: " + strings.ToLower(t.why[:1]) + t.why[1:] + "."
		}
	case partly:
		words = "Puts back what still stands."
	case rules && len(able) == 1:
		words, timed = "Puts the rule back as it was.", true
	case rules && len(able) == 2:
		words, timed = "Puts both rules back as they were.", true
	case rules:
		words, timed = fmt.Sprintf("Puts all %d rules back as they were.", len(able)), true
	case trash && papers == 1:
		words = "Brings the paper back from Trash."
	case trash && papers == 2:
		words = "Brings both papers back from Trash."
	case trash:
		words = fmt.Sprintf("Brings all %d papers back from Trash.", papers)
	case names && len(able) == 1:
		words = "Brings the name back on the papers that had it."
	case names:
		called := able[0].called
		if slices.ContainsFunc(able, func(t standing) bool { return t.called != called }) {
			called = "names"
		}
		words = fmt.Sprintf("Brings the %d %s back on the papers that had them.", len(able), called)
	case len(able) == 1:
		words, timed = "Puts it back as it was.", true
	case len(able) == 2:
		words, timed = "Puts both back as they were.", true
	default:
		words, timed = fmt.Sprintf("Puts all %d back as they were.", len(able)), true
	}
	for _, more := range got.changedSince() {
		deletes += " " + more + "."
	}
	return words + deletes, timed
}

// lineDetail is what See changes shows of a line.
func (d *Docs) lineDetail(ctx context.Context, f *lineFacts, l *changeLine) (changeDetail, error) {
	line, err := d.wholeLine(ctx, f, l)
	if err != nil {
		return changeDetail{}, err
	}
	out := changeDetail{ChangeLine: line, Things: []changedThing{}}
	if len(l.changes) > 1 {
		if err := d.reasons(ctx, f, l.changes); err != nil {
			return out, err
		}
	}
	things := f.lineThings(l.changes)
	for _, t := range things {
		thing, err := d.thing(ctx, f, t)
		if err != nil {
			return out, err
		}
		out.Things = append(out.Things, thing)
	}
	tried, got, err := d.tryLine(ctx, f, l, things, out.Things)
	if err != nil {
		return out, err
	}
	var stand []standing
	can := 0
	for i, t := range things {
		thing := &out.Things[i]
		if thing.Undone {
			continue
		}
		if len(t.changes) > 1 {
			if thing.Why = tried[i].alone; thing.Why == "" && f.idle(f.standing(t.changes)) {
				thing.Why = whyIdle
			}
			if thing.Why == "" {
				thing.Undo = "/api/changes/" + thing.ID + "/undo?all"
			}
		} else if len(things) == 1 && thing.Undo != "" && tried[i].why != "" {
			thing.Undo, thing.Why = "", tried[i].why
		}
		// With the rest of the line it may go where it cannot alone.
		thing.Deletes = (thing.Undo != "" || tried[i].why == "") && adds(f.standing(t.changes))
		s := f.standingThing(t, *thing, tried[i].why)
		s.asks = tried[i].asks
		stand = append(stand, s)
		can += btoi(s.why == "")
	}
	if can == 0 {
		if len(stand) > 0 {
			out.Stays = stand[0].why
		}
		return out, nil
	}
	if f.idle(f.standing(l.changes)) {
		out.Stays = whyIdle
		return out, nil
	}
	words, timed := does(stand, got, line.TakenBack > 0)
	out.Undo = &lineUndo{At: line.Undo, Can: can, Of: len(stand), Does: words}
	if len(l.changes) > 1 {
		out.Undo.At = "/api/changes/" + line.ID + "/" + line.First + "/undo"
	}
	if timed {
		out.Undo.DoesBefore = line.From
	}
	return out, nil
}

// lineAt finds the line whose newest change is id and oldest first, as the
// reader is shown it.
func (d *Docs) lineAt(ctx context.Context, p authz.Principal, where string, args []any, id, first string) (*changeLine, error) {
	line, err := d.findLine(ctx, p, where, args, func(changes []claudeEntry, exhausted bool) *changeLine {
		i := slices.IndexFunc(changes, func(c claudeEntry) bool { return c.row() == id })
		if i < 0 {
			return nil
		}
		// Whatever is newer than the line does not say where it ends.
		return groupLines(changes[i:], p.UserID, exhausted)[0]
	})
	if err == nil && line.oldest().row() != first {
		return nil, store.ErrNotFound
	}
	return line, err
}

// findLine reads the changes, newest first, until the line that of picks out of
// them can grow no further, and no further back than that.
func (d *Docs) findLine(ctx context.Context, p authz.Principal, where string, args []any, of func([]claudeEntry, bool) *changeLine) (*changeLine, error) {
	var several sql.NullBool
	for limit := 64; ; limit *= 4 {
		changes, err := d.newestChanges(ctx, p, where, args, limit, &several)
		if err != nil {
			return nil, err
		}
		exhausted := len(changes) < limit
		if line := of(changes[:min(len(changes), limit)], exhausted); line != nil && line.closed {
			return line, nil
		}
		if exhausted {
			return nil, store.ErrNotFound
		}
	}
}

// thingAt finds a thing of changes to papers by the id of its newest change,
// among the changes p may hear of.
func (d *Docs) thingAt(ctx context.Context, p authz.Principal, set attributes.Set, where string, args []any, id string) (*lineFacts, []claudeEntry, error) {
	c := claudeEntry{batch: id}
	if n, err := strconv.ParseInt(strings.TrimPrefix(id, "h"), 10, 64); err == nil && strings.HasPrefix(id, "h") {
		c = claudeEntry{id: n}
	}
	f, err := d.lineFacts(ctx, p, set, where, args, []*changeLine{{changes: []claudeEntry{c}}})
	if err != nil {
		return nil, nil, err
	}
	if len(f.papers[c.row()]) == 0 {
		return nil, nil, store.ErrNotFound
	}
	return f, []claudeEntry{c}, nil
}
