package store

// Sender, type, people, tags and note are attributes that keep their values
// where documents always had them. This file writes the values of all the
// others, and holds what every write asks of an attribute.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/money"
)

// The window of a date an attribute holds, which may lie far ahead, unlike the
// document's own date.
const firstDate, lastDate = "1900-01-01", "2199-12-31"

// added reports whether the values of a are in the tables of added attributes.
func added(a attributes.Attribute) bool {
	switch a.Builtin {
	case "sender", "type", "person", "tag", "note":
		return false
	}
	return true
}

// usable refuses a write to an attribute that is off or deleted: it would change
// or clear a value nobody sees.
func usable(a attributes.Attribute) error {
	switch {
	case a.DeletedAt != 0:
		return invalid("“%s” is deleted. Bring it back in Activity first.", a.Name)
	case !a.Enabled:
		return invalid("“%s” is off. Turn it on in Settings first.", a.Name)
	}
	return nil
}

func (e *editor) attrs() (attributes.Set, error) {
	if e.set == nil {
		set, err := attributes.Load(e.ctx, e.tx)
		if err != nil {
			return nil, err
		}
		e.set = set
	}
	return e.set, nil
}

// attr is the attribute a history field speaks of, if it speaks of one.
func (e *editor) attr(field string) (attributes.Attribute, bool, error) {
	set, err := e.attrs()
	if err != nil {
		return attributes.Attribute{}, false, err
	}
	a, ok := set.ByKey(attributes.KeyOfHistoryField(field))
	return a, ok, nil
}

// builtin is one of the five, which every database has.
func (e *editor) builtin(field string) (attributes.Attribute, error) {
	a, ok, err := e.attr(field)
	if err == nil && !ok {
		err = fmt.Errorf("store: no attribute %q", field)
	}
	return a, err
}

// listOf is the list field of an attribute that holds several names.
func listOf(a attributes.Attribute) ListField {
	field := attributes.HistoryField(a.Key)
	if l, ok := ListFields[field]; ok {
		return l
	}
	src := a.Source()
	return ListField{Field: field, Table: src.Values, Join: src.Links, Column: "value_id", Many: a.Name, added: a.ID}
}

// listField is the list a history field speaks of, if it speaks of one.
func (e *editor) listField(field string) (ListField, bool, error) {
	if l, ok := ListFields[field]; ok {
		return l, true, nil
	}
	a, ok, err := e.attr(field)
	if err != nil || !ok || a.Kind != attributes.Several {
		return ListField{}, false, err
	}
	return listOf(a), true, nil
}

// named is every attribute r writes to, by key.
func named(r api.PatchRequest) []string {
	var keys []string
	for key, is := range map[string]bool{
		"sender": r.Sender != nil,
		"type":   r.Type != nil,
		"person": r.People != nil || len(r.AddPeople) > 0 || len(r.RemovePeople) > 0,
		"tag":    len(r.AddTags) > 0 || len(r.RemoveTags) > 0,
		"note":   r.Note != nil,
	} {
		if is {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// Hears reports whether p is told of a: with Settings always, else when a
// applies in a collection p sees or in that of a document p sees, or has a value
// on a document p sees.
func Hears(ctx context.Context, q db.Queryer, p authz.Principal, a attributes.Attribute) (bool, error) {
	sees := func(c int64) bool { return p.AllCollections || slices.Contains(p.Collections, c) }
	if p.Admin() || a.Everywhere && (p.AllCollections || len(p.Collections) > 0) || slices.ContainsFunc(a.Collections, sees) {
		return true, nil
	}
	query, args := heardByDocument(p, a)
	var heard bool
	err := q.QueryRowContext(ctx, query, args...).Scan(&heard)
	return heard, err
}

// heardByDocument is the query for what Hears finds on the documents p sees.
func heardByDocument(p authz.Principal, a attributes.Attribute) (string, []any) {
	vis, args := authz.Visible(p, "d", authz.Live)
	// Of a collection p does not see, only p's own documents are in sight. Left
	// to choose, SQLite reads every live document for them.
	applies := "SELECT 1 FROM documents d INDEXED BY documents_owner WHERE " + vis + " AND d.owner_id = ?"
	all := append(slices.Clone(args), p.UserID)
	if !a.Everywhere {
		applies += " AND d.collection_id IN (SELECT collection_id FROM attribute_collections WHERE attribute_id = ?)"
		all = append(all, a.ID)
	}
	return "SELECT EXISTS (" + applies + ") OR EXISTS (SELECT 1 FROM documents d WHERE " + vis + " AND d.id IN (" + carriers(a) + "))", append(all, args...)
}

// carriers selects the id of every document that holds a value of a.
func carriers(a attributes.Attribute) string {
	if links := a.Source().Links; links != "" {
		return "SELECT document_id FROM " + links
	}
	if a.Builtin == "note" {
		return "SELECT id FROM documents WHERE note <> ''"
	}
	return fmt.Sprintf("SELECT document_id FROM document_details WHERE attribute_id = %d", a.ID)
}

// HearsKey reports whether a key or name of a that p sends is answered as that
// of an attribute. One that applies everywhere is no secret, so it costs no query.
func HearsKey(ctx context.Context, q db.Queryer, p authz.Principal, a attributes.Attribute) (bool, error) {
	if a.Everywhere {
		return true, nil
	}
	return Hears(ctx, q, p, a)
}

// hears is HearsKey of the editor's principal, asked once, not for each document.
func (e *editor) hears(a attributes.Attribute) (bool, error) {
	if heard, ok := e.heard[a.ID]; ok {
		return heard, nil
	}
	heard, err := HearsKey(e.ctx, e.tx, e.p, a)
	if err != nil {
		return false, err
	}
	if e.heard == nil {
		e.heard = map[int64]bool{}
	}
	e.heard[a.ID] = heard
	return heard, nil
}

// usableKey is the attribute of a key that may be written. One the principal
// does not hear of is answered like a key that does not exist.
func (e *editor) usableKey(key string) (attributes.Attribute, error) {
	set, err := e.attrs()
	if err != nil {
		return attributes.Attribute{}, err
	}
	a, ok := set.ByKey(key)
	if ok {
		if ok, err = e.hears(a); err != nil {
			return a, err
		}
	}
	if !ok {
		return a, invalid("unknown attribute")
	}
	return a, usable(a)
}

// usableKeys refuses the whole request when one of the keys cannot be written.
func (e *editor) usableKeys(keys []string) error {
	for _, key := range keys {
		if _, err := e.usableKey(key); err != nil {
			return err
		}
	}
	return nil
}

// usablePatch is usableKeys of everything r writes to.
func (e *editor) usablePatch(r api.PatchRequest) error {
	byKey := slices.Sorted(maps.Keys(r.Attributes))
	if err := e.usableKeys(append(named(r), byKey...)); err != nil {
		return err
	}
	for _, key := range byKey {
		if a, _ := e.set.ByKey(key); !added(a) {
			return invalid("%s has a field of its own", a.Name)
		}
	}
	return nil
}

// hand marks or unmarks an added attribute of a document as set by a person.
func (e *editor) hand(doc, attribute int64, set bool) error {
	q := "INSERT OR IGNORE INTO document_by_hand (document_id, attribute_id) VALUES (?, ?)"
	if !set {
		q = "DELETE FROM document_by_hand WHERE document_id = ? AND attribute_id = ?"
	}
	_, err := e.tx.ExecContext(e.ctx, q, doc, attribute)
	return err
}

// amountRef is how history holds an amount, in thousandths.
type amountRef struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// accountRef is how history holds an account. Joined are the IDs put on it by
// the change on this side of the entry, so that undoing that takes them off, and
// Made says that the change made the account.
type accountRef struct {
	nameRef
	Joined []string `json:"joined,omitempty"`
	Made   bool     `json:"made,omitempty"`
}

func marshal(v any) sql.NullString {
	b, _ := json.Marshal(v)
	return sql.NullString{String: string(b), Valid: true}
}

// jsonArg is a history value as it is stored, nil for none.
func jsonArg(v sql.NullString) any {
	if !v.Valid {
		return nil
	}
	return v.String
}

// state is what a document holds for an added attribute, as history records it.
func (e *editor) state(doc int64, a attributes.Attribute) (sql.NullString, error) {
	var none sql.NullString
	switch a.Kind {
	case attributes.One, attributes.Several:
		list, err := e.list(listOf(a), doc)
		switch {
		case err != nil || len(list) == 0:
			return none, err
		case a.Kind == attributes.One:
			return marshal(list[0]), nil
		}
		return marshal(list), nil
	case attributes.ID:
		ref, err := e.account(doc, a)
		if err != nil || ref.ID == 0 {
			return none, err
		}
		byHand, err := e.marked(doc, a.Key)
		if byHand {
			return unprinted(marshal(ref)), err
		}
		return marshal(ref), err
	}
	var text sql.NullString
	var amount sql.NullInt64
	var currency string
	err := e.tx.QueryRowContext(e.ctx, "SELECT text, amount, currency FROM document_details WHERE document_id = ? AND attribute_id = ?", doc, a.ID).
		Scan(&text, &amount, &currency)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return none, nil
	case err != nil:
		return none, err
	case a.Kind == attributes.Amount:
		return marshal(amountRef{amount.Int64, currency}), nil
	}
	return marshal(text.String), nil
}

// account is the account the document has, the zero ref for none. Its name is
// the ID given on this document, "" where none was, never another of the
// account's: that one may be printed only on documents the reader may not see.
func (e *editor) account(doc int64, a attributes.Attribute) (nameRef, error) {
	var r nameRef
	err := e.tx.QueryRowContext(e.ctx, `SELECT value_id, printed FROM document_values
		WHERE document_id = ? AND attribute_id = ?`, doc, a.ID).Scan(&r.ID, &r.Printed)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil || r.Printed == "" {
		return r, err
	}
	r.Name, err = e.shownID(a, r.Printed)
	return r, err
}

// unprinted is an account as history holds it for an ID a person gave, which
// was not read anywhere.
func unprinted(v sql.NullString) sql.NullString {
	var r accountRef
	if !v.Valid || json.Unmarshal([]byte(v.String), &r) != nil {
		return v
	}
	r.Printed = ""
	return marshal(r)
}

// shownID is how the ID is written where it is shown.
func (e *editor) shownID(a attributes.Attribute, id string) (string, error) {
	shown := id
	err := e.tx.QueryRowContext(e.ctx, "SELECT shown FROM attribute_ids WHERE attribute_id = ? AND norm = ?", a.ID, idmatch.Norm(id)).Scan(&shown)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return shown, err
}

// setOne gives the document this value of a one-name or ID attribute, 0 for none.
func (e *editor) setOne(doc int64, a attributes.Attribute, value int64, printed string) error {
	if _, err := e.tx.ExecContext(e.ctx, "DELETE FROM document_values WHERE document_id = ? AND attribute_id = ?", doc, a.ID); err != nil {
		return err
	}
	if value == 0 {
		return nil
	}
	_, err := e.tx.ExecContext(e.ctx, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (?, ?, ?, 1, ?)",
		doc, a.ID, value, printed)
	return err
}

// setDetail gives the document a text, date or amount, or with v nil none.
func (e *editor) setDetail(doc int64, a attributes.Attribute, v any) error {
	if _, err := e.tx.ExecContext(e.ctx, "DELETE FROM document_details WHERE document_id = ? AND attribute_id = ?", doc, a.ID); err != nil {
		return err
	}
	var text, amount any
	currency := ""
	switch v := v.(type) {
	case nil:
		return nil
	case string:
		text = v
	case amountRef:
		amount, currency = v.Amount, v.Currency
	}
	_, err := e.tx.ExecContext(e.ctx, "INSERT INTO document_details (document_id, attribute_id, text, amount, currency) VALUES (?, ?, ?, ?, ?)",
		doc, a.ID, text, amount, currency)
	return err
}

// form is the one member a change has set, "" when it has none or several.
func form(c api.AttributeChange) string {
	var set []string
	for name, is := range map[string]bool{
		"ref": c.Ref != nil, "add": len(c.Add) > 0 || len(c.Remove) > 0, "refs": c.Refs != nil, "text": c.Text != nil,
		"date": c.Date != nil, "amount": c.Amount != nil, "id": c.ID != nil, "ids": len(c.IDs) > 0, "clear": c.Clear,
	} {
		if is {
			set = append(set, name)
		}
	}
	if len(set) != 1 {
		return ""
	}
	return set[0]
}

var forms = map[attributes.Kind][]string{
	attributes.One:     {"ref", "clear"},
	attributes.Several: {"add", "refs", "clear"},
	attributes.ID:      {"id", "ids", "clear"},
	attributes.Text:    {"text", "clear"},
	attributes.Date:    {"date", "clear"},
	attributes.Amount:  {"amount", "clear"},
}

// CheckChange refuses a change that no document could take, before any is read.
func CheckChange(a attributes.Attribute, c api.AttributeChange) error {
	if !slices.Contains(forms[a.Kind], form(c)) {
		return invalid("bad change of %s", a.Name)
	}
	var err error
	switch {
	case c.Text != nil:
		_, err = textValue(a, *c.Text)
	case c.Date != nil:
		_, err = dateValue(*c.Date)
	case c.Amount != nil && strings.TrimSpace(c.Amount.Figure) != "":
		_, _, err = readAmount(c.Amount.Figure, c.Amount.Currency)
	}
	// A blank ID empties the account of one document, too easily to do that to many.
	if c.ID != nil && strings.TrimSpace(*c.ID) == "" {
		err = invalid("bad ID")
	}
	for _, raw := range idsOfChange(c) {
		if _, _, bad := cleanID(raw); bad != nil {
			err = bad
		}
	}
	return err
}

// clears reports whether c leaves a document with nothing for the attribute.
func clears(c api.AttributeChange) bool {
	blank := func(s *string) bool { return s != nil && strings.TrimSpace(*s) == "" }
	return c.Clear || blank(c.Text) || blank(c.Date) || c.Amount != nil && strings.TrimSpace(c.Amount.Figure) == ""
}

// idsOfChange is the account IDs c gives.
func idsOfChange(c api.AttributeChange) []string {
	if c.ID != nil && strings.TrimSpace(*c.ID) != "" {
		return []string{*c.ID}
	}
	return c.IDs
}

// cleanID is the ID as it is kept and as it is matched.
func cleanID(raw string) (id, norm string, err error) {
	id, cut := cleantext.Cut(raw, maxNameRunes)
	if norm = idmatch.Norm(id); cut || norm == "" {
		return "", "", invalid("bad ID")
	}
	return id, norm, nil
}

// textValue is what a text attribute keeps of s, nil for nothing.
func textValue(a attributes.Attribute, s string) (any, error) {
	s = strings.TrimSpace(s)
	switch {
	case utf8.RuneCountInString(s) > maxNoteRunes:
		return nil, invalid("bad %s", a.Name)
	case s == "":
		return nil, nil
	}
	return s, nil
}

// dateValue is textValue of a date attribute.
func dateValue(s string) (any, error) {
	if s = strings.TrimSpace(s); s == "" {
		return nil, nil
	}
	if _, err := time.Parse(time.DateOnly, s); err != nil || s < firstDate || s > lastDate {
		return nil, invalid("bad date: use a day from 1900 to 2199")
	}
	return s, nil
}

func readAmount(figure, currency string) (int64, string, error) {
	thousandths, code, err := money.Parse(figure, currency)
	if err != nil {
		return 0, "", invalid("Archive cannot read that amount")
	}
	return thousandths, code, nil
}

// usedCurrency is the currency the document's amount of a has, 0 for no document,
// else the one most used on amounts of a, else on any amount, "" where none has
// one. Only what the writer sees has a say, or it would tell of the rest.
func (e *editor) usedCurrency(a attributes.Attribute, doc int64) (code string, err error) {
	scope, args := authz.Visible(e.p, "d", authz.Live)
	err = e.tx.QueryRowContext(e.ctx, `SELECT v.currency FROM document_details v
		JOIN documents d ON d.id = v.document_id JOIN attributes x ON x.id = v.attribute_id
		WHERE v.currency <> '' AND x.enabled = 1 AND x.deleted_at IS NULL AND `+scope+`
		GROUP BY v.currency ORDER BY MAX(v.document_id = ? AND v.attribute_id = ?) DESC, SUM(v.attribute_id = ?) DESC, COUNT(*) DESC, v.currency LIMIT 1`, //nolint:gosec // the condition is authz's
		append(args, doc, a.ID, a.ID)...).Scan(&code)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return code, err
}

// sharedCurrency is the currency one amount has on all of docs: the one those
// that have an amount agree on, else, where none has one, the one most used on
// amounts. Where they differ there is none, and it is refused. A document
// the caller may not see has no say.
func (e *editor) sharedCurrency(a attributes.Attribute, docs []int64) (string, error) {
	list, err := json.Marshal(docs)
	if err != nil {
		return "", err
	}
	vis, args := authz.Visible(e.p, "d", authz.Live)
	var code string
	var n int
	err = e.tx.QueryRowContext(e.ctx, //nolint:gosec // vis is built by authz.Visible and binds its values
		`SELECT COUNT(DISTINCT x.currency), COALESCE(MIN(x.currency), '') FROM document_details x JOIN documents d ON d.id = x.document_id
		WHERE x.attribute_id = ? AND x.currency <> '' AND d.id IN (SELECT value FROM json_each(?)) AND `+vis,
		append([]any{a.ID, string(list)}, args...)...).Scan(&n, &code)
	switch {
	case err != nil || n == 1:
		return code, err
	case n > 1:
		return "", ErrCurrencies
	}
	return e.usedCurrency(a, 0)
}

// change writes one added attribute of a document and reports whether that
// altered anything, and whether the document now holds something for it. With
// answered, leaving it as it was still marks it: the person said so.
func (e *editor) change(d *docState, a attributes.Attribute, c api.AttributeChange, answered bool) (changed, holds bool, err error) {
	if !slices.Contains(forms[a.Kind], form(c)) {
		return false, false, invalid("bad change of %s", a.Name)
	}
	before, err := e.state(d.id, a)
	if err != nil {
		return false, false, err
	}
	var put accountRef
	switch a.Kind {
	case attributes.One:
		err = e.changeOne(d, a, c)
	case attributes.Several:
		err = e.changeSeveral(d, a, c)
	case attributes.ID:
		put, err = e.changeAccount(d, a, c)
	case attributes.Text:
		err = e.changeText(d, a, c)
	case attributes.Date:
		err = e.changeDate(d, a, c)
	case attributes.Amount:
		err = e.changeAmount(d, a, c)
	}
	if err != nil {
		return false, false, err
	}
	after, err := e.state(d.id, a)
	if err != nil {
		return false, false, err
	}
	if before == after && len(put.Joined) == 0 {
		if !answered {
			// Taking off what is not there says nothing about what is.
			if len(c.Add) == 0 && len(c.Remove) > 0 {
				return false, after.Valid, nil
			}
			return false, after.Valid, e.answer(d, a.Key)
		}
		was, err := e.marked(d.id, a.Key)
		if err != nil || was {
			return false, after.Valid, err
		}
		e.kept = append(e.kept, a.ID)
		return false, after.Valid, e.hand(d.id, a.ID, true)
	}
	entry := after
	if len(put.Joined) > 0 || put.Made {
		if put.nameRef, err = e.account(d.id, a); err != nil {
			return false, false, err
		}
		entry = marshal(put)
	}
	if a.Kind == attributes.ID {
		entry = unprinted(entry)
	}
	// Logged before marking, so that the entry keeps the mark as it was.
	if err := e.log(d.id, a.Key, jsonArg(before), jsonArg(entry)); err != nil {
		return false, false, err
	}
	return true, after.Valid, e.hand(d.id, a.ID, true)
}

func (e *editor) changeOne(d *docState, a attributes.Attribute, c api.AttributeChange) error {
	var v nameRef
	if c.Ref != nil && (c.Ref.ID != 0 || strings.TrimSpace(c.Ref.Name) != "") {
		var err error
		if v, err = e.resolve(a, *c.Ref); err != nil {
			return err
		}
	}
	return e.setOne(d.id, a, v.ID, "")
}

func (e *editor) changeSeveral(d *docState, a attributes.Attribute, c api.AttributeChange) error {
	l := listOf(a)
	before, err := e.list(l, d.id)
	if err != nil {
		return err
	}
	after := slices.DeleteFunc(slices.Clone(before), func(v nameRef) bool {
		return c.Clear || c.Refs != nil || slices.Contains(c.Remove, v.ID)
	})
	for _, in := range append(c.Add, c.Refs...) {
		v, err := e.resolve(a, in)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(after, func(x nameRef) bool { return x.ID == v.ID }) {
			after = append(after, v)
		}
	}
	if sameValues(after, before) {
		return nil
	}
	return e.setList(d, l, after)
}

// changeAccount puts the document on the account that has the ID or IDs, making
// one when none has, and returns what join did.
func (e *editor) changeAccount(d *docState, a attributes.Attribute, c api.AttributeChange) (accountRef, error) {
	var none accountRef
	ids := idsOfChange(c)
	if len(ids) == 0 {
		return none, e.setOne(d.id, a, 0, "")
	}
	to, err := e.join(a, ids)
	if err != nil {
		return none, err
	}
	cur, err := e.account(d.id, a)
	if err != nil {
		return none, err
	}
	if cur.ID == to.ID && slices.ContainsFunc(ids, func(id string) bool { return idmatch.Norm(id) == idmatch.Norm(cur.Name) }) {
		return to, nil
	}
	// Kept with the document, so that it never shows an ID from elsewhere.
	given, err := e.shownID(a, ids[0])
	if err != nil {
		return none, err
	}
	return to, e.setOne(d.id, a, to.ID, given)
}

// owner is the account that has the ID, 0 for none.
func (e *editor) owner(a attributes.Attribute, id string) (value int64, err error) {
	err = e.tx.QueryRowContext(e.ctx, "SELECT value_id FROM attribute_ids WHERE attribute_id = ? AND norm = ?", a.ID, idmatch.Norm(id)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return value, err
}

// join is the one account for all of the IDs, whether it had to be made, and
// those it did not have yet beside the one it is named by.
func (e *editor) join(a attributes.Attribute, ids []string) (accountRef, error) {
	var shown, fresh []string
	var none, out accountRef
	seen := map[string]bool{}
	for _, raw := range ids {
		id, norm, err := cleanID(raw)
		if err != nil {
			return none, err
		}
		if seen[norm] {
			continue
		}
		seen[norm] = true
		shown = append(shown, id)
		owner, err := e.owner(a, id)
		switch {
		case err != nil:
			return none, err
		case owner == 0:
			fresh = append(fresh, id)
		case out.ID != 0 && owner != out.ID:
			return none, invalid("those IDs belong to different accounts")
		default:
			out.ID = owner
		}
	}
	if out.ID == 0 {
		_, err := attributes.Find(e.ctx, e.tx, a, shown[0])
		if out.Made = errors.Is(err, sql.ErrNoRows); err != nil && !out.Made {
			return none, err
		}
		if out.ID, err = attributes.Upsert(e.ctx, e.tx, a, shown[0]); err != nil {
			return none, err
		}
	}
	name, err := e.refFor(a.Source().Values, sql.NullInt64{Int64: out.ID, Valid: true})
	if err != nil {
		return none, err
	}
	for _, id := range fresh {
		if err := e.addID(a, out.ID, id); err != nil {
			return none, err
		}
		if idmatch.Norm(id) != idmatch.Norm(name.Name) {
			out.Joined = append(out.Joined, id)
		}
	}
	return out, nil
}

func (e *editor) addID(a attributes.Attribute, value int64, id string) error {
	_, err := e.tx.ExecContext(e.ctx, "INSERT OR IGNORE INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, ?, ?)",
		a.ID, idmatch.Norm(id), value, id)
	return err
}

// unjoin takes off their account the IDs that the change of the entry hid put
// there, keeping one that a document prints or a person typed in Settings or gave
// on another document, the one the account is named by, its last, and all while
// the change holds elsewhere.
// left is the account the document of the entry has just left.
func (e *editor) unjoin(a attributes.Attribute, hid, left int64) error {
	ids, err := e.letGo(hid)
	if err != nil {
		return err
	}
	for _, id := range ids {
		key := idKey{a.ID, idmatch.Norm(id)}
		if account, ok := e.stays[key]; ok && account != left {
			continue
		}
		delete(e.stays, key)
		value, err := e.owner(a, id)
		if err != nil {
			return err
		}
		if value == 0 {
			continue
		}
		var name string
		var held int
		var byHand bool
		if err := e.tx.QueryRowContext(e.ctx, `SELECT v.name, i.by_hand, (SELECT COUNT(*) FROM attribute_ids o WHERE o.attribute_id = v.attribute_id AND o.value_id = v.id)
			FROM attribute_values v JOIN attribute_ids i ON i.attribute_id = v.attribute_id AND i.norm = ? WHERE v.id = ?`,
			idmatch.Norm(id), value).Scan(&name, &byHand, &held); err != nil {
			return err
		}
		if held <= 1 || byHand || idmatch.Norm(name) == idmatch.Norm(id) {
			continue
		}
		if shared, err := e.shared(a, hid, value); err != nil {
			return err
		} else if shared {
			if e.stays != nil {
				e.stays[key] = value
			}
			continue
		}
		printed, err := e.printedOn(a, value)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(printed, func(p string) bool { return idmatch.Norm(p) == idmatch.Norm(id) }) {
			continue
		}
		if given, err := e.given(hid, value, id); err != nil {
			return err
		} else if given {
			continue
		}
		if _, err := e.tx.ExecContext(e.ctx, "DELETE FROM attribute_ids WHERE attribute_id = ? AND norm = ?", a.ID, idmatch.Norm(id)); err != nil {
			return err
		}
	}
	return nil
}

// dropMade deletes an account that a change since undone made, or its undo, and
// that is nothing but the ID it was made for: no document carries it, trashed
// and hidden ones counted, nobody named it, and no other undo leads back to it.
// Left behind, it would keep its ID from joining another account.
func (e *editor) dropMade(a attributes.Attribute, account int64) error {
	// How history begins a reference to it.
	key := fmt.Sprintf(`"id":%d,`, account)
	_, err := e.tx.ExecContext(e.ctx, `DELETE FROM attribute_values WHERE id = ?1 AND attribute_id = ?2 AND own_name = ''
		AND (SELECT COUNT(*) FROM attribute_ids WHERE attribute_id = ?2 AND value_id = ?1) = 1
		AND EXISTS (SELECT 1 FROM attribute_ids i WHERE i.attribute_id = ?2 AND i.value_id = ?1 AND i.shown = attribute_values.name AND i.by_hand = 0)
		AND NOT EXISTS (SELECT 1 FROM attribute_aliases WHERE attribute_id = ?2 AND value_id = ?1)
		AND NOT EXISTS (SELECT 1 FROM document_values WHERE attribute_id = ?2 AND value_id = ?1)
		AND NOT EXISTS (SELECT 1 FROM value_changes WHERE kind = ?3 AND ?1 IN (old_id, new_id))
		AND NOT EXISTS (SELECT 1 FROM attribute_moves WHERE value_id = ?1)
		AND NOT EXISTS (SELECT 1 FROM history WHERE field = ?3 AND undone_at IS NULL AND (instr(old, ?4) > 0 OR instr(new, ?4) > 0))
		AND EXISTS (SELECT 1 FROM history WHERE field = ?3 AND undone_at IS NOT NULL
			AND (instr(new, ?4) > 0 AND instr(new, '"made":true') > 0 AND new ->> 'name' = attribute_values.name
				OR instr(old, ?4) > 0 AND instr(old, '"made":true') > 0 AND old ->> 'name' = attribute_values.name))`,
		account, a.ID, a.Key, key)
	return err
}

// printedOn is the account's IDs as its documents print them.
func (e *editor) printedOn(a attributes.Attribute, value int64) ([]string, error) {
	rows, err := e.tx.QueryContext(e.ctx, "SELECT DISTINCT printed FROM document_values WHERE attribute_id = ? AND value_id = ? AND printed <> ''", a.ID, value)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (e *editor) changeText(d *docState, a attributes.Attribute, c api.AttributeChange) error {
	var v any
	if c.Text != nil {
		var err error
		if v, err = textValue(a, *c.Text); err != nil {
			return err
		}
	}
	return e.setDetail(d.id, a, v)
}

func (e *editor) changeDate(d *docState, a attributes.Attribute, c api.AttributeChange) error {
	var v any
	if c.Date != nil {
		var err error
		if v, err = dateValue(*c.Date); err != nil {
			return err
		}
	}
	return e.setDetail(d.id, a, v)
}

func (e *editor) changeAmount(d *docState, a attributes.Attribute, c api.AttributeChange) error {
	if c.Amount == nil || strings.TrimSpace(c.Amount.Figure) == "" {
		return e.setDetail(d.id, a, nil)
	}
	thousandths, code, err := readAmount(c.Amount.Figure, c.Amount.Currency)
	if err != nil {
		return err
	}
	if code == "" {
		if code, err = e.usedCurrency(a, d.id); err != nil {
			return err
		}
		// Three digits after the mark are decimals in some currencies.
		if code != "" {
			if thousandths, _, err = readAmount(c.Amount.Figure, code); err != nil {
				return err
			}
		}
	}
	return e.setDetail(d.id, a, amountRef{thousandths, code})
}

// restoreAdded puts the old value of a history entry of an added attribute back.
func (e *editor) restoreAdded(d *docState, a attributes.Attribute, old sql.NullString) error {
	bad := func(into any) error {
		if json.Unmarshal([]byte(old.String), into) != nil {
			return invalid("bad history entry")
		}
		return nil
	}
	var err error
	switch a.Kind {
	case attributes.One, attributes.ID:
		var t accountRef
		if old.Valid {
			if err := bad(&t); err != nil {
				return err
			}
			err = e.restoreOne(d, a, t)
		} else {
			err = e.setOne(d.id, a, 0, "")
		}
	case attributes.Several:
		var list []nameRef
		if old.Valid {
			if err := bad(&list); err != nil {
				return err
			}
		}
		err = e.restoreList(d, a, listOf(a), list)
	case attributes.Amount:
		var v amountRef
		if !old.Valid {
			err = e.setDetail(d.id, a, nil)
		} else if err = bad(&v); err == nil {
			err = e.setDetail(d.id, a, v)
		}
	default:
		var v string
		if !old.Valid {
			err = e.setDetail(d.id, a, nil)
		} else if err = bad(&v); err == nil {
			err = e.setDetail(d.id, a, v)
		}
	}
	if err != nil {
		return err
	}
	return e.hand(d.id, a.ID, true)
}

func (e *editor) restoreOne(d *docState, a attributes.Attribute, t accountRef) error {
	// The ID leads to the account that has it now, through any merge since.
	if a.Kind == attributes.ID {
		if t.Name == "" {
			to, err := e.follow(a, t.nameRef)
			if err != nil {
				return err
			}
			if _, err := e.refFor(a.Source().Values, sql.NullInt64{Int64: to.ID, Valid: true}); errors.Is(err, sql.ErrNoRows) {
				return invalid("that account is gone, so this change cannot be undone")
			} else if err != nil {
				return err
			}
			return e.setOne(d.id, a, to.ID, "")
		}
		cur, err := e.account(d.id, a)
		if err != nil {
			return err
		}
		owner, err := e.owner(a, t.Name)
		if err != nil {
			return err
		}
		// A merged account's IDs stay on the one kept, which one document cannot
		// leave by itself. With the merge undone since, it is on the right one already.
		if cur.ID != 0 && owner == cur.ID && t.ID != cur.ID {
			_, err := e.refFor(a.Source().Values, sql.NullInt64{Int64: t.ID, Valid: true})
			if errors.Is(err, sql.ErrNoRows) {
				return invalid("That ID now belongs to another account. Undo the merge in Activity instead.")
			}
			if err != nil {
				return err
			}
		}
		if owner == 0 {
			if err := e.giveBack(a, t); err != nil {
				return err
			}
		}
		to, err := e.join(a, []string{t.Name})
		if err != nil {
			return err
		}
		for _, id := range t.Joined {
			if err := e.addID(a, to.ID, id); err != nil {
				return err
			}
		}
		if to.Made {
			t.ID, t.Made = to.ID, true
			e.made = marshal(t)
		}
		return e.setOne(d.id, a, to.ID, cmp.Or(t.Printed, t.Name))
	}
	to, err := e.follow(a, t.nameRef)
	if err != nil {
		return err
	}
	cur, err := e.state(d.id, a)
	if err != nil {
		return err
	}
	var is nameRef
	// Following must not leave the document as it already is.
	if json.Unmarshal([]byte(cur.String), &is) == nil && is.ID == to.ID {
		to = t.nameRef
	}
	r, err := e.again(a, to)
	if err != nil {
		return err
	}
	return e.setOne(d.id, a, r.ID, "")
}

// giveBack puts an ID that undoing took off its account back on it, while that
// is there. One a person removed was never added by a change since undone.
func (e *editor) giveBack(a attributes.Attribute, t accountRef) error {
	var taught bool
	err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history h, json_each(h.new, '$.joined') j
		WHERE h.field = ? AND h.undone_at IS NOT NULL AND h.new ->> 'id' = ? AND j.value = ?)`, a.Key, t.ID, t.Name).Scan(&taught)
	if err != nil || !taught {
		return err
	}
	was, err := e.follow(a, t.nameRef)
	if err != nil {
		return err
	}
	if _, err := e.refFor(a.Source().Values, sql.NullInt64{Int64: was.ID, Valid: true}); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	return e.addID(a, was.ID, t.Name)
}

// restoreList gives the document the recorded values again, following renames
// and merges.
func (e *editor) restoreList(d *docState, a attributes.Attribute, l ListField, list []nameRef) error {
	list, err := e.followList(a, l, d.id, list)
	if err != nil {
		return err
	}
	out := make([]nameRef, 0, len(list))
	for _, t := range list {
		r, err := e.again(a, t)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(out, func(x nameRef) bool { return x.ID == r.ID }) {
			out = append(out, r)
		}
	}
	return e.setList(d, l, out)
}

// letGo is the IDs that the batch of the entry hid added, which only one of its
// entries may name, and the ID this document prints that another added to the
// account and, undone since, left there because this one printed it.
func (e *editor) letGo(hid int64) ([]string, error) {
	rows, err := e.tx.QueryContext(e.ctx, `SELECT o.new, 0, '' FROM history h
		JOIN history o ON o.id = h.id OR o.batch = h.batch AND o.field = h.field
		WHERE h.id = ? AND instr(o.new, '"joined":') > 0
		UNION ALL SELECT o.new, 1, COALESCE(h.new ->> 'printed', '') FROM history h
		JOIN history o ON o.field = h.field AND o.id <> h.id AND o.undone_at IS NOT NULL AND o.new ->> 'id' = h.new ->> 'id'
		WHERE h.id = ? AND instr(o.new, '"joined":') > 0`, hid, hid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var new sql.NullString
		var printed string
		var earlier bool
		if err := rows.Scan(&new, &earlier, &printed); err != nil {
			return nil, err
		}
		ids := joinedOf(new)
		if earlier {
			ids = slices.DeleteFunc(ids, func(id string) bool { return idmatch.Norm(id) != idmatch.Norm(printed) })
		}
		out = append(out, ids...)
	}
	return out, rows.Err()
}

// shared reports whether another document of hid's batch is on the account by
// that change: its entry stands, or Claude undid it and that was undone in turn.
func (e *editor) shared(a attributes.Attribute, hid, account int64) (yes bool, err error) {
	err = e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history h
		JOIN history o ON o.batch = h.batch AND o.field = h.field AND o.id <> h.id
		JOIN document_values v ON v.document_id = o.document_id AND v.attribute_id = ? AND v.value_id = ?
		WHERE h.id = ? AND `+stands+`)`, a.ID, account, hid).Scan(&yes)
	return yes, err
}

// stands is a condition true of a history entry o that is in force: not undone,
// or undone by Claude, and that undone in turn.
const stands = `(o.undone_at IS NULL OR EXISTS (SELECT 1 FROM history c WHERE c.document_id = o.document_id AND c.field = o.field
	AND c.id > o.id AND c.at = o.undone_at AND c.via_claude = 1 AND c.undone_at IS NOT NULL))`

// given reports whether a person's answer on another document, which stands, put
// the ID on the account. One of hid's own batch does not count: shared has it.
func (e *editor) given(hid, account int64, id string) (bool, error) {
	rows, err := e.tx.QueryContext(e.ctx, `SELECT o.new FROM history h JOIN history o ON o.field = h.field AND o.id <> h.id
		WHERE h.id = ? AND (o.user_id IS NOT NULL OR o.via_claude = 1) AND (h.batch IS NULL OR o.batch IS NOT h.batch)
		AND instr(o.new, '"joined":') > 0 AND o.new ->> 'id' IN (?, h.new ->> 'id') AND `+stands, hid, account)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	yes := false
	for rows.Next() {
		var new sql.NullString
		if err := rows.Scan(&new); err != nil {
			return false, err
		}
		yes = yes || slices.ContainsFunc(joinedOf(new), func(x string) bool { return idmatch.Norm(x) == idmatch.Norm(id) })
	}
	return yes, rows.Err()
}

// joinedOf is the IDs one side of an account's history entry says were added.
func joinedOf(v sql.NullString) []string { return accountOf(v).Joined }

// accountOf is the account one side of a history entry holds.
func accountOf(v sql.NullString) (t accountRef) {
	_ = json.Unmarshal([]byte(v.String), &t)
	return t
}

// withJoined is the recorded account v carrying these as the IDs added.
func withJoined(v any, ids []string) any {
	s, ok := v.(string)
	var t accountRef
	if !ok || len(ids) == 0 || json.Unmarshal([]byte(s), &t) != nil {
		return v
	}
	t.Joined = ids
	return marshal(t).String
}

// shownValues are the texts a person may have been shown for an added attribute
// of the document, "" alone for none.
func (e *editor) shownValues(doc int64, a attributes.Attribute) ([]string, error) {
	held, err := e.state(doc, a)
	if err != nil || !held.Valid {
		return []string{""}, err
	}
	raw := []byte(held.String)
	switch a.Kind {
	case attributes.One:
		var v nameRef
		err = json.Unmarshal(raw, &v)
		return []string{v.Name}, err
	case attributes.Several:
		var list []nameRef
		err = json.Unmarshal(raw, &list)
		names := make([]string, len(list))
		for i, v := range list {
			names[i] = v.Name
		}
		return []string{strings.Join(names, ", ")}, err
	case attributes.ID:
		var v nameRef
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		if v.Name == "" {
			return []string{""}, nil
		}
		ids, err := e.ids(a, v.ID)
		// Printed is empty for an ID typed by hand, and "" means "I saw none".
		return slices.DeleteFunc(append(ids, v.Name, v.Printed), func(s string) bool { return s == "" }), err
	case attributes.Amount:
		var v amountRef
		err = json.Unmarshal(raw, &v)
		return []string{money.Format(v.Amount, v.Currency)}, err
	}
	var s string
	err = json.Unmarshal(raw, &s)
	return []string{s}, err
}

func (e *editor) ids(a attributes.Attribute, value int64) ([]string, error) {
	rows, err := e.tx.QueryContext(e.ctx, "SELECT shown FROM attribute_ids WHERE attribute_id = ? AND value_id = ?", a.ID, value)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// searchable is what the added attributes that are on add to a document's
// search details, the names typed over its accounts apart.
func searchable(ctx context.Context, tx *sql.Tx, set attributes.Set, doc int64) (others, typed []string, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT j.attribute_id, v.name, v.own_name, j.printed, NULL, ''
		FROM document_values j JOIN attribute_values v ON v.id = j.value_id WHERE j.document_id = ?1
		UNION ALL SELECT attribute_id, COALESCE(text, ''), '', '', amount, currency FROM document_details WHERE document_id = ?1
		ORDER BY 1, 2`, doc)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var attribute int64
		var name, own, printed, currency string
		var amount sql.NullInt64
		if err := rows.Scan(&attribute, &name, &own, &printed, &amount, &currency); err != nil {
			return nil, nil, err
		}
		i := slices.IndexFunc(set, func(a attributes.Attribute) bool { return a.ID == attribute && a.On() })
		if i < 0 {
			continue
		}
		// An account's own name is one of its IDs; only the document's is its to be found by.
		if set[i].Kind == attributes.ID {
			name = ""
		}
		if amount.Valid {
			name = money.Format(amount.Int64, currency)
		}
		for _, s := range []string{name, printed} {
			if s != "" && !slices.Contains(others, s) {
				others = append(others, s)
			}
		}
		if own != "" {
			typed = append(typed, own)
		}
	}
	return others, typed, rows.Err()
}

// collection is the collection with the id, as history records it.
func (e *editor) collection(id int64) (nameRef, error) {
	r, err := e.refFor("collections", sql.NullInt64{Int64: id, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return nameRef{}, invalid("unknown value")
	}
	return r, err
}
