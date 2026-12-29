package web

// One press takes back a whole line, or all the saves of one thing of it: worked
// out again, and written whole or not at all.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

const movedWords = "Something changed meanwhile. Look again before you undo."

// errMoved refuses the undo of a line that is not as its reader was shown it.
var errMoved = errors.New("web: the line has changed")

// picked is what one press is to take back: the things that go, the changes of
// them that stand, and how many things stay.
type picked struct {
	f       *lineFacts
	things  []standing
	units   []unit
	changes []claudeEntry
	stays   int
}

// undoLine answers POST /api/changes/{id}/{first}/undo (perm view; each thing
// needs the right its own undo needs).
func (d *Docs) undoLine(w http.ResponseWriter, r *http.Request) {
	req, ok := undoBody(w, r)
	if !ok {
		return
	}
	p, id, first := docsPrincipal(r), r.PathValue("id"), r.PathValue("first")
	d.takeBack(w, r, req.Confirm, func(ctx context.Context, set attributes.Set) (picked, error) {
		where, args := claudeScope(p, set)
		line, err := d.lineAt(ctx, p, where, args, id, first)
		if err != nil {
			return picked{}, err
		}
		f, err := d.lineFacts(ctx, p, set, where, args, []*changeLine{line})
		if err != nil {
			return picked{}, err
		}
		things := f.lineThings(line)
		whys, err := d.together(ctx, f, line.changes, things)
		if err != nil {
			return picked{}, err
		}
		out := picked{f: f}
		in := map[string]bool{}
		for i, t := range things {
			switch changes := f.standing(t.changes); {
			case len(changes) == 0:
			case whys[i] != "":
				out.stays++
			default:
				if err := d.pick(ctx, &out, t); err != nil {
					return picked{}, err
				}
				for _, c := range changes {
					in[c.row()] = true
				}
			}
		}
		if len(out.things) == 0 || len(out.things) != req.Can {
			return picked{}, errMoved
		}
		out.changes = slices.DeleteFunc(f.standing(line.changes), func(c claudeEntry) bool { return !in[c.row()] })
		return out, nil
	})
}

// undoThing takes back every save of the thing whose newest change is id. What
// stands in the way is refused by the undo itself.
func (d *Docs) undoThing(w http.ResponseWriter, r *http.Request, id string, confirm bool) {
	p := docsPrincipal(r)
	d.takeBack(w, r, confirm, func(ctx context.Context, set attributes.Set) (picked, error) {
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
		things := f.lineThings(line)
		i := slices.IndexFunc(things, func(t lineThing) bool { return t.changes[0].row() == id })
		if i < 0 {
			return picked{}, store.ErrNotFound
		}
		out := picked{f: f, changes: f.standing(things[i].changes)}
		if len(out.changes) > 0 {
			err = d.pick(ctx, &out, things[i])
		}
		return out, err
	})
}

// pick adds a thing to what goes.
func (d *Docs) pick(ctx context.Context, to *picked, t lineThing) error {
	thing, err := d.thing(ctx, to.f, t)
	if err != nil {
		return err
	}
	to.things = append(to.things, to.f.standingThing(t, thing, ""))
	to.units = append(to.units, to.f.units(t.changes)[0])
	return nil
}

// takenBack is what an undo of several changes did and left.
type takenBack struct {
	// left are the papers that stay as they are, by id.
	left                map[int64]bool
	skipped, outOfReach int
	attrs, papers       bool
	audits              []map[string]any
}

// takeBack picks what goes and undoes it in one transaction, and answers.
func (d *Docs) takeBack(w http.ResponseWriter, r *http.Request, confirm bool, pick func(context.Context, attributes.Set) (picked, error)) {
	ctx, p := r.Context(), docsPrincipal(r)
	var got takenBack
	var goes picked
	var set attributes.Set
	// Picked inside the transaction, so that nothing moves between.
	err := d.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		if set, err = attributes.Load(ctx, tx); err != nil {
			return err
		}
		if goes, err = pick(ctx, set); err != nil || len(goes.changes) == 0 {
			return err
		}
		got, err = d.undoChanges(ctx, tx, p, set, goes.changes, confirm)
		return err
	})
	var impact *attrchange.ImpactError
	var refusal *attrchange.Refusal
	status, words := listRefusal(set, err)
	switch {
	case errors.Is(err, errMoved):
		Error(w, http.StatusConflict, movedWords)
	case errors.As(err, &impact):
		impactRefusal(w, p, impact)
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
		JSON(w, http.StatusOK, undoneChange{Message: takenBackWords(goes, got), OutOfReach: got.outOfReach})
	}
}

// undoStep is one call of a package's undo: one change, or saves of one
// attribute's settings that go as one.
type undoStep struct {
	c     claudeEntry
	saves []string
}

// undoSteps orders the changes into the calls to make: strictly newest first, as
// what can go with them is judged. Only saves of one attribute with nothing
// between them go in one call, which records one undo for them.
//
// Times are kept in seconds. Within one, the changes to attributes keep the order
// they were made in and go after those to lists and papers, but the values of an
// attribute that comes back wait for it, and an attribute's adding goes last:
// everything else of that second may rest on it.
func undoSteps(changes []claudeEntry) []*undoStep {
	back := map[string]bool{}
	for _, c := range changes {
		if a := c.attr; a != nil && (a.Action == "delete" || a.Action == "merge") {
			back[a.Key] = true
		}
	}
	rank := func(c claudeEntry) int {
		switch {
		case c.attr != nil && (c.attr.Action == "add" || c.attr.Action == "put_back"):
			return 3
		case c.list != nil && back[c.list.Kind]:
			return 2
		case c.attr != nil:
			return 1
		}
		return 0
	}
	ordered := slices.Clone(changes)
	slices.SortStableFunc(ordered, func(a, b claudeEntry) int { return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(rank(a), rank(b))) })
	var out []*undoStep
	for _, c := range ordered {
		s := &undoStep{c: c}
		if a := c.attr; a != nil && a.Action == "edit" {
			if n := len(out); n > 0 && out[n-1].saves != nil && out[n-1].c.attr.Key == a.Key {
				out[n-1].saves = append(out[n-1].saves, c.batch)
				continue
			}
			s.saves = []string{c.batch}
		}
		out = append(out, s)
	}
	return out
}

// undoChanges undoes the changes in tx. Where some of them delete what was not
// confirmed, it goes on to learn what all of them would take and returns that as
// one *attrchange.ImpactError, for the transaction to be given up.
func (d *Docs) undoChanges(ctx context.Context, tx *sql.Tx, p authz.Principal, set attributes.Set, changes []claudeEntry, confirm bool) (takenBack, error) {
	got := takenBack{left: map[int64]bool{}}
	recheck, err := attrchange.Watch(ctx, tx)
	if err != nil {
		return got, err
	}
	var lost *attrchange.ImpactError
	attribute := func(c claudeEntry) {
		got.attrs = true
		got.audits = append(got.audits, map[string]any{"setting": "attribute", "action": "undo", "name": c.attr.Name, "key": c.attr.Key})
	}
	for _, s := range undoSteps(changes) {
		c := s.c
		switch {
		case s.saves != nil:
			_, err = d.Attributes.UndoEditsIn(ctx, tx, p, s.saves)
			attribute(c)
		case c.attr != nil:
			_, err = d.Attributes.UndoIn(ctx, tx, p, c.batch, confirm)
			var one *attrchange.ImpactError
			if errors.As(err, &one) {
				lost = addImpact(lost, one)
				_, err = d.Attributes.UndoIn(ctx, tx, p, c.batch, true)
			}
			attribute(c)
		case c.list != nil:
			u, undoErr := d.Taxonomy.UndoIn(ctx, tx, p, c.batch)
			err = undoErr
			got.skipped += u.Skipped
			got.outOfReach += u.OutOfReach
			got.audits = append(got.audits, map[string]any{"setting": "taxonomy", "kind": kindWord(set, c.list.Kind), "action": "undo", "name": c.list.OldName})
		case c.batch != "":
			_, left, undoErr := d.Store.UndoBatchIn(ctx, tx, p, c.batch)
			err = undoErr
			for _, l := range left {
				if l.Why != "already restored" {
					got.left[l.ID] = true
				}
			}
			got.papers = true
		default:
			_, err = d.Store.UndoIn(ctx, tx, p, c.id)
			got.papers = true
		}
		if err != nil {
			return got, err
		}
	}
	if lost != nil {
		return got, lost
	}
	return got, recheck()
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

// takenBackWords says what the press did, and what it left.
func takenBackWords(goes picked, got takenBack) string {
	n := len(goes.things)
	if n == 0 {
		return "Already undone"
	}
	count := func(n int, one, more string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, more)
	}
	rules, trash, names, papers := sortOf(goes.things)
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
	default:
		out = fmt.Sprintf("Took back all %d changes", n)
	}
	var more []string
	if left := len(got.left) + got.skipped; left > 0 {
		more = append(more, count(left, "paper was changed since and stays as it is", "papers were changed since and stay as they are"))
	}
	if got.outOfReach > 0 {
		more = append(more, count(got.outOfReach, "paper is not yours to change", "papers are not yours to change"))
	}
	return strings.Join(append([]string{out}, more...), ". ")
}
