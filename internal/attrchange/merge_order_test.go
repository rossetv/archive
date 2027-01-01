package attrchange_test

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
)

// A step on one paper, or in capitals on all of them at once.
const (
	stepConfirm   = 'c'
	stepSet       = 's'
	stepEmpty     = 'e'
	stepUndoEdit  = 'u'
	stepUndoEntry = 'p' // the paper's entry of the merge
	stepMerge     = 'M'
	stepUndoMerge = 'U'
	stepNone      = 0
)

// origin is how the merged and the kept detail of a paper are at first, and the
// value a person sets.
type origin struct {
	kind       attributes.Kind
	from, kept detail
	set        string
}

// at is a detail of a paper.
type at struct {
	doc int64
	key string
}

// walked is a detail taken through an order of steps, with how it should be.
type walked struct {
	origin
	at
	order     string
	is        held
	done      []change // the edits and the merge that stand, oldest first
	merge     int      // which of them is the merge, -1 for none
	confirmed bool     // since the merge
	idle      bool     // it failed, or a step did nothing, so a shorter order has the rest
	trail     string
}

// change is how a detail was before an edit or the merge, and the values that gave it.
type change struct {
	was  held
	gave []string
}

// held is a detail as it is, with its newest edit and entry of a merge that stand.
type held struct {
	values      []string
	hand, guess bool
	edit, entry int64
}

func (h held) String() string {
	return fmt.Sprintf("%s|%t|%t", strings.Join(h.values, ","), h.hand, h.guess)
}

// globals are where the merge and its undo can be in an order of n steps, '.' for
// a step on one paper.
func globals(n int, so string, merged bool) []string {
	if n == 0 {
		if strings.ContainsRune(so, stepMerge) {
			return []string{so}
		}
		return nil
	}
	next := stepMerge
	if merged {
		next = stepUndoMerge
	}
	return append(globals(n-1, so+".", merged), globals(n-1, so+string(next), !merged)...)
}

// fill is every order with a step for each '.' of global, but for an undo with
// nothing before it to undo.
func fill(global string) []string {
	i := strings.IndexByte(global, '.')
	if i < 0 {
		return []string{global}
	}
	var out []string
	for _, s := range []rune{stepConfirm, stepSet, stepEmpty, stepUndoEdit, stepUndoEntry} {
		if s == stepUndoEdit && !strings.ContainsAny(global[:i], "se") ||
			s == stepUndoEntry && strings.LastIndexByte(global[:i], stepMerge) <= strings.LastIndexByte(global[:i], stepUndoMerge) {
			continue
		}
		out = append(out, fill(global[:i]+string(s)+global[i+1:])...)
	}
	return out
}

func TestEveryOrderOfMergingEditingAndUndoingKeepsWhatAPersonSaid(t *testing.T) {
	guess, byHand := detail{value: "Chess", guess: true}, detail{value: "Chess", hand: true}
	states := []origin{
		{attributes.One, guess, detail{}, "Rowing"},
		{attributes.One, byHand, guess, "Rowing"},
		{attributes.Several, guess, detail{value: "Golf"}, "Chess"},
		{attributes.Several, byHand, detail{value: "Golf", guess: true}, "Rowing"},
	}
	for _, global := range globals(4, "", false) {
		t.Run(global, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.exec(`PRAGMA synchronous = OFF`)
			w.exec(`UPDATE attributes SET enabled = 0`) // twelve can be on
			w.walk(states, global)
		})
	}
}

// walk takes a paper with a detail in each of the states through each order of global.
func (w *world) walk(states []origin, global string) {
	var from, into, batches []string
	for i, s := range states {
		from = append(from, w.add(fmt.Sprint("Club ", i), s.kind))
		into = append(into, w.add(fmt.Sprint("Team ", i), s.kind))
	}
	var all []*walked
	for n, order := range fill(global) {
		doc := int64(100 + n)
		w.doc(doc)
		for i, s := range states {
			w.detail(doc, from[i], s.from)
			w.detail(doc, into[i], s.kept)
			all = append(all, &walked{origin: s, at: at{doc, into[i]}, order: order, merge: -1})
		}
	}
	now := w.details()
	for _, p := range all {
		p.is = now[p.at]
	}
	step := func(of func(*walked) rune) {
		was := now
		switch of(all[0]) {
		case stepMerge:
			batches = nil
			for i := range states {
				batches = append(batches, w.merge(from[i], into[i]))
			}
		case stepUndoMerge:
			lines := w.rows(laterLines)
			for _, batch := range batches {
				w.undo(batch)
			}
			if got := w.rows(laterLines); got != lines {
				w.t.Errorf("%s: the undo of the merge has history read\n%s\nwant\n%s", global, got, lines)
			}
		}
		edits := map[int64]map[string]api.AttributeChange{}
		for _, p := range all {
			if values := p.says(of(p), was[p.at]); values != nil && !p.idle {
				if edits[p.doc] == nil {
					edits[p.doc] = map[string]api.AttributeChange{}
				}
				edits[p.doc][p.key] = p.save(values, was[p.at])
			}
		}
		for doc, changes := range edits {
			w.edit(doc, api.PatchRequest{Attributes: changes})
		}
		if err := w.d.Write(ctx, func(tx *sql.Tx) error {
			for _, p := range all {
				if !p.idle {
					w.undoes(tx, p, of(p), was[p.at])
				}
			}
			return nil
		}); err != nil {
			w.t.Fatal(err)
		}
		now = w.details()
		for _, p := range all {
			s, before, is := of(p), was[p.at], now[p.at]
			if p.idle || s == stepNone {
				continue
			}
			if s == stepMerge {
				p.merged(is)
			}
			p.trail += fmt.Sprintf(" %c %s", s, is)
			p.idle = s != stepMerge && s != stepUndoMerge && before.String() == is.String() && before.edit == is.edit
			p.check(w.t, is)
		}
	}
	for i := range global {
		step(func(p *walked) rune { return rune(p.order[i]) })
	}
	// Then the rest is undone, newest first.
	for slices.ContainsFunc(all, func(p *walked) bool { return !p.idle && max(now[p.at].edit, now[p.at].entry) > 0 }) {
		was := now
		step(func(p *walked) rune {
			switch h := was[p.at]; {
			case h.edit == 0 && h.entry == 0:
				return stepNone
			case h.entry > h.edit:
				return stepUndoEntry
			}
			return stepUndoEdit
		})
	}
	if strings.LastIndexByte(global, stepMerge) > strings.LastIndexByte(global, stepUndoMerge) {
		step(func(*walked) rune { return stepUndoMerge })
	}
}

// laterLines is what the history says of changes that are not of a merge.
const laterLines = `SELECT id, old, new, was_set FROM history WHERE batch IS NULL OR batch NOT IN (SELECT batch FROM attribute_changes) ORDER BY id`

// check fails where a detail is not as it should be, or Archive's own guess reads as
// more than one.
func (p *walked) check(t *testing.T, h held) {
	t.Helper()
	guessed := p.from.guess && slices.Contains(h.values, p.from.value) || p.kept.guess && slices.Contains(h.values, p.kept.value)
	if h.String() != p.is.String() || guessed && !h.hand && !h.guess {
		p.idle = true
		t.Errorf("%+v: want %s:%s", p.origin, p.is, p.trail)
	}
}

// merged notes what a merge did, if it did anything.
func (p *walked) merged(is held) {
	p.confirmed = false
	if p.is.String() != is.String() {
		p.merge, p.done, p.is = len(p.done), append(p.done, change{p.is, is.values}), is
	}
}

// unmerged takes the merge back where nothing was changed since. A confirmation of
// its value goes with it, but for what else the detail held.
func (p *walked) unmerged() {
	if p.merge < 0 {
		return
	}
	if p.merge == len(p.done)-1 {
		p.is = p.done[p.merge].was
		p.is.hand = p.is.hand || p.confirmed && len(p.is.values) > 0
	}
	p.done, p.merge = slices.Delete(p.done, p.merge, p.merge+1), -1
}

// unedited takes the newest edit back. Of a list that is what the edit itself changed,
// so a value that a merge undone before it left there stays.
func (p *walked) unedited() {
	last := p.done[len(p.done)-1]
	now := slices.Clone(last.was.values)
	for _, v := range p.is.values {
		if p.kind == attributes.Several && !slices.Contains(last.gave, v) {
			now = append(now, v)
		}
	}
	slices.Sort(now)
	p.is, p.done = last.was, p.done[:len(p.done)-1]
	p.is.values = slices.Compact(now)
}

// says is what an edit has a detail hold that is h, nil where step is none.
func (p *walked) says(step rune, h held) []string {
	switch {
	case step == stepConfirm && len(h.values) > 0:
		return h.values
	case step == stepSet:
		return []string{p.set}
	case step == stepEmpty:
		return []string{}
	}
	return nil
}

// save is the edit that has a detail hold values, and notes it.
func (p *walked) save(values []string, h held) api.AttributeChange {
	if !slices.Equal(values, h.values) {
		p.done = append(p.done, change{p.is, values})
		p.is.values, p.is.hand = values, true
	} else if h.guess && !h.hand {
		p.is.hand, p.confirmed = true, p.merge >= 0 && p.merge == len(p.done)-1
	}
	switch {
	case len(values) == 0:
		return api.AttributeChange{Clear: true}
	case p.kind == attributes.One:
		return one(values[0])
	}
	return api.AttributeChange{Refs: named(values...)}
}

// undoes does a step that is an undo to a paper whose detail is h. One refused
// changes nothing.
func (w *world) undoes(tx *sql.Tx, p *walked, step rune, h held) {
	undone := func(entry int64) bool {
		if entry == 0 {
			return false
		}
		_, err := w.store.UndoIn(ctx, tx, admin, entry)
		return err == nil
	}
	switch {
	case step == stepUndoEdit && undone(h.edit):
		p.unedited()
	case step == stepUndoMerge, step == stepUndoEntry && undone(h.entry):
		p.unmerged()
	}
}

// details is how every detail is that a merge keeps.
func (w *world) details() map[at]held {
	w.t.Helper()
	rows, err := w.d.R.QueryContext(ctx, `SELECT d.id, a.key, COALESCE((SELECT group_concat(v.name, ',' ORDER BY v.name) FROM document_values u
			JOIN attribute_values v ON v.id = u.value_id WHERE u.document_id = d.id AND u.attribute_id = a.id), ''),
		EXISTS (SELECT 1 FROM document_by_hand WHERE document_id = d.id AND attribute_id = a.id),
		EXISTS (SELECT 1 FROM document_guessed WHERE document_id = d.id AND key = a.key),
		COALESCE(MAX(h.id) FILTER (WHERE c.batch IS NULL), 0), COALESCE(MAX(h.id) FILTER (WHERE c.batch IS NOT NULL), 0)
		FROM attributes a JOIN documents d LEFT JOIN history h ON h.document_id = d.id AND h.field = a.key AND h.undone_at IS NULL
		LEFT JOIN attribute_changes c ON c.batch = h.batch WHERE a.name LIKE 'Team%' GROUP BY d.id, a.key`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[at]held{}
	for rows.Next() {
		var p at
		var values string
		var h held
		if err := rows.Scan(&p.doc, &p.key, &values, &h.hand, &h.guess, &h.edit, &h.entry); err != nil {
			w.t.Fatal(err)
		}
		h.values = strings.FieldsFunc(values, func(r rune) bool { return r == ',' })
		out[p] = h
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}
