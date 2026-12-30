package web

// One press takes back a whole line, or all the saves of one thing of it: worked
// out again, and written whole or not at all.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

const movedWords = "Something changed meanwhile. Look again before you undo."

// errMoved refuses the undo of a line that is not as its reader was shown it.
var errMoved = errors.New("web: the line has changed")

// Why something can't be undone, as the reader is told.
const (
	whyLater  = "Changed again later"
	whyNever  = "Can't be undone"
	whyOther  = "Not yours to change"
	whyTaken  = taxonomy.WhyTaken
	whyTrash  = "Now in the Trash"
	whyFolder = "The old folder is deleted"
	whyIdle   = "Already as it was"
	// Of a change to papers, which may hold several.
	whyOff     = "One of its attributes is off"
	whyDeleted = "One of its attributes is deleted"
)

// How the store says of a paper why its change can't be undone.
const (
	replacedSince = "a later change replaced this one"
	offSince      = "is off. Turn it on in Settings first."
	deletedSince  = "is deleted. Bring it back in Activity first."
	valueGone     = "unknown value"
)

// staying refuses the undo of a change to papers that would put none back.
type staying string

func (s staying) Error() string { return "web: no paper of the change can be put back: " + string(s) }

// Text is what a person is told.
func (s staying) Text() string { return string(s) + "." }

// Unwrap makes it a store.ErrInvalid.
func (s staying) Unwrap() error { return store.ErrInvalid }

// picked is what one press is to take back: things of a line.
type picked struct {
	f      *lineFacts
	line   []claudeEntry
	things []lineThing
}

// undoLine answers POST /api/changes/{id}/{first}/undo (perm view; each thing
// needs the right its own undo needs).
func (d *Docs) undoLine(w http.ResponseWriter, r *http.Request) {
	req, ok := undoBody(w, r)
	if !ok {
		return
	}
	p, id, first := docsPrincipal(r), r.PathValue("id"), r.PathValue("first")
	d.takeBack(w, r, req, true, func(ctx context.Context, set attributes.Set) (picked, error) {
		where, args := claudeScope(p, set)
		line, err := d.lineAt(ctx, p, where, args, id, first)
		if err != nil {
			return picked{}, err
		}
		f, err := d.lineFacts(ctx, p, set, where, args, []*changeLine{line})
		if err != nil {
			return picked{}, err
		}
		return picked{f, line.changes, f.lineThings(line.changes)}, nil
	})
}

// undoThing takes back every save of the thing whose newest change is id. What
// stands in the way is refused in the words of the undo itself.
func (d *Docs) undoThing(w http.ResponseWriter, r *http.Request, id string, confirm bool) {
	p := docsPrincipal(r)
	d.takeBack(w, r, api.UndoRequest{Confirm: confirm}, false, func(ctx context.Context, set attributes.Set) (picked, error) {
		where, args := claudeScope(p, set)
		line, err := d.findLine(ctx, p, where, args, func(changes []claudeEntry, exhausted bool) *changeLine {
			for _, l := range groupLines(changes, p.UserID, exhausted) {
				if slices.ContainsFunc(l.changes, func(c claudeEntry) bool { return c.row() == id }) {
					return l
				}
			}
			return nil
		})
		if err != nil {
			return picked{}, err
		}
		f, err := d.lineFacts(ctx, p, set, where, args, []*changeLine{line})
		if err != nil {
			return picked{}, err
		}
		things := f.lineThings(line.changes)
		i := slices.IndexFunc(things, func(t lineThing) bool { return t.changes[0].row() == id })
		if i < 0 {
			// It was changed again: its newest save is another.
			return picked{}, errMoved
		}
		return picked{f, line.changes, things[i : i+1]}, nil
	})
}

// refused is why a thing stays, as its undo answered and as the reader is told.
type refused struct {
	err error
	why string
}

// takenBack is what an undo of things did and left.
type takenBack struct {
	// stays are the things that could not go, and asks those that delete what
	// documents hold, by their place among the things. lost is all of that.
	stays map[int]refused
	asks  map[int]bool
	lost  *attrchange.ImpactError
	// put are the papers something was put back on, and left those something
	// stays on, by id.
	put, left     map[int64]bool
	outOfReach    int
	attrs, papers bool
	audits        []map[string]any
	// off says of attributes that came back that they had no room among those on.
	off string
}

// told is what a press took back, for the words that say so.
type told struct {
	f      *lineFacts
	things []standing
	units  []unit
	stays  int
}

// takeBack undoes what pick names in one transaction, and answers. Of a whole
// line it undoes what can go, if that is as much as the reader was shown.
func (d *Docs) takeBack(w http.ResponseWriter, r *http.Request, req api.UndoRequest, whole bool, pick func(context.Context, attributes.Set) (picked, error)) {
	ctx := r.Context()
	var got takenBack
	var went told
	var set attributes.Set
	// Picked inside the transaction, so that nothing moves between.
	err := d.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		if set, err = attributes.Load(ctx, tx); err != nil {
			return err
		}
		goes, err := pick(ctx, set)
		if err == nil && (goes.line[0].run != nil || goes.line[0].answer != nil) {
			// A reprocessing and an answer of which scan to keep are each taken back at an address of their own.
			err = store.ErrNotFound
		}
		if err != nil {
			return err
		}
		if got, err = d.undoThings(ctx, tx, goes.f, goes.line, goes.things); err != nil {
			return err
		}
		went = told{f: goes.f, stays: len(got.stays)}
		var back []claudeEntry
		for i, t := range goes.things {
			if _, stays := got.stays[i]; stays || len(goes.f.standing(t.changes)) == 0 {
				continue
			}
			thing, err := d.thing(ctx, goes.f, t)
			if err != nil {
				return err
			}
			went.things = append(went.things, goes.f.standingThing(t, thing, ""))
			went.units = append(went.units, goes.f.units(t.changes)[0])
			back = append(back, goes.f.standing(t.changes)...)
		}
		if got.off, err = turnedOff(ctx, tx, back); err != nil {
			return err
		}
		switch {
		case whole && (len(went.things) == 0 || len(went.things) != req.Can):
			return errMoved
		case !whole && len(got.stays) > 0:
			return got.stays[0].err
		case got.lost != nil && !req.Confirm:
			return got.lost
		}
		return nil
	})
	var impact *attrchange.ImpactError
	var refusal *attrchange.Refusal
	status, words := listRefusal(set, err)
	switch {
	case errors.Is(err, errMoved):
		Error(w, http.StatusConflict, movedWords)
	case errors.As(err, &impact):
		impactRefusal(w, docsPrincipal(r), impact)
	case errors.As(err, &refusal):
		Error(w, http.StatusConflict, refusal.Text())
	case status != 0:
		Error(w, status, words)
	case err != nil:
		docsFail(w, err)
	default:
		if got.attrs {
			d.Attributes.Committed()
		}
		if got.papers {
			d.Store.Committed()
		}
		for _, detail := range got.audits {
			d.audit(r, seclog.SettingChanged, detail)
		}
		JSON(w, http.StatusOK, undoneChange{Message: takenBackWords(went, got), OutOfReach: got.outOfReach})
	}
}

// tried is what became of a thing as the undo of its line was tried: why it
// stayed, "" where it went, whether that will be asked about first, and why its
// saves can't be undone without the rest of the line.
type tried struct {
	why, alone string
	asks       bool
}

var errGivenUp = errors.New("web: only tried")

// tryLine learns what undoing the line, and each thing of it that has several
// saves, would do, by doing it in a transaction that is given up: what is offered
// is what went through. all is what that did. shown are the things as they are
// worded. It holds the writer for as long as the undo itself would, so what is
// known to be refused alone is not tried, nor is a reprocessing.
func (d *Docs) tryLine(ctx context.Context, f *lineFacts, l *changeLine, things []lineThing, shown []changedThing) (out []tried, all takenBack, err error) {
	out = make([]tried, len(things))
	if len(f.standing(l.changes)) == 0 {
		return out, all, nil
	}
	if len(l.changes) == 1 && (shown[0].Undo == "" || l.newest().run != nil) {
		if shown[0].Undo == "" {
			out[0].why = cmp.Or(shown[0].Why, whyNever)
		}
		return out, all, nil
	}
	err = d.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		attempt := func(of []lineThing) (got takenBack, err error) {
			err = within(ctx, tx, func() error {
				if got, err = d.undoThings(ctx, tx, f, l.changes, of); err != nil {
					return err
				}
				return errGivenUp
			})
			if errors.Is(err, errGivenUp) {
				err = nil
			}
			return got, err
		}
		if all, err = attempt(things); err != nil {
			return err
		}
		for i, t := range things {
			out[i] = tried{why: all.stays[i].why, alone: all.stays[i].why, asks: all.asks[i]}
			if len(things) > 1 && len(t.changes) > 1 && len(f.standing(t.changes)) > 0 {
				one, err := attempt(things[i : i+1])
				if err != nil {
					return err
				}
				out[i].alone = one.stays[0].why
			}
		}
		return errGivenUp
	})
	if errors.Is(err, errGivenUp) {
		err = nil
	}
	return out, all, err
}

// within runs fn, and takes out of tx what it wrote where it fails.
func within(ctx context.Context, tx *sql.Tx, fn func() error) error {
	if _, err := tx.ExecContext(ctx, `SAVEPOINT within`); err != nil {
		return err
	}
	failed := fn()
	if failed != nil {
		if _, err := tx.ExecContext(ctx, `ROLLBACK TO within`); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `RELEASE within`); err != nil {
		return err
	}
	return failed
}

// undoOrder is the order in which changes, newest first, are undone. Times are
// kept in seconds: within one, those to lists come before those to attributes,
// but the values of an attribute that comes back have to wait for it.
func undoOrder(changes []claudeEntry) []claudeEntry {
	type moment struct {
		key string
		at  int64
	}
	removal := func(c claudeEntry) bool {
		return c.attr != nil && (c.attr.Action == "delete" || c.attr.Action == "merge")
	}
	back := map[moment]bool{}
	for _, c := range changes {
		if removal(c) {
			back[moment{c.attr.Key, c.at}] = true
		}
	}
	waiting := map[moment][]claudeEntry{}
	var out []claudeEntry
	for _, c := range changes {
		if c.list != nil && back[moment{c.list.Kind, c.at}] {
			m := moment{c.list.Kind, c.at}
			waiting[m] = append(waiting[m], c)
			continue
		}
		out = append(out, c)
		if removal(c) {
			m := moment{c.attr.Key, c.at}
			out = append(out, waiting[m]...)
			delete(waiting, m)
		}
	}
	return out
}

var errAgain = errors.New("web: begin again without what stays")

// undoThings undoes in tx what stands of the things of line, newest first, asking
// each change's own undo. A thing goes whole or stays whole. What would be
// deleted is deleted: the caller gives the transaction up where that was not
// confirmed.
func (d *Docs) undoThings(ctx context.Context, tx *sql.Tx, f *lineFacts, line []claudeEntry, things []lineThing) (got takenBack, err error) {
	recheck, err := attrchange.Watch(ctx, tx)
	if err != nil {
		return got, err
	}
	of := map[string]int{}
	for i, t := range things {
		for _, c := range f.standing(t.changes) {
			of[c.row()] = i
		}
	}
	order := undoOrder(slices.DeleteFunc(slices.Clone(line), func(c claudeEntry) bool { _, in := of[c.row()]; return !in }))
	stays := map[int]refused{}
	for {
		err = within(ctx, tx, func() (err error) {
			got, err = d.undoPass(ctx, tx, f, order, of, stays)
			return err
		})
		if !errors.Is(err, errAgain) {
			break
		}
	}
	if err != nil {
		return got, err
	}
	return got, recheck()
}

// undoPass goes through order once, leaving out the things that stay. Where one
// of several changes is refused after others of its thing went, it adds the thing
// to stays and answers errAgain: what followed rested on them.
func (d *Docs) undoPass(ctx context.Context, tx *sql.Tx, f *lineFacts, order []claudeEntry, of map[string]int, stays map[int]refused) (takenBack, error) {
	got := takenBack{stays: maps.Clone(stays), asks: map[int]bool{}, put: map[int64]bool{}, left: map[int64]bool{}}
	order = slices.DeleteFunc(slices.Clone(order), func(c claudeEntry) bool { _, stay := stays[of[c.row()]]; return stay })
	older := map[int]int{}
	for _, c := range order {
		older[of[c.row()]]++
	}
	went := map[int]bool{}
	saves := map[int][]string{}
	again := false
	for n, c := range order {
		i := of[c.row()]
		older[i]--
		if _, stay := got.stays[i]; stay {
			continue
		}
		edit := c.attr != nil && c.attr.Action == "edit"
		if edit {
			saves[i] = append(saves[i], c.batch)
			// Saves with nothing between them are one undo.
			if n+1 < len(order) && of[order[n+1].row()] == i {
				continue
			}
		}
		err := within(ctx, tx, func() error { return d.undoOne(ctx, tx, f, &got, i, c, saves[i]) })
		if err == nil {
			went[i] = true
			delete(saves, i)
			continue
		}
		why := f.whyStays(c, err)
		switch {
		case why == "":
			return got, err
		case edit && older[i] > 0 && why == whyTaken:
			// The name it brings back is taken: it goes with an older save, whose name may not be.
		default:
			got.stays[i] = refused{err, why}
			if went[i] {
				stays[i], again = got.stays[i], true
			}
		}
	}
	if again {
		return got, errAgain
	}
	return got, nil
}

// undoOne undoes one change, or the saves of one attribute's settings, of the
// thing i, and adds to got what that did.
func (d *Docs) undoOne(ctx context.Context, tx *sql.Tx, f *lineFacts, got *takenBack, i int, c claudeEntry, saves []string) error {
	switch {
	case c.attr != nil:
		var err error
		var lost *attrchange.ImpactError
		if len(saves) > 0 {
			_, err = d.Attributes.UndoEditsIn(ctx, tx, f.p, saves)
		} else if _, err = d.Attributes.UndoIn(ctx, tx, f.p, c.batch, false); errors.As(err, &lost) {
			_, err = d.Attributes.UndoIn(ctx, tx, f.p, c.batch, true)
		}
		if err != nil {
			return err
		}
		if lost != nil {
			got.lost, got.asks[i] = addImpact(got.lost, lost), true
		}
		got.attrs = true
		got.audits = append(got.audits, map[string]any{"setting": "attribute", "action": "undo", "name": c.attr.Name, "key": c.attr.Key})
	case c.list != nil:
		u, err := d.Taxonomy.UndoIn(ctx, tx, f.p, c.batch)
		if err != nil {
			return err
		}
		mark(got.put, u.Put)
		mark(got.left, u.Left)
		got.outOfReach += u.OutOfReach
		got.audits = append(got.audits, map[string]any{"setting": "taxonomy", "kind": kindWord(f.set, c.list.Kind), "action": "undo", "name": c.list.OldName})
	case c.batch != "":
		put, left, err := d.Store.UndoBatchIn(ctx, tx, f.p, c.batch)
		if err != nil {
			return err
		}
		if put.Count == 0 {
			return staying(f.whyPapersStay(c, left))
		}
		for _, l := range left {
			if l.Why != "already restored" {
				got.left[l.ID] = true
			}
		}
		if err := f.putBack(ctx, tx, got.put, c); err != nil {
			return err
		}
		got.papers = true
	default:
		doc, err := d.Store.UndoIn(ctx, tx, f.p, c.id)
		if err != nil {
			return err
		}
		got.put[doc], got.papers = true, true
	}
	return nil
}

// putBack adds the papers that the undo of c, a change to several, put something
// back on.
func (f *lineFacts) putBack(ctx context.Context, tx *sql.Tx, to map[int64]bool, c claudeEntry) error {
	var stood []int64
	for _, e := range f.papers[c.row()] {
		if !e.undone {
			stood = append(stood, e.id)
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT document_id FROM history
		WHERE id IN (SELECT value FROM json_each(?)) AND undone_at IS NOT NULL`, jsonList(stood))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var doc int64
		if err := rows.Scan(&doc); err != nil {
			return err
		}
		to[doc] = true
	}
	return errors.Join(rows.Err(), rows.Close())
}

func mark(in map[int64]bool, ids []int64) {
	for _, id := range ids {
		in[id] = true
	}
}

// turnedOff says which of the attributes these things brought back are off, as
// the undo of one alone does.
func turnedOff(ctx context.Context, tx *sql.Tx, changes []claudeEntry) (words string, err error) {
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return "", err
	}
	said := map[string]bool{}
	for _, c := range changes {
		if c.attr == nil || c.attr.Action != "delete" && c.attr.Action != "merge" || said[c.attr.Key] {
			continue
		}
		// What the line had added goes again.
		if a, ok := set.ByKey(c.attr.Key); ok && a.DeletedAt == 0 {
			words += leftOff(set, *c.attr)
			said[c.attr.Key] = true
		}
	}
	return words, nil
}

// whyStays is what the reader is told of a refusal of the undo of c, "" where err
// is no refusal but a failure.
func (f *lineFacts) whyStays(c claudeEntry, err error) string {
	var refusal *attrchange.Refusal
	var later *taxonomy.LaterChangeError
	var papers staying
	var taken *taxonomy.NameTakenError
	var deleted *taxonomy.DeletedError
	status, _ := listRefusal(f.set, err)
	ofPapers := c.list == nil && c.attr == nil
	switch {
	case errors.As(err, &refusal):
		return refusal.Why()
	case errors.As(err, &papers):
		return string(papers)
	case errors.As(err, &later), errors.Is(err, store.ErrInvalid) && strings.HasSuffix(err.Error(), replacedSince):
		return whyLater
	case errors.As(err, &taken):
		return whyTaken
	case errors.As(err, &deleted):
		return taxonomy.WhyGone
	case ofPapers && errors.Is(err, store.ErrInvalid) && strings.HasSuffix(err.Error(), offSince):
		return whyOff
	case ofPapers && errors.Is(err, store.ErrInvalid) && strings.HasSuffix(err.Error(), deletedSince):
		return whyDeleted
	case ofPapers && errors.Is(err, store.ErrInvalid) && strings.HasSuffix(err.Error(), valueGone) && f.folderGone(c):
		return whyFolder
	case ofPapers && errors.Is(err, store.ErrNotFound):
		return f.whyNotOffered(c)
	case errors.Is(err, store.ErrForbidden), errors.Is(err, taxonomy.ErrForbidden),
		errors.Is(err, store.ErrNotFound) && c.list == nil:
		return whyOther
	case status != 0, errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrInvalid):
		return whyNever
	}
	return ""
}

// whyPapersStay is why a change to papers put none back, given what it says of
// those the reader may hear of.
func (f *lineFacts) whyPapersStay(c claudeEntry, left []store.Skipped) string {
	why := ""
	for _, l := range left {
		switch l.Why {
		case replacedSince:
			return whyLater
		case "in the Trash":
			why = cmp.Or(why, whyTrash)
		case "not found":
			why = cmp.Or(why, whyOther)
		case valueGone:
			if f.folderGone(c) {
				why = whyFolder
			}
		}
	}
	return cmp.Or(why, whyNever)
}

// addImpact is what two deletes take together, with three of their papers.
func addImpact(sum, one *attrchange.ImpactError) *attrchange.ImpactError {
	if sum == nil {
		return one
	}
	a, b := sum.Impact, one.Impact
	samples := slices.Clone(a.Samples)
	for _, title := range b.Samples {
		if !slices.Contains(samples, title) {
			samples = append(samples, title)
		}
	}
	return &attrchange.ImpactError{Name: join([]string{sum.Name, one.Name}), Impact: attrchange.Impact{
		Documents: a.Documents + b.Documents, InTrash: a.InTrash + b.InTrash, Values: a.Values + b.Values,
		Samples: samples[:min(len(samples), 3)], NamesAccounts: a.NamesAccounts || b.NamesAccounts,
	}}
}

func count(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

// stay reports whether nothing goes on the paper.
func (got takenBack) stay(paper int64) bool { return got.left[paper] && !got.put[paper] }

// changedSince says of the papers that were changed since that they stay.
func (got takenBack) changedSince() (words []string) {
	left, part := 0, 0
	for id := range got.left {
		left += btoi(got.stay(id))
		part += btoi(!got.stay(id))
	}
	if part > 0 {
		words = append(words, count(part, "paper was changed since and comes back only in part", "papers were changed since and come back only in part"))
	}
	if left > 0 {
		words = append(words, count(left, "paper was changed since and stays as it is", "papers were changed since and stay as they are"))
	}
	return words
}

// takenBackWords says what the press did, and what it left.
func takenBackWords(goes told, got takenBack) string {
	n := len(goes.things)
	if n == 0 {
		return "Already undone"
	}
	rules, trash, names, papers := sortOf(goes.things, got)
	u := goes.units[0]
	var out string
	switch {
	case goes.stays > 0:
		out = "Took back " + count(n, "change", "changes") + ". " + count(goes.stays, "stays as it is", "stay as they are")
	case rules && n == 1:
		out = "Put the rule of " + inQuotes(u.name) + " back as it was"
	case trash:
		out = "Brought back " + count(papers, "paper", "papers") + " from Trash"
	case names && n == 1 && u.name != "":
		out = "Brought back " + inQuotes(u.name)
	case names && n == 1:
		out = "Brought back " + nameless(goes.f.set, u.kind)
	case names && !slices.ContainsFunc(goes.units, func(x unit) bool { return x.kind != u.kind }):
		out = fmt.Sprintf("Brought back %d %s", n, goes.f.plural(u.kind))
	case names:
		out = fmt.Sprintf("Brought back %d names", n)
	case n == 1:
		out = "Put it back as it was"
	case n == 2:
		out = "Took back both changes"
	default:
		out = fmt.Sprintf("Took back all %d changes", n)
	}
	more := got.changedSince()
	if got.outOfReach > 0 {
		more = append(more, count(got.outOfReach, "paper is not yours to change", "papers are not yours to change"))
	}
	return strings.Join(append([]string{out}, more...), ". ") + got.off
}
