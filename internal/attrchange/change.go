package attrchange

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/store"
)

// New is an attribute to make. Fill asks for it to be filled in on the
// documents already filed.
type New struct {
	Name string
	Kind attributes.Kind
	Rule string
	Fill bool
}

// Patch is a change to an attribute; nil members are kept.
type Patch struct {
	Name        *string  `json:"name,omitempty"`
	Rule        *string  `json:"rule,omitempty"`
	On          *bool    `json:"on,omitempty"`
	Ask         *bool    `json:"ask,omitempty"`
	Everywhere  *bool    `json:"everywhere,omitempty"`
	Collections *[]int64 `json:"collections,omitempty"`
	OnRows      *bool    `json:"on_rows,omitempty"`
	// RowsFrom is, in the record of an edit, the id of the attribute that lost
	// its place on rows.
	RowsFrom int64 `json:"rows_from,omitempty"`
	// Undid is, in the record of an undo, the action it took back.
	Undid string `json:"undid,omitempty"`
	// RuleWas, where given, is the rule that Rule was made from.
	RuleWas *string `json:"-"`
}

// ErrRuleChanged refuses a rule made from one that is no longer the attribute's.
var ErrRuleChanged = errors.New("the rule was changed meanwhile")

const full = "Twelve attributes are on, the most at once. Turn one off or delete one first."

// cleanName is the name as it is kept, unless it is empty, too long, one of
// Archive's own or that of an attribute other than id.
func cleanName(set attributes.Set, id int64, name string) (string, error) {
	name = cleantext.Line(name, math.MaxInt)
	switch {
	case name == "":
		return "", refuse("Give it a name.")
	case utf8.RuneCountInString(name) > limits.AttributeNameRunes:
		return "", refuse("A name can be %d characters at most.", limits.AttributeNameRunes)
	}
	for _, taken := range []string{"Title", "Date", "Collection"} {
		if db.SameName(name, taken) {
			return "", refuse("“%s” is one of Archive’s own. Choose another name.", taken)
		}
	}
	if other, ok := named(set, id, name); ok {
		return "", refuse("Another attribute is called “%s”.", other.Name)
	}
	return name, nil
}

// named is the attribute, other than id and not deleted, that has the name.
func named(set attributes.Set, id int64, name string) (attributes.Attribute, bool) {
	i := slices.IndexFunc(set, func(a attributes.Attribute) bool {
		return a.ID != id && a.DeletedAt == 0 && db.SameName(a.Name, name)
	})
	if i < 0 {
		return attributes.Attribute{}, false
	}
	return set[i], true
}

// room refuses one more attribute on than may be.
func room(set attributes.Set) error {
	if countOn(set) >= limits.AttributesOn {
		return refuse(full)
	}
	return nil
}

// rowable refuses an attribute that cannot show on rows.
func rowable(a attributes.Attribute) error {
	if slices.Contains([]string{"sender", "type", "person", "tag", "note"}, a.Builtin) {
		return refuse("“%s” cannot show on rows.", a.Name)
	}
	return nil
}

// Check refuses what Add or Edit would refuse of p's name, of turning on and of
// the place on rows, so that nobody is asked about a change that cannot be
// made. a is the zero attribute for one still to be made.
func Check(set attributes.Set, a attributes.Attribute, p Patch) error {
	if p.Name != nil {
		if _, err := cleanName(set, a.ID, *p.Name); err != nil {
			return err
		}
	}
	if p.On != nil && *p.On {
		if err := room(set); err != nil {
			return err
		}
	}
	if p.OnRows != nil && *p.OnRows {
		return rowable(a)
	}
	return nil
}

func cleanRule(rule string) (string, error) {
	rule = strings.TrimSpace(rule)
	switch {
	case rule == "":
		return "", refuse("Say what goes in it: write a rule.")
	case utf8.RuneCountInString(rule) > limits.AttributeRuleRunes:
		return "", refuse("A rule can be %d characters at most.", limits.AttributeRuleRunes)
	}
	return rule, nil
}

// Add makes an attribute, on and in every collection.
func (s *Service) Add(ctx context.Context, p authz.Principal, n New) (Attribute, error) {
	var key string
	var filled int
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) error {
		name, err := cleanName(set, 0, n.Name)
		if err != nil {
			return err
		}
		if !slices.Contains([]attributes.Kind{attributes.One, attributes.Several, attributes.ID, attributes.Text, attributes.Date, attributes.Amount}, n.Kind) {
			return refuse("Choose what goes in it.")
		}
		rule, err := cleanRule(n.Rule)
		if err != nil {
			return err
		}
		if err := room(set); err != nil {
			return err
		}
		// The key is made from the id, which the row has only once it is in.
		r, err := tx.ExecContext(ctx, `INSERT INTO attributes (key, name, kind, rule, position, made_at)
			SELECT 'new', ?, ?, ?, COALESCE(MAX(position), 0) + 1, ? FROM attributes`, name, n.Kind, rule, s.now().Unix())
		if err != nil {
			return err
		}
		id, err := r.LastInsertId()
		if err != nil {
			return err
		}
		key = "a" + strconv.FormatInt(id, 10)
		if _, err := tx.ExecContext(ctx, `UPDATE attributes SET key = ? WHERE id = ?`, key, id); err != nil {
			return err
		}
		a := attributes.Attribute{ID: id, Key: key, Name: name, Kind: n.Kind, Enabled: true, Everywhere: true}
		if n.Fill {
			if _, filled, err = fill(ctx, tx, p, a); err != nil {
				return err
			}
		}
		return s.record(ctx, tx, p, store.NewBatch(), actionAdd, a, nil, 0, nil, nil)
	})
	if err != nil {
		return Attribute{}, err
	}
	if filled > 0 {
		s.wake()
	}
	s.changed()
	s.check(ctx, p, key)
	return s.Get(ctx, p, key)
}

// Edit changes the attribute with the key.
func (s *Service) Edit(ctx context.Context, p authz.Principal, key string, patch Patch) (Attribute, error) {
	var words, outward bool
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) error {
		a, err := find(set, key)
		if err != nil {
			return err
		}
		old, new, err := s.difference(ctx, tx, p, set, a, patch)
		if err != nil {
			return err
		}
		if old == nil {
			return nil
		}
		// Sending the rule that stands undoes nobody's change.
		if new.Rule != nil && patch.RuleWas != nil && *patch.RuleWas != a.Rule {
			return ErrRuleChanged
		}
		words = new.Name != nil || new.Rule != nil
		outward = words || new.On != nil
		if err := s.apply(ctx, tx, a, *new); err != nil {
			return err
		}
		return s.record(ctx, tx, p, store.NewBatch(), actionEdit, a, nil, 0, old, new)
	})
	if err != nil {
		return Attribute{}, err
	}
	if outward {
		s.changed()
	}
	if words {
		s.check(ctx, p, key)
	}
	return s.Get(ctx, p, key)
}

// difference checks patch against a and returns what it changes, before and
// after, both nil when it changes nothing.
func (s *Service) difference(ctx context.Context, tx *sql.Tx, p authz.Principal, set attributes.Set, a attributes.Attribute, patch Patch) (*Patch, *Patch, error) {
	old, new := &Patch{}, &Patch{}
	var any bool
	if patch.Name != nil {
		name, err := cleanName(set, a.ID, *patch.Name)
		if err != nil {
			return nil, nil, err
		}
		if name != a.Name {
			old.Name, new.Name, any = &a.Name, &name, true
		}
	}
	if patch.Rule != nil {
		rule, err := cleanRule(*patch.Rule)
		if err != nil {
			return nil, nil, err
		}
		if rule != a.Rule {
			old.Rule, new.Rule, any = &a.Rule, &rule, true
		}
	}
	flag := func(was bool, want *bool, o, n **bool) {
		if want != nil && *want != was {
			*o, *n, any = &was, want, true
		}
	}
	flag(a.Enabled, patch.On, &old.On, &new.On)
	flag(a.Ask, patch.Ask, &old.Ask, &new.Ask)
	flag(a.OnRows, patch.OnRows, &old.OnRows, &new.OnRows)
	if err := Check(set, a, *new); err != nil {
		return nil, nil, err
	}
	if new.OnRows != nil && *new.OnRows {
		if i := slices.IndexFunc(set, func(o attributes.Attribute) bool { return o.OnRows && o.DeletedAt == 0 }); i >= 0 {
			old.RowsFrom = set[i].ID
		}
	}
	if patch.Everywhere == nil && patch.Collections == nil {
		if !any {
			return nil, nil, nil
		}
		return old, new, nil
	}
	everywhere, collections := a.Everywhere, a.Collections
	if patch.Everywhere != nil {
		everywhere = *patch.Everywhere
	}
	if patch.Collections != nil {
		collections = Collections(p, a, *patch.Collections)
		for _, c := range collections {
			var there bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM collections WHERE id = ?)`, c).Scan(&there); err != nil {
				return nil, nil, err
			}
			if !there {
				return nil, nil, refuse("That collection does not exist.")
			}
		}
	}
	if !everywhere && len(collections) == 0 {
		return nil, nil, refuse("Choose at least one collection, or choose all of them.")
	}
	flag(a.Everywhere, &everywhere, &old.Everywhere, &new.Everywhere)
	if !slices.Equal(collections, a.Collections) {
		was := append([]int64{}, a.Collections...)
		now := append([]int64{}, collections...)
		old.Collections, new.Collections, any = &was, &now, true
	}
	if !any {
		return nil, nil, nil
	}
	return old, new, nil
}

// Collections is where a applies once p has chosen: the choice, and those of
// a's that p cannot see and so cannot have chosen to leave out.
func Collections(p authz.Principal, a attributes.Attribute, chosen []int64) []int64 {
	out := slices.Clone(chosen)
	for _, c := range a.Collections {
		if !query.SeesCollection(p, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// apply writes a checked patch, and does what switching the attribute does.
func (s *Service) apply(ctx context.Context, tx *sql.Tx, a attributes.Attribute, patch Patch) error {
	set := func(column string, v any) error {
		_, err := tx.ExecContext(ctx, "UPDATE attributes SET "+column+" = ? WHERE id = ?", v, a.ID) //nolint:gosec // columns are fixed here
		return err
	}
	if patch.Name != nil {
		if err := set("name", *patch.Name); err != nil {
			return err
		}
	}
	if patch.Rule != nil {
		if err := set("rule", *patch.Rule); err != nil {
			return err
		}
	}
	if patch.Ask != nil {
		if err := set("ask", *patch.Ask); err != nil {
			return err
		}
	}
	if patch.Everywhere != nil {
		if err := set("everywhere", *patch.Everywhere); err != nil {
			return err
		}
	}
	if patch.Collections != nil {
		if err := setCollections(ctx, tx, a.ID, *patch.Collections); err != nil {
			return err
		}
	}
	if patch.OnRows != nil {
		if *patch.OnRows {
			if _, err := tx.ExecContext(ctx, `UPDATE attributes SET on_rows = 0 WHERE on_rows = 1`); err != nil {
				return err
			}
		}
		if err := set("on_rows", *patch.OnRows); err != nil {
			return err
		}
	}
	if patch.On == nil {
		return nil
	}
	if err := set("enabled", *patch.On); err != nil {
		return err
	}
	return s.switched(ctx, tx, a)
}

// setCollections replaces where a limited attribute applies, leaving out any
// collection that is gone.
func setCollections(ctx context.Context, tx *sql.Tx, attribute int64, collections []int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM attribute_collections WHERE attribute_id = ?`, attribute); err != nil {
		return err
	}
	for _, c := range collections {
		if _, err := tx.ExecContext(ctx, `INSERT INTO attribute_collections (attribute_id, collection_id) SELECT ?, id FROM collections WHERE id = ?`, attribute, c); err != nil {
			return err
		}
	}
	return nil
}

// switched follows a change to whether a is on: what was still to be filled is
// dropped, its questions are held or brought back, and search is written again.
func (s *Service) switched(ctx context.Context, tx *sql.Tx, a attributes.Attribute) error {
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return err
	}
	if !set.On(a.Key) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM attribute_fills WHERE attribute_id = ?`, a.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM attribute_filled WHERE attribute_id = ?`, a.ID); err != nil {
			return err
		}
	}
	if err := s.questions(ctx, tx, set); err != nil {
		return err
	}
	return reindex(ctx, tx, a)
}

// Delete hides the attribute and keeps its values for limits.AttributeUndo.
// Without confirm it changes nothing and returns an *ImpactError.
func (s *Service) Delete(ctx context.Context, p authz.Principal, key string, confirm bool) error {
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) error {
		if !seesEverything(p) {
			return refuse(onlyWhoSeesAll)
		}
		a, err := find(set, key)
		if err != nil {
			return err
		}
		im, err := impact(ctx, tx, p, a)
		if err != nil {
			return err
		}
		if !confirm {
			return &ImpactError{Key: a.Key, Name: a.Name, Impact: im}
		}
		return s.delete(ctx, tx, p, a)
	})
	if err != nil {
		return err
	}
	s.changed()
	return nil
}

func (s *Service) delete(ctx context.Context, tx *sql.Tx, p authz.Principal, a attributes.Attribute) error {
	var documents int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents WHERE id IN ("+carriers(a)+")").Scan(&documents); err != nil { //nolint:gosec // conditions are fixed text
		return err
	}
	old, err := hide(ctx, tx, a, s.now().Unix(), 0)
	if err != nil {
		return err
	}
	if err := s.switched(ctx, tx, a); err != nil {
		return err
	}
	return s.record(ctx, tx, p, store.NewBatch(), actionDelete, a, nil, documents, old, nil)
}

// hide deletes a, merged into into unless that is 0. It gives up its place on
// rows, which the returned patch remembers for the undo.
func hide(ctx context.Context, tx *sql.Tx, a attributes.Attribute, at, into int64) (*Patch, error) {
	var mergedInto any
	if into != 0 {
		mergedInto = into
	}
	_, err := tx.ExecContext(ctx, `UPDATE attributes SET deleted_at = ?, merged_into = ?, on_rows = 0 WHERE id = ?`, at, mergedInto, a.ID)
	if err != nil || !a.OnRows {
		return nil, err
	}
	return &Patch{OnRows: &a.OnRows}, nil
}

// PutBack brings back, empty and as it came, a ready-made attribute that was
// deleted too long ago to be undone.
func (s *Service) PutBack(ctx context.Context, p authz.Principal, builtin string) (Attribute, error) {
	var key string
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) error {
		i := slices.IndexFunc(set, func(a attributes.Attribute) bool { return a.Builtin == builtin })
		ready := attributes.Ready()
		j := slices.IndexFunc(ready, func(a attributes.Attribute) bool { return a.Builtin == builtin })
		if builtin == "" || i < 0 || j < 0 || !s.puttable(set[i]) {
			return store.ErrNotFound
		}
		a, r := set[i], ready[j]
		key = a.Key
		if other, ok := named(set, a.ID, r.Name); ok {
			return refuse("You already have an attribute called “%s”. Rename it first.", other.Name)
		}
		if a.ClearedAt == 0 {
			if err := s.clear(ctx, tx, a); err != nil {
				return err
			}
		}
		rows := r.OnRows && !slices.ContainsFunc(set, func(o attributes.Attribute) bool { return o.OnRows && o.ID != a.ID && o.DeletedAt == 0 })
		if rows {
			if _, err := tx.ExecContext(ctx, `UPDATE attributes SET on_rows = 0 WHERE on_rows = 1`); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE attributes SET name = ?, rule = ?, line = ?, enabled = ?, ask = ?, everywhere = 1, on_rows = ?,
			made_at = ?, deleted_at = NULL, merged_into = NULL, cleared_at = NULL WHERE id = ?`,
			r.Name, r.Rule, r.Line, countOn(set) < limits.AttributesOn, r.Ask, rows, s.now().Unix(), a.ID); err != nil {
			return err
		}
		if err := setCollections(ctx, tx, a.ID, nil); err != nil {
			return err
		}
		a.Name = r.Name
		return s.record(ctx, tx, p, store.NewBatch(), actionPutBack, a, nil, 0, nil, nil)
	})
	if err != nil {
		return Attribute{}, err
	}
	s.changed()
	return s.Get(ctx, p, key)
}

// Setup sets which ready-made attributes are on, while nothing is filed. It
// records no change.
func (s *Service) Setup(ctx context.Context, p authz.Principal, on []string) error {
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) error {
		var filed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents)`).Scan(&filed); err != nil {
			return err
		}
		if filed {
			return refuse("Documents are already filed. Turn attributes on and off in Settings.")
		}
		for _, builtin := range on {
			if builtin == "" || !slices.ContainsFunc(set, func(a attributes.Attribute) bool { return a.Builtin == builtin && a.DeletedAt == 0 }) {
				return refuse("There is no ready-made attribute %q.", builtin)
			}
		}
		n := 0
		for i, a := range set {
			if a.Builtin != "" && a.DeletedAt == 0 {
				set[i].Enabled = slices.Contains(on, a.Builtin)
				if _, err := tx.ExecContext(ctx, `UPDATE attributes SET enabled = ? WHERE id = ?`, set[i].Enabled, a.ID); err != nil {
					return err
				}
			}
			if set[i].On() {
				n++
			}
		}
		if n > limits.AttributesOn {
			return refuse(full)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.changed()
	return nil
}

// Fill queues the attribute to be filled in on the documents already filed that
// have none, and returns how many of them p sees.
func (s *Service) Fill(ctx context.Context, p authz.Principal, key string) (int, error) {
	var seen, queued int
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) error {
		a, err := fillable(set, key)
		if err != nil {
			return err
		}
		seen, queued, err = fill(ctx, tx, p, a)
		return err
	})
	if err != nil {
		return 0, err
	}
	if queued > 0 {
		s.wake()
	}
	return seen, nil
}

// Waiting is how many documents p sees that Fill would take now.
func (s *Service) Waiting(ctx context.Context, p authz.Principal, key string) (int, error) {
	if err := admin(p); err != nil {
		return 0, err
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return 0, err
	}
	a, err := fillable(set, key)
	if err != nil {
		return 0, err
	}
	return seenUnfilled(ctx, s.DB.R, p, a)
}

// fillable is the attribute with the key, which must be on.
func fillable(set attributes.Set, key string) (attributes.Attribute, error) {
	a, err := find(set, key)
	if err == nil && !a.On() {
		err = refuse("“%s” is off. Turn it on in Settings first.", a.Name)
	}
	return a, err
}

// unfilled is what follows "FROM documents d" to choose every filed document
// where a applies, holds nothing and was not set by hand.
func unfilled(a attributes.Attribute) (string, []any) {
	marked, mark := handMark(a, "d.id")
	return " WHERE d.trashed_at IS NULL AND d.status <> 'processing' AND d.id NOT IN (" + carriers(a) + ") AND NOT " + marked +
			" AND (? OR d.collection_id IN (SELECT collection_id FROM attribute_collections WHERE attribute_id = ?))",
		[]any{mark, a.Everywhere, a.ID}
}

func seenUnfilled(ctx context.Context, q querier, p authz.Principal, a attributes.Attribute) (n int, err error) {
	empty, args := unfilled(a)
	scope, visible := authz.Visible(p, "d", authz.Live)
	err = q.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d"+empty+" AND "+scope, append(args, visible...)...).Scan(&n) //nolint:gosec // conditions are fixed text
	return n, err
}

// filling reports whether a fill of a has a document left that it can do.
func filling(ctx context.Context, q querier, a attributes.Attribute) (yes bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM attribute_fills f JOIN documents d ON d.id = f.document_id
		WHERE f.attribute_id = ? AND d.trashed_at IS NULL)`, a.ID).Scan(&yes)
	return yes, err
}

// progress is how far the fill of a is, over the documents p sees, nil when none runs.
func (s *Service) progress(ctx context.Context, p authz.Principal, a attributes.Attribute) (*Progress, error) {
	if !a.On() {
		return nil, nil
	}
	running, err := filling(ctx, s.DB.R, a)
	if err != nil || !running {
		return nil, err
	}
	scope, args := authz.Visible(p, "d", authz.Live)
	var left, done int
	err = s.DB.R.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM attribute_fills f JOIN documents d ON d.id = f.document_id WHERE f.attribute_id = ? AND `+scope+`),
		(SELECT COUNT(*) FROM attribute_filled f JOIN documents d ON d.id = f.document_id WHERE f.attribute_id = ? AND `+scope+`
			AND NOT EXISTS (SELECT 1 FROM attribute_fills x WHERE x.attribute_id = f.attribute_id AND x.document_id = f.document_id))`, //nolint:gosec // the condition is authz's
		slices.Concat([]any{a.ID}, args, []any{a.ID}, args)...).Scan(&left, &done)
	if err != nil {
		return nil, err
	}
	out := &Progress{Resting: s.Resting != nil && s.Resting()}
	// With all that p sees done, the numbers would read as a fill that is over.
	if left > 0 {
		out.Done, out.Total = done, done+left
	}
	return out, nil
}

// fill queues what unfilled chooses. It returns how many of them p sees, and how
// many there are.
func fill(ctx context.Context, tx *sql.Tx, p authz.Principal, a attributes.Attribute) (seen, queued int, err error) {
	if seen, err = seenUnfilled(ctx, tx, p, a); err != nil {
		return 0, 0, err
	}
	// A fill that ended with its last documents trashed has left its count behind.
	if running, err := filling(ctx, tx, a); err != nil {
		return 0, 0, err
	} else if !running {
		if _, err := tx.ExecContext(ctx, `DELETE FROM attribute_filled WHERE attribute_id = ?`, a.ID); err != nil {
			return 0, 0, err
		}
	}
	empty, args := unfilled(a)
	r, err := tx.ExecContext(ctx, "INSERT INTO attribute_fills(attribute_id, document_id) SELECT ?, d.id FROM documents d"+empty+ //nolint:gosec // conditions are fixed text
		" ON CONFLICT (attribute_id, document_id) DO UPDATE SET tries = 0, after = 0", append([]any{a.ID}, args...)...)
	if err != nil {
		return 0, 0, err
	}
	n, err := r.RowsAffected()
	return seen, int(n), err
}
