package attrchange

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
)

// The kinds of attribute_moves: what the undo of a merge has to take back.
const (
	moveValue  = "value"  // a document got a value of a list, or, with no value, how its detail was
	moveDetail = "detail" // a document got a text, date or amount
	moveMade   = "made"   // the merge made a name or account
	moveID     = "id"     // an ID was added to an account that existed
	moveAlias  = "alias"  // another name was added to a value that existed
)

// moved is attribute_moves.was.
type moved struct {
	Text     *string `json:"text,omitempty"`
	Amount   *int64  `json:"amount,omitempty"`
	Currency string  `json:"currency,omitempty"`
	Name     string  `json:"name,omitempty"`
	Norm     string  `json:"norm,omitempty"`

	// How the kept detail of a document was, once for each document.
	Mark bool `json:"mark,omitempty"` // set by hand before the merge
	// Whether it was on record as guessed after the merge and before it.
	Wrote  bool `json:"wrote,omitempty"`
	Before bool `json:"before,omitempty"`
	// Where the merge changed the mark alone: the entry in force then, 0 for none.
	Last *int64 `json:"last,omitempty"`
}

// mergeable is the pair of a merge, or why it cannot be made.
func mergeable(p authz.Principal, set attributes.Set, key, into string) (from, to attributes.Attribute, err error) {
	if !seesEverything(p) {
		return from, to, refuse(onlyWhoSeesAll)
	}
	if from, err = find(set, key); err != nil {
		return from, to, err
	}
	if to, err = find(set, into); err != nil {
		return from, to, err
	}
	switch {
	case from.ID == to.ID:
		err = refuse("Choose another attribute to merge into.")
	case from.ByArchive() || to.ByArchive():
		err = refuse("Archive fills Origin in itself, so it cannot be merged.")
	case !to.On():
		err = refuse("“%s” is off. Turn it on in Settings first.", to.Name)
	case from.Kind != to.Kind && (from.Kind != attributes.One || to.Kind != attributes.Several):
		err = refuse("“%s” and “%s” hold different things, so they cannot be merged.", from.Name, to.Name)
	}
	return from, to, err
}

// Merge copies the values of the attribute key into the attribute into and
// deletes the first, and returns the batch that undoes it. Where the kept one
// holds a single value already, that one stays.
func (s *Service) Merge(ctx context.Context, p authz.Principal, key, into string) (string, error) {
	batch := store.NewBatch()
	err := s.write(ctx, p, func(tx *sql.Tx, set attributes.Set) error {
		from, to, err := mergeable(p, set, key, into)
		if err != nil {
			return err
		}
		m := merger{s: s, ctx: ctx, tx: tx, p: p, from: from, to: to, batch: batch}
		docs, err := m.run()
		if err != nil {
			return err
		}
		old, err := hide(ctx, tx, from, s.now().Unix(), to.ID)
		if err != nil {
			return err
		}
		if err := s.switched(ctx, tx, from); err != nil {
			return err
		}
		if err := store.Reindex(ctx, tx, docs); err != nil {
			return err
		}
		return s.record(ctx, tx, p, batch, actionMerge, from, &to, len(docs), old, nil)
	})
	if err != nil {
		return "", err
	}
	s.changed()
	return batch, nil
}

type merger struct {
	s        *Service
	ctx      context.Context
	tx       *sql.Tx
	p        authz.Principal
	from, to attributes.Attribute
	batch    string
}

// carried is what one document holds of the merged attribute.
type carried struct {
	doc, value int64
	printed    string
	text       sql.NullString
	amount     sql.NullInt64
	currency   string
}

// run copies and returns the documents that got something.
func (m *merger) run() ([]int64, error) {
	var values map[int64]int64
	if m.from.Source() != (attributes.Source{}) {
		var err error
		if values, err = m.values(); err != nil {
			return nil, err
		}
	}
	all, err := m.carried()
	if err != nil {
		return nil, err
	}
	var docs []int64
	for len(all) > 0 {
		doc := all[0].doc
		n := slices.IndexFunc(all, func(c carried) bool { return c.doc != doc })
		if n < 0 {
			n = len(all)
		}
		got, err := m.copy(doc, all[:n], values)
		if err != nil {
			return nil, fmt.Errorf("attrchange: merge document %d: %w", doc, err)
		}
		if got {
			docs = append(docs, doc)
		}
		all = all[n:]
	}
	return docs, nil
}

func (m *merger) carried() ([]carried, error) {
	query := fmt.Sprintf("SELECT document_id, 0, '', text, amount, currency FROM document_details WHERE attribute_id = %d", m.from.ID)
	switch source := m.from.Source(); {
	case source.Links != "":
		printed := "''"
		if m.from.Builtin == "" || m.from.Kind == attributes.ID {
			printed = "printed"
		}
		query = "SELECT document_id, value_id, " + printed + ", NULL, NULL, '' FROM " + source.Links
	case m.from.Builtin == "note":
		query = "SELECT id, 0, '', note, NULL, '' FROM documents WHERE note <> ''"
	}
	rows, err := m.tx.QueryContext(m.ctx, query+" ORDER BY 1, 2") //nolint:gosec // conditions are fixed text
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []carried
	for rows.Next() {
		var c carried
		if err := rows.Scan(&c.doc, &c.value, &c.printed, &c.text, &c.amount, &c.currency); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

func (m *merger) move(what string, doc, value int64, was *moved) error {
	var d, v, w any
	if doc != 0 {
		d = doc
	}
	if value != 0 {
		v = value
	}
	if was != nil {
		b, err := json.Marshal(was)
		if err != nil {
			return err
		}
		w = string(b)
	}
	_, err := m.tx.ExecContext(m.ctx, `INSERT INTO attribute_moves (batch, what, document_id, value_id, was) VALUES (?, ?, ?, ?, ?)`, m.batch, what, d, v, w)
	return err
}

// values gives every value of the merged attribute its counterpart in the kept
// one, by id.
func (m *merger) values() (map[int64]int64, error) {
	type value struct {
		id        int64
		name, own string
	}
	own := "''"
	if m.from.Builtin == "" || m.from.Kind == attributes.ID {
		own = "own_name"
	}
	rows, err := m.tx.QueryContext(m.ctx, "SELECT id, name, "+own+" FROM "+m.from.Source().Values+" ORDER BY id") //nolint:gosec // tables are fixed
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var all []value
	for rows.Next() {
		var v value
		if err := rows.Scan(&v.id, &v.name, &v.own); err != nil {
			return nil, err
		}
		all = append(all, v)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, v := range all {
		if m.to.Kind == attributes.ID {
			out[v.id], err = m.account(v.id, v.name, v.own)
		} else {
			out[v.id], err = m.named(v.id, v.name)
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// named is the kept attribute's value of the name, found as a typed name is.
func (m *merger) named(from int64, name string) (int64, error) {
	id, err := attributes.Find(m.ctx, m.tx, m.to, name)
	made := errors.Is(err, sql.ErrNoRows)
	if made {
		if id, err = attributes.Upsert(m.ctx, m.tx, m.to, name); err == nil {
			err = m.move(moveMade, 0, id, nil)
		}
	}
	if err != nil {
		return 0, err
	}
	rows, err := m.tx.QueryContext(m.ctx, `SELECT name FROM attribute_aliases WHERE attribute_id = ? AND value_id = ? ORDER BY name`, m.from.ID, from)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var others []string
	for rows.Next() {
		var other string
		if err := rows.Scan(&other); err != nil {
			return 0, err
		}
		others = append(others, other)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	for _, other := range others {
		// A name the kept attribute already knows stays what it means there.
		if _, err := attributes.Find(m.ctx, m.tx, m.to, other); !errors.Is(err, sql.ErrNoRows) {
			if err != nil {
				return 0, err
			}
			continue
		}
		if err := attributes.AddAlias(m.ctx, m.tx, m.to, other, id, m.batch); err != nil {
			return 0, err
		}
		if !made {
			if err := m.move(moveAlias, 0, id, &moved{Name: other}); err != nil {
				return 0, err
			}
		}
	}
	return id, nil
}

// account is the kept attribute's account that shares an ID with the merged one,
// else one made like it, holding the IDs of both.
func (m *merger) account(from int64, name, own string) (int64, error) {
	rows, err := m.tx.QueryContext(m.ctx, `SELECT norm, shown FROM attribute_ids WHERE attribute_id = ? AND value_id = ? ORDER BY norm`, m.from.ID, from)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var all [][2]string
	for rows.Next() {
		var id [2]string
		if err := rows.Scan(&id[0], &id[1]); err != nil {
			return 0, err
		}
		all = append(all, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	var target int64
	missing := all[:0:0]
	for _, id := range all {
		var owner int64
		err := m.tx.QueryRowContext(m.ctx, `SELECT value_id FROM attribute_ids WHERE attribute_id = ? AND norm = ?`, m.to.ID, id[0]).Scan(&owner)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			missing = append(missing, id)
		case err != nil:
			return 0, err
		case target == 0:
			target = owner
		}
	}
	made := target == 0
	if made {
		var taken bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM attribute_values WHERE attribute_id = ? AND name = ?)`, m.to.ID, name).Scan(&taken); err != nil {
			return 0, err
		}
		if taken {
			name = fmt.Sprintf("%s (%d)", name, from)
		}
		r, err := m.tx.ExecContext(m.ctx, `INSERT INTO attribute_values (attribute_id, name, own_name) VALUES (?, ?, ?)`, m.to.ID, name, own)
		if err != nil {
			return 0, err
		}
		if target, err = r.LastInsertId(); err != nil {
			return 0, err
		}
		if err := m.move(moveMade, 0, target, nil); err != nil {
			return 0, err
		}
	}
	for _, id := range missing {
		if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, ?, ?)`, m.to.ID, id[0], target, id[1]); err != nil {
			return 0, err
		}
		if !made {
			if err := m.move(moveID, 0, target, &moved{Norm: id[0]}); err != nil {
				return 0, err
			}
		}
	}
	return target, nil
}

// landing is the kept attribute's value one document gets. A document stands on
// the account that has the ID printed on it, which need not be where the merged
// account's other IDs went.
func (m *merger) landing(c carried, values map[int64]int64) (int64, error) {
	if m.to.Kind == attributes.ID && c.printed != "" {
		var owner int64
		err := m.tx.QueryRowContext(m.ctx, `SELECT value_id FROM attribute_ids WHERE attribute_id = ? AND norm = ?`, m.to.ID, idmatch.Norm(c.printed)).Scan(&owner)
		if !errors.Is(err, sql.ErrNoRows) {
			return owner, err
		}
	}
	return values[c.value], nil
}

// copy puts what a document held of the merged attribute on the kept one, where
// there is room for it, and the hand mark of a value that is there already. It
// records both for both kinds of undo, and reports whether a value was added.
func (m *merger) copy(doc int64, held []carried, values map[int64]int64) (bool, error) {
	before, err := state(m.ctx, m.tx, m.to, doc)
	if err != nil {
		return false, err
	}
	mark, err := marked(m.ctx, m.tx, m.to, doc)
	if err != nil {
		return false, err
	}
	source, err := marked(m.ctx, m.tx, m.from, doc)
	if err != nil {
		return false, err
	}
	list, ok := before.([]ref)
	empty := before == nil || ok && len(list) == 0
	// A person emptied it, and only a value a person set may fill it again.
	if mark && !source && empty {
		return false, nil
	}
	if m.to.Kind != attributes.Several && !empty {
		if same, err := m.same(before, held[0], values); err != nil || !same {
			return false, err
		}
		held = nil
	}
	got := false
	for _, c := range held {
		if m.to.Source() != (attributes.Source{}) {
			value, err := m.landing(c, values)
			if err != nil {
				return false, err
			}
			added, err := link(m.ctx, m.tx, m.to, doc, value, c.printed)
			if err != nil {
				return false, err
			}
			if !added {
				continue
			}
			if err := m.move(moveValue, doc, value, nil); err != nil {
				return false, err
			}
		} else {
			if err := setDetail(m.ctx, m.tx, m.to, c); err != nil {
				return false, err
			}
			was := &moved{Currency: c.currency}
			if c.text.Valid {
				was.Text = &c.text.String
			}
			if c.amount.Valid {
				was.Amount = &c.amount.Int64
			}
			if err := m.move(moveDetail, doc, 0, was); err != nil {
				return false, err
			}
		}
		got = true
	}
	if source && !mark {
		if err := setMark(m.ctx, m.tx, m.to, doc, true); err != nil {
			return false, err
		}
	}
	if !got {
		if mark || !source {
			return false, nil
		}
		// Like a value confirmed on the document, a mark alone is no entry of its history.
		last, err := inForce(m.ctx, m.tx, m.to, doc)
		if err != nil {
			return false, err
		}
		return false, m.move(moveValue, doc, 0, &moved{Last: &last})
	}
	had, err := store.GuessRow(m.ctx, m.tx, doc, m.to.Key)
	if err != nil {
		return false, err
	}
	theirs, err := store.GuessRow(m.ctx, m.tx, doc, m.from.Key)
	if err != nil {
		return false, err
	}
	// One guess among the values makes the detail a guess, unless a person set it.
	wrote := had && !empty || theirs && !source && !mark
	if err := store.SetGuessRow(m.ctx, m.tx, doc, m.to.Key, wrote); err != nil {
		return false, err
	}
	if err := m.move(moveValue, doc, 0, &moved{Mark: mark, Wrote: wrote, Before: had}); err != nil {
		return false, err
	}
	after, err := state(m.ctx, m.tx, m.to, doc)
	if err != nil {
		return false, err
	}
	return true, m.log(doc, mark, before, after)
}

// same reports whether the one value a document holds is the one c would bring.
func (m *merger) same(holds any, c carried, values map[int64]int64) (bool, error) {
	switch holds := holds.(type) {
	case ref:
		value, err := m.landing(c, values)
		return holds.ID == value, err
	case money:
		return holds == money{c.amount.Int64, c.currency}, nil
	}
	return holds == c.text.String, nil
}

// inForce is the newest entry of a document's history for a that is not undone,
// 0 for none.
func inForce(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc int64) (id int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM history WHERE document_id = ? AND field = ? AND undone_at IS NULL`,
		doc, attributes.HistoryField(a.Key)).Scan(&id)
	return id, err
}

// log writes the history entry of the kept attribute on a document, so that the
// undo of an earlier entry cannot pass over the merged value unseen.
func (m *merger) log(doc int64, wasSet bool, before, after any) error {
	var user, old, new any
	if m.p.UserID != 0 {
		user = m.p.UserID
	}
	for _, v := range []struct {
		from any
		to   *any
	}{{before, &old}, {after, &new}} {
		if v.from == nil {
			continue
		}
		b, err := json.Marshal(v.from)
		if err != nil {
			return err
		}
		*v.to = string(b)
	}
	_, err := m.tx.ExecContext(m.ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch, was_set)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, doc, m.s.now().Unix(), user, m.p.ViaClaude, attributes.HistoryField(m.to.Key), old, new, m.batch, wasSet)
	return err
}

type ref struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Printed string `json:"printed,omitempty"`
}

type money struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// state is what a document holds for a, as history records it, nil for nothing.
func state(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc int64) (any, error) {
	if source := a.Source(); source != (attributes.Source{}) {
		printed := "''"
		if a.Kind == attributes.ID {
			printed = "u.printed"
		}
		rows, err := tx.QueryContext(ctx, "SELECT v.id, v.name, "+printed+" FROM "+source.Links+" u JOIN "+source.Values+ //nolint:gosec // tables are fixed
			" v ON v.id = u.value_id WHERE u.document_id = ? ORDER BY v.name COLLATE "+db.Natural, doc)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		list := []ref{}
		for rows.Next() {
			var r ref
			if err := rows.Scan(&r.ID, &r.Name, &r.Printed); err != nil {
				return nil, err
			}
			list = append(list, r)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
		switch {
		// The lists a document had from the start record an empty one as such.
		case a.Kind == attributes.Several && (len(list) > 0 || a.Builtin == "person" || a.Builtin == "tag"):
			return list, nil
		case len(list) == 0:
			return nil, nil
		case a.Kind != attributes.ID:
			return list[0], nil
		}
		// An account is named by the ID of this document, never by another of its own.
		r := list[0]
		r.Name = r.Printed
		if r.Printed != "" {
			err := tx.QueryRowContext(ctx, `SELECT shown FROM attribute_ids WHERE attribute_id = ? AND norm = ?`, a.ID, idmatch.Norm(r.Printed)).Scan(&r.Name)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		return r, nil
	}
	if a.Builtin == "note" {
		var note string
		if err := tx.QueryRowContext(ctx, `SELECT note FROM documents WHERE id = ?`, doc).Scan(&note); err != nil || note == "" {
			return nil, err
		}
		return note, nil
	}
	var text sql.NullString
	var amount sql.NullInt64
	var currency string
	err := tx.QueryRowContext(ctx, `SELECT text, amount, currency FROM document_details WHERE document_id = ? AND attribute_id = ?`, doc, a.ID).
		Scan(&text, &amount, &currency)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	case a.Kind == attributes.Amount:
		return money{amount.Int64, currency}, nil
	}
	return text.String, nil
}

func marked(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc int64) (bool, error) {
	cond, arg := handMark(a, "?")
	var yes bool
	err := tx.QueryRowContext(ctx, "SELECT "+cond, doc, arg).Scan(&yes) //nolint:gosec // conditions are fixed text
	return yes, err
}

func setMark(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc int64, on bool) error {
	var err error
	switch bit := bitOf(a); {
	case bit != 0 && on:
		_, err = tx.ExecContext(ctx, `UPDATE documents SET set_by_person = set_by_person | ? WHERE id = ?`, int64(bit), doc)
	case bit != 0:
		_, err = tx.ExecContext(ctx, `UPDATE documents SET set_by_person = set_by_person & ~? WHERE id = ?`, int64(bit), doc)
	case on:
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO document_by_hand (document_id, attribute_id) VALUES (?, ?)`, doc, a.ID)
	default:
		_, err = tx.ExecContext(ctx, `DELETE FROM document_by_hand WHERE document_id = ? AND attribute_id = ?`, doc, a.ID)
	}
	return err
}

// link gives a document a value of a list attribute, and reports whether it did
// not have it already.
func link(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc, value int64, printed string) (bool, error) {
	var query string
	args := []any{value, doc}
	switch a.Builtin {
	case "sender":
		query = `UPDATE documents SET sender_id = ? WHERE id = ?`
	case "type":
		query = `UPDATE documents SET type_id = ? WHERE id = ?`
	case "person":
		query = `INSERT OR IGNORE INTO document_people (person_id, document_id) VALUES (?, ?)`
	case "tag":
		query = `INSERT OR IGNORE INTO document_tags (tag_id, document_id) VALUES (?, ?)`
	default:
		query = `INSERT OR IGNORE INTO document_values (value_id, document_id, attribute_id, one, printed) VALUES (?, ?, ?, ?, ?)`
		args = append(args, a.ID, a.Kind != attributes.Several, printed)
	}
	r, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// unlink takes the value off the document, where the document still has it.
func unlink(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc, value int64) error {
	var query string
	args := []any{doc, value}
	switch a.Builtin {
	case "sender":
		query = `UPDATE documents SET sender_id = NULL WHERE id = ? AND sender_id = ?`
	case "type":
		query = `UPDATE documents SET type_id = NULL WHERE id = ? AND type_id = ?`
	case "person":
		query = `DELETE FROM document_people WHERE document_id = ? AND person_id = ?`
	case "tag":
		query = `DELETE FROM document_tags WHERE document_id = ? AND tag_id = ?`
	default:
		query = `DELETE FROM document_values WHERE document_id = ? AND value_id = ? AND attribute_id = ?`
		args = append(args, a.ID)
	}
	_, err := tx.ExecContext(ctx, query, args...)
	return err
}

func setDetail(ctx context.Context, tx *sql.Tx, a attributes.Attribute, c carried) error {
	if a.Builtin == "note" {
		_, err := tx.ExecContext(ctx, `UPDATE documents SET note = ? WHERE id = ?`, c.text.String, c.doc)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO document_details (document_id, attribute_id, text, amount, currency) VALUES (?, ?, ?, ?, ?)`,
		c.doc, a.ID, c.text, c.amount, c.currency)
	return err
}

// removeDetail takes a copied text, date or amount off again, where it still
// reads as it was copied.
func removeDetail(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc int64, was moved) error {
	query := `DELETE FROM document_details WHERE document_id = ? AND attribute_id = ? AND text IS ? AND amount IS ? AND currency = ?`
	args := []any{doc, a.ID, was.Text, was.Amount, was.Currency}
	if a.Builtin == "note" {
		query, args = `UPDATE documents SET note = '' WHERE id = ? AND note = ?`, []any{doc, was.Text}
	}
	_, err := tx.ExecContext(ctx, query, args...)
	return err
}

// move is one row of attribute_moves.
type move struct {
	what       string
	doc, value int64
	was        moved
}

// unmerge takes back what the merge of from under batch added to the kept
// attribute, where it still stands.
func unmerge(ctx context.Context, tx *sql.Tx, from, to attributes.Attribute, batch string) ([]int64, error) {
	// How a detail was comes before its values. Merges of earlier releases have it
	// with each value instead.
	rows, err := tx.QueryContext(ctx, `SELECT what, COALESCE(document_id, 0), COALESCE(value_id, 0), COALESCE(was, '{}') FROM attribute_moves WHERE batch = ?
		ORDER BY document_id IS NULL, document_id, CASE what WHEN 'value' THEN value_id IS NOT NULL WHEN 'made' THEN 2 ELSE 1 END`, batch)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var docs []int64
	papers := map[int64][]move{}
	for rows.Next() {
		var m move
		var was string
		if err := rows.Scan(&m.what, &m.doc, &m.value, &was); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(was), &m.was); err != nil {
			return nil, err
		}
		if m.doc != 0 && papers[m.doc] == nil {
			docs = append(docs, m.doc)
		}
		papers[m.doc] = append(papers[m.doc], m)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for _, doc := range docs {
		if err := takeBack(ctx, tx, from, to, batch, papers[doc]); err != nil {
			return nil, fmt.Errorf("attrchange: undo the merge on document %d: %w", doc, err)
		}
	}
	for _, m := range papers[0] {
		switch m.what {
		case moveID:
			err = dropID(ctx, tx, to, m.value, m.was.Norm)
		case moveAlias:
			_, err = tx.ExecContext(ctx, `DELETE FROM attribute_aliases WHERE attribute_id = ? AND value_id = ? AND name = ? AND batch = ?`,
				to.ID, m.value, m.was.Name, batch)
		case moveMade:
			err = dropValue(ctx, tx, from, to, batch, m.value)
		}
		if err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM attribute_moves WHERE batch = ?`, batch); err != nil {
		return nil, err
	}
	return docs, nil
}

// takeBack undoes the merge under batch on the document of moves, whose first says
// how the detail was. A detail changed since stays as it is, and undoing the change
// then leads to what was there before the merge.
func takeBack(ctx context.Context, tx *sql.Tx, from, to attributes.Attribute, batch string, moves []move) error {
	doc, was := moves[0].doc, moves[0].was
	next, err := changeSince(ctx, tx, to, batch, doc, was.Last)
	if err != nil {
		return err
	}
	if moves[0].what == moveValue && moves[0].value == 0 {
		moves = moves[1:]
	}
	left := true // the detail held something without what the merge gave it
	switch {
	case next.id != 0 && len(moves) > 0:
		if left, err = forget(ctx, tx, to, next, moves); err != nil {
			return err
		}
	case next.id == 0:
		for _, m := range moves {
			if m.what == moveDetail {
				err = removeDetail(ctx, tx, to, doc, m.was)
			} else {
				err = unlink(ctx, tx, to, doc, m.value)
			}
			if err != nil {
				return err
			}
		}
		if err := tx.QueryRowContext(ctx, "SELECT ? IN ("+carriers(to)+")", doc).Scan(&left); err != nil { //nolint:gosec // conditions are fixed text
			return err
		}
	}
	if err := store.Unguess(ctx, tx, batch, doc, to.Key, was.Wrote, was.Before); err != nil {
		return err
	}
	// The merge marked only what was marked on the merged attribute, so any other
	// mark is from somebody confirming the value since, and speaks for what is left.
	merged, err := marked(ctx, tx, from, doc)
	if err != nil || was.Mark || left && !merged {
		return err
	}
	if next.id == 0 {
		return setMark(ctx, tx, to, doc, false)
	}
	_, err = tx.ExecContext(ctx, `UPDATE history SET was_set = 0 WHERE id = ?`, next.id)
	return err
}

// change is an entry of a document's history, and what the detail held before it.
type change struct {
	id  int64
	old sql.NullString
}

// changeSince is the first change made to a document's detail after the merge
// under batch that stands, the zero change for none. One from before a merge that
// only marked the detail counts too once it is undone. None is of a list change in
// Settings, which has to be undone before the merge.
func changeSince(ctx context.Context, tx *sql.Tx, a attributes.Attribute, batch string, doc int64, last *int64) (c change, err error) {
	err = tx.QueryRowContext(ctx, `SELECT id, old FROM history WHERE document_id = ?1 AND field = ?2
		AND (undone_at IS NULL AND id > COALESCE(?4, (SELECT MAX(id) FROM history WHERE batch = ?3 AND document_id = ?1)) OR undone_at IS NOT NULL AND id = ?4)
		ORDER BY id LIMIT 1`, doc, attributes.HistoryField(a.Key), batch, last).Scan(&c.id, &c.old)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return c, err
}

// forget takes the values a merge gave out of what the change next recalls of the
// detail before it, and reports whether that still holds anything.
func forget(ctx context.Context, tx *sql.Tx, a attributes.Attribute, next change, gave []move) (left bool, err error) {
	var old any // one value was there only where the merge gave it
	if a.Kind == attributes.Several && next.old.Valid {
		var list []json.RawMessage
		if err := json.Unmarshal([]byte(next.old.String), &list); err != nil {
			return false, err
		}
		list = slices.DeleteFunc(list, func(v json.RawMessage) bool {
			var r ref
			return json.Unmarshal(v, &r) == nil && slices.ContainsFunc(gave, func(m move) bool { return m.value == r.ID })
		})
		b, err := json.Marshal(list)
		if err != nil {
			return false, err
		}
		old, left = string(b), len(list) > 0
	}
	_, err = tx.ExecContext(ctx, `UPDATE history SET old = ? WHERE id = ?`, old, next.id)
	return left, err
}

// dropID takes an added ID off the account, unless a document filed since
// prints it.
func dropID(ctx context.Context, tx *sql.Tx, a attributes.Attribute, value int64, norm string) error {
	rows, err := tx.QueryContext(ctx, `SELECT printed FROM document_values WHERE attribute_id = ? AND value_id = ?`, a.ID, value)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var printed string
		if err := rows.Scan(&printed); err != nil {
			return err
		}
		if idmatch.Norm(printed) == norm {
			return nil
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM attribute_ids WHERE attribute_id = ? AND value_id = ? AND norm = ?`, a.ID, value, norm)
	return err
}

// dropValue removes a name or account the merge made, unless a document carries
// it or somebody has since named it or given it an ID or another name.
func dropValue(ctx context.Context, tx *sql.Tx, from, a attributes.Attribute, batch string, value int64) error {
	source := a.Source()
	var kept bool
	// A rename that was undone is nobody's wish for the value any more.
	err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+source.Links+" WHERE value_id = ?1)"+ //nolint:gosec // tables are fixed
		` OR EXISTS (SELECT 1 FROM value_changes WHERE kind = ?2 AND old_id = ?1 AND action = 'rename' AND undone_at IS NULL)
		OR EXISTS (SELECT 1 FROM attribute_aliases WHERE attribute_id = ?3 AND value_id = ?1 AND batch <> ?4)
		OR EXISTS (SELECT 1 FROM attribute_ids WHERE attribute_id = ?3 AND value_id = ?1 AND norm NOT IN (SELECT norm FROM attribute_ids WHERE attribute_id = ?5))`,
		value, a.Key, a.ID, batch, from.ID).Scan(&kept)
	if err != nil || kept {
		return err
	}
	table := "attribute_values"
	switch a.Builtin {
	case "sender":
		table = "senders"
	case "type":
		table = "types"
	case "person":
		table = "people"
	case "tag":
		table = "tags"
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE id = ?", value) //nolint:gosec // tables are fixed
	return err
}
