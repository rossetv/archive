package attrchange_test

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/store"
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

	// Filing the paper again, and the undo by Claude of the newest entry that stands.
	stepSure         = 'f'
	stepOther        = 'o' // sure of the other value
	stepGuess        = 'g'
	stepNothing      = 'n' // left empty for want of being sure
	stepClaudeUndoes = 'k'
)

var (
	edits   = []rune{stepConfirm, stepSet, stepEmpty, stepUndoEdit, stepUndoEntry}
	filings = []rune{stepSure, stepOther, stepGuess, stepNothing, stepConfirm, stepSet, stepUndoEdit, stepClaudeUndoes}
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
	order string
	is    held
	done  []change // every entry, oldest first
	merge int      // which of them is of the merge that can be undone, -1 for none
	filed bool
	idle  bool // it failed, or a step did nothing, so a shorter order has the rest
	trail string
}

// change is how a detail was before an entry, and the values that gave it.
type change struct {
	was    held
	gave   []string
	claude bool // made through Claude
	filed  bool // made by Archive
	undone bool
}

// newest is the last entry that stands, -1 for none.
func (p *walked) newest() int {
	for i := len(p.done) - 1; i >= 0; i-- {
		if !p.done[i].undone {
			return i
		}
	}
	return -1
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
		return []string{so}
	}
	next := stepMerge
	if merged {
		next = stepUndoMerge
	}
	return append(globals(n-1, so+".", merged), globals(n-1, so+string(next), !merged)...)
}

// fill is every order with one of steps for each '.' of global, but for an undo with
// nothing before it to undo.
func fill(global string, steps []rune) []string {
	i := strings.IndexByte(global, '.')
	if i < 0 {
		return []string{global}
	}
	var out []string
	for _, s := range steps {
		if s == stepUndoEdit && !strings.ContainsAny(global[:i], "sefogn") || s == stepClaudeUndoes && !strings.ContainsAny(global[:i], "sefognM") ||
			s == stepUndoEntry && strings.LastIndexByte(global[:i], stepMerge) <= strings.LastIndexByte(global[:i], stepUndoMerge) {
			continue
		}
		out = append(out, fill(global[:i]+string(s)+global[i+1:], steps)...)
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
		if strings.ContainsRune(global, stepMerge) {
			walk(t, states, global, fill(global, edits), admin)
		}
	}
}

func TestEveryOrderOfFilingAgainMergingEditingAndUndoingGivesBackWhatWasThere(t *testing.T) {
	states := []origin{
		{attributes.One, detail{value: "Chess", guess: true}, detail{}, "Golf"},
		{attributes.Several, detail{value: "Chess"}, detail{value: "Golf", guess: true}, "Golf"},
		{attributes.Several, detail{value: "Chess", guess: true}, detail{value: "Golf"}, "Golf"},
	}
	claude := admin
	claude.ViaClaude = true
	for _, global := range globals(3, "", false) {
		walk(t, states, global, fill(global, filings), admin)
	}
	walk(t, states, "...", fill("...", filings), claude)
	// What a person had set as the merge ran is no longer so when that is undone.
	walk(t, states, "..M.", []string{"fsMk"}, admin)
}

// walk is world.walk in a world of its own, with the edits made by p.
func walk(t *testing.T, states []origin, global string, orders []string, p authz.Principal) {
	t.Run(fmt.Sprintf("%s, through Claude %t", global, p.ViaClaude), func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.exec(`PRAGMA synchronous = OFF`)
		w.exec(`UPDATE attributes SET enabled = 0`) // twelve can be on
		w.walk(states, global, orders, p)
	})
}

// walk takes a paper with a detail in each of the states through each of orders, which
// are all of global.
func (w *world) walk(states []origin, global string, orders []string, editor authz.Principal) {
	var from, into, batches []string
	for i, s := range states {
		from = append(from, w.add(fmt.Sprint("Club ", i), s.kind))
		into = append(into, w.add(fmt.Sprint("Team ", i), s.kind))
	}
	var all []*walked
	for n, order := range orders {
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
				edits[p.doc][p.key] = p.save(values, was[p.at], editor.ViaClaude)
			}
		}
		for doc, changes := range edits {
			if _, err := w.store.Edit(ctx, editor, doc, api.PatchRequest{Attributes: changes}); err != nil {
				w.t.Fatal(err)
			}
		}
		if err := w.d.Write(ctx, func(tx *sql.Tx) error {
			for _, p := range all {
				if p.idle {
					continue
				}
				if err := w.files(tx, p, of(p)); err != nil {
					return err
				}
				w.undoes(tx, p, of(p), was[p.at])
			}
			return nil
		}); err != nil {
			w.t.Fatal(err)
		}
		for _, p := range all {
			if newest := max(was[p.at].edit, was[p.at].entry); !p.idle && of(p) == stepClaudeUndoes && newest > 0 {
				w.claudeUndoes(p, newest)
			}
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
	if h.String() != p.is.String() || guessed && !p.filed && !h.hand && !h.guess {
		p.idle = true
		t.Errorf("%+v: want %s:%s", p.origin, p.is, p.trail)
	}
}

// merged notes what a merge did, if it did anything.
func (p *walked) merged(is held) {
	if p.is.String() != is.String() {
		p.merge, p.done, p.is = len(p.done), append(p.done, change{was: p.is, gave: is.values}), is
	}
}

// unmerged takes the merge back where nothing was changed since. A confirmation of
// its value goes with it, but for what else the detail held.
func (p *walked) unmerged(whole bool) {
	if p.merge < 0 {
		return
	}
	merge := &p.done[p.merge]
	if p.newest() <= p.merge {
		now := p.is
		// The whole merge takes off only the value it gave, and puts no mark back. What
		// has lost one since keeps what is on record of it.
		if !whole || p.kind == attributes.Several || slices.Equal(now.values, merge.gave) {
			p.is = p.before(*merge)
		}
		p.is.hand = merge.was.hand && (now.hand || !whole) || now.hand && !p.from.hand && len(p.is.values) > 0
		p.is.guess = p.is.guess || merge.was.guess || whole && merge.was.hand && !now.hand && now.guess
	}
	merge.undone, p.merge = true, -1
}

// unedited takes the newest entry back.
func (p *walked) unedited() {
	last := &p.done[p.newest()]
	p.is, last.undone = p.before(*last), true
}

// before is the detail without the change c. Of a list that is what the change itself did,
// so a value that another one left there stays, as a guess if it is one. A mark found
// then can be the edit's own, but never Archive's.
func (p *walked) before(c change) held {
	out := c.was
	if p.kind == attributes.One {
		return out
	}
	gave := func(v string) bool { return slices.Contains(c.gave, v) }
	had := func(v string) bool { return slices.Contains(c.was.values, v) }
	now := slices.DeleteFunc(slices.Clone(p.is.values), func(v string) bool { return gave(v) && !had(v) })
	if slices.ContainsFunc(now, func(v string) bool { return !had(v) }) {
		out.hand, out.guess = out.hand || c.filed && p.is.hand, out.guess || p.is.guess
	}
	now = append(now, slices.DeleteFunc(slices.Clone(c.was.values), gave)...)
	slices.Sort(now)
	out.values = slices.Compact(now)
	return out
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

// save is the edit that has a detail hold values, and notes it. Claude saving what is
// there says nothing.
func (p *walked) save(values []string, h held, claude bool) api.AttributeChange {
	if !slices.Equal(values, h.values) {
		p.done = append(p.done, change{was: p.is, gave: values, claude: claude})
		p.is.values, p.is.hand = values, true
	} else if h.guess && !h.hand && !claude {
		p.is.hand = true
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
	case step == stepUndoEdit && h.edit > h.entry && undone(h.edit):
		p.unedited()
	case step == stepUndoMerge, step == stepUndoEntry && undone(h.entry):
		p.unmerged(step == stepUndoMerge)
	}
}

// claudeUndoes has Claude undo the newest entry of a paper. That is an entry of its
// own, unless Claude made the other.
func (w *world) claudeUndoes(p *walked, entry int64) {
	w.t.Helper()
	claude := admin
	claude.ViaClaude = true
	if _, _, err := w.store.UndoAsOne(ctx, claude, entry); err != nil {
		w.t.Fatal(err)
	}
	was, i, merge := p.is, p.newest(), p.merge
	if i == merge {
		p.unmerged(false)
	} else {
		p.unedited()
	}
	if !p.done[i].claude {
		p.done = append(p.done, change{was: was, gave: p.is.values, claude: true})
		p.merge = merge
	}
}

// files does a step that files a paper again, as the pipeline does: the value and its
// entry, then what is a guess. What a person set stays.
func (w *world) files(tx *sql.Tx, p *walked, step rune) error {
	to, ok := map[rune]held{
		stepSure: {values: []string{"Chess"}}, stepOther: {values: []string{"Rowing"}},
		stepGuess: {values: []string{"Chess"}, guess: true}, stepNothing: {},
	}[step]
	if !ok || p.is.hand {
		return nil
	}
	if !slices.Equal(p.is.values, to.values) {
		p.done = append(p.done, change{was: p.is, gave: to.values, filed: true})
	}
	p.is, p.filed = to, true
	const of = `FROM document_values u JOIN attributes a ON a.id = u.attribute_id JOIN attribute_values v ON v.id = u.value_id WHERE u.document_id = ?1 AND a.key = ?2`
	held := `SELECT json_object('id', v.id, 'name', v.name) ` + of
	if p.kind == attributes.Several {
		held = `SELECT json_group_array(json_object('id', v.id, 'name', v.name)) ` + of + ` HAVING COUNT(*) > 0`
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, field, old) VALUES (?1, ?3, ?2, (`+held+`))`, p.doc, p.key, noon.Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_values WHERE document_id = ?1 AND attribute_id = (SELECT id FROM attributes WHERE key = ?2)`, p.doc, p.key); err != nil {
		return err
	}
	u := store.Unsure{Sure: []string{p.key}}
	for _, v := range to.values {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO attribute_values (attribute_id, name) SELECT id, ?2 FROM attributes WHERE key = ?1`, p.key, v); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO document_values (document_id, attribute_id, value_id, one, printed)
			SELECT ?1, a.id, v.id, a.kind <> 'several', '' FROM attributes a JOIN attribute_values v ON v.attribute_id = a.id WHERE a.key = ?2 AND v.name = ?3`, p.doc, p.key, v); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE history SET new = (`+held+`) WHERE id = (SELECT MAX(id) FROM history WHERE document_id = ?1 AND field = ?2)`, p.doc, p.key); err != nil {
		return err
	}
	// The same value filed again is no entry.
	if _, err := tx.ExecContext(ctx, `DELETE FROM history WHERE document_id = ? AND field = ? AND old IS new`, p.doc, p.key); err != nil {
		return err
	}
	if to.guess {
		u = store.Unsure{Guessed: []string{p.key}}
	} else if len(to.values) == 0 {
		u = store.Unsure{Empty: []string{p.key}}
	}
	if err := store.SetUnsure(ctx, tx, p.doc, u); err != nil {
		return err
	}
	return store.LogUnsure(ctx, tx, p.doc, u, noon.Unix())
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
