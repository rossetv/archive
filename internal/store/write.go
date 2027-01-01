package store

import (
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
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/search"
)

const (
	maxTitleRunes = 300
	maxNoteRunes  = 2000
	maxNameRunes  = 200
)

// nameRef is how history and the search index hold a taxonomy value.
type nameRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Set on an account: its ID as read on the document.
	Printed string `json:"printed,omitempty"`
	// Set on the old value of a collection entry when the document was still waiting for the rules.
	Waiting bool `json:"waiting,omitempty"`
	// What the value was renamed or merged into since. Only undo reads it.
	Now *nameRef `json:"now,omitempty"`
	// Set on the value a list change in Settings took off the document.
	ByList bool `json:"by_list,omitempty"`
}

func (r nameRef) json() any {
	if r.ID == 0 {
		return nil
	}
	b, _ := json.Marshal(r)
	return string(b)
}

func listJSON(l []nameRef) any {
	if l == nil {
		l = []nameRef{}
	}
	b, _ := json.Marshal(l)
	return string(b)
}

func jsonString(s string) any {
	b, _ := json.Marshal(s)
	return string(b)
}

// spec ties a history field to its column, its set_by_person bit and, for
// taxonomy values, its table.
type spec struct {
	col   string
	bit   classify.Field
	table string
}

var specs = map[string]spec{
	"title":      {"title", classify.FieldTitle, ""},
	"date":       {"doc_date", classify.FieldDate, ""},
	"sender":     {"sender_id", classify.FieldSender, "senders"},
	"type":       {"type_id", classify.FieldType, "types"},
	"note":       {"note", classify.FieldNote, ""},
	"collection": {"collection_id", classify.FieldCollection, "collections"},
}

// ListField is a history field of which a document holds several values, kept
// in a join table of document_id and Column.
type ListField struct {
	Field, Table, Join, Column string
	Bit                        classify.Field
	One, Many                  string // what history calls its values; One is empty where they are names
	added                      int64  // the attribute, for one that keeps its values with the added ones
}

// ListFields are the list fields of the ready-made attributes, by history field.
var ListFields = map[string]ListField{
	"tags":   {"tags", "tags", "document_tags", "tag_id", classify.FieldTags, "tag", "tags", 0},
	"person": {"person", "people", "document_people", "person_id", classify.FieldPerson, "", "people", 0},
}

// docState is a document as the editor reads it inside the transaction.
type docState struct {
	id         int64
	collection int64
	title      string
	date       sql.NullString
	ids        map[string]sql.NullInt64 // sender, type
	note       string
	bits       classify.Field
	status     string
	step       string
	awaiting   bool // not yet shared through its collection
	held       bool // waiting for which scan to keep: nothing settles or confirms it
	doubt      bool // waiting because the AI was unsure of its details
	reason     string
}

// idKey is an ID of an attribute, normalised.
type idKey struct {
	attribute int64
	norm      string
}

// editor does the writes of one transaction.
type editor struct {
	ctx   context.Context
	tx    *sql.Tx
	p     authz.Principal
	now   int64
	batch string
	bulk  bool // one change applied to many documents
	// recorded is set once an undo wrote an entry of its own.
	recorded bool
	// recording is set while an undo that gets an entry of its own runs.
	recording bool
	// undid is whether what an undo that is being recorded took off was a guess.
	undid sql.NullBool
	// made is the account the undo at hand had to make again, as history holds it.
	made  sql.NullString
	set   attributes.Set // loaded by attrs on first use
	heard map[int64]bool // filled by hears
	// stays, where not nil, is the account of each ID that unjoin found another
	// document still on, which stays true until a document leaves that account.
	stays map[idKey]int64
	// kept are the added attributes the last edit marked without changing them.
	kept []int64
	// wrote are the history entries of changes, as they were logged.
	wrote []int64
	// trashed is set while the undo of a reprocessing is at a document in the Trash.
	trashed bool
	// stayed is the document that the undo of an answer about two scans left in the other one's collection.
	stayed int64
	// filed is the document that markReady last filed, whose guesses finish has still to name.
	filed int64
}

func (s *Store) newEditor(ctx context.Context, tx *sql.Tx, p authz.Principal, batch string) *editor {
	return &editor{ctx: ctx, tx: tx, p: p, now: s.Now().Unix(), batch: batch}
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// need checks that p may act at all (View, else the document looks missing)
// and holds perm (else forbidden).
func need(p authz.Principal, perm authz.Perm) error {
	if !p.Has(authz.View) {
		return ErrNotFound
	}
	if !p.Has(perm) {
		return ErrForbidden
	}
	return nil
}

func (e *editor) canSeeCollection(id int64) bool {
	return e.p.AllCollections || slices.Contains(e.p.Collections, id)
}

// load reads a document p may see, live or in the Trash.
func (e *editor) load(id int64, which authz.Which) (*docState, error) {
	vis, args := authz.Visible(e.p, "d", which)
	d := &docState{id: id, ids: map[string]sql.NullInt64{}}
	var s, t sql.NullInt64
	var bits int64
	err := e.tx.QueryRowContext(e.ctx, `SELECT d.collection_id, d.title, d.doc_date, d.sender_id, d.type_id, d.note, d.set_by_person, d.status, d.step, d.awaiting_rules, d.doubt, d.reason, d.held
		FROM documents d WHERE d.id = ? AND `+vis, append([]any{id}, args...)...).
		Scan(&d.collection, &d.title, &d.date, &s, &t, &d.note, &bits, &d.status, &d.step, &d.awaiting, &d.doubt, &d.reason, &d.held)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.ids["sender"], d.ids["type"] = s, t
	d.bits = classify.Field(bits)
	return d, nil
}

// pickable reports whether the value id of a is the caller's to choose: any for
// one who views every collection, else one on a document they can see.
func (e *editor) pickable(a attributes.Attribute, id int64) (bool, error) {
	if e.p.AllCollections && e.p.Has(authz.View) {
		return true, nil
	}
	seen, args := authz.Visible(e.p, "v", authz.Live)
	if canSeeTrash(e.p) {
		trash, ta := authz.Visible(e.p, "v", authz.InTrash)
		seen, args = "("+seen+" OR "+trash+")", append(args, ta...)
	}
	var ok bool
	err := e.tx.QueryRowContext(e.ctx, //nolint:gosec // the links and the scope come from fixed text
		"SELECT EXISTS (SELECT 1 FROM "+a.Source().Links+" u JOIN documents v ON v.id = u.document_id WHERE u.value_id = ? AND "+seen+")",
		append([]any{id}, args...)...).Scan(&ok)
	return ok, err
}

// resolve finds the value r names in a. A value passed by id must exist and be
// pickable (see pickable), else it is refused like a missing one. A value passed
// by name is reused when it exists and created when not.
func (e *editor) resolve(a attributes.Attribute, r api.SetRef) (nameRef, error) {
	if r.ID == 0 {
		return e.upsert(a, r.Name)
	}
	out, err := e.refFor(a.Source().Values, sql.NullInt64{Int64: r.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return nameRef{}, invalid("unknown value")
	}
	if err != nil {
		return nameRef{}, err
	}
	ok, err := e.pickable(a, r.ID)
	if err != nil {
		return nameRef{}, err
	}
	if !ok {
		return nameRef{}, invalid("unknown value")
	}
	return out, nil
}

// goesBy is attributes.Find for a person: another name leads only to a value
// they may pick, else typing it would tell them that value's name.
func (e *editor) goesBy(a attributes.Attribute, name string) (int64, error) {
	id, err := db.Named(e.ctx, e.tx, a.Source().Values, name, 0)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	if id, err = attributes.Find(e.ctx, e.tx, a, name); err != nil {
		return 0, err
	}
	ok, err := e.pickable(a, id)
	if err == nil && !ok {
		err = sql.ErrNoRows
	}
	return id, err
}

// upsert finds the value that goes by the name, or by it as one of its other
// names (see goesBy), and makes one when none does.
func (e *editor) upsert(a attributes.Attribute, name string) (nameRef, error) {
	name = strings.TrimSpace(name)
	id, err := int64(0), sql.ErrNoRows
	// As written first: a value stored before names were cleaned must still be found.
	if utf8.RuneCountInString(name) <= maxNameRunes {
		id, err = e.goesBy(a, name)
	}
	if errors.Is(err, sql.ErrNoRows) {
		var cut bool
		if name, cut = cleantext.Cut(name, maxNameRunes); name == "" || cut {
			return nameRef{}, invalid("bad name")
		}
		if id, err = e.goesBy(a, name); errors.Is(err, sql.ErrNoRows) {
			// Not attributes.Upsert, which would follow the other name goesBy passed over.
			return e.sameOrNew(a, name)
		}
	}
	if err != nil {
		return nameRef{}, err
	}
	return e.refFor(a.Source().Values, sql.NullInt64{Int64: id, Valid: true})
}

// refFor returns the value with this id, or the zero ref for none.
func (e *editor) refFor(table string, id sql.NullInt64) (nameRef, error) {
	if !id.Valid {
		return nameRef{}, nil
	}
	out := nameRef{ID: id.Int64}
	err := e.tx.QueryRowContext(e.ctx, "SELECT name FROM "+table+" WHERE id = ?", id.Int64).Scan(&out.Name) //nolint:gosec // tables come from a fixed map
	return out, err
}

// list is the values a document has in a list field, in the order a reader sees.
func (e *editor) list(l ListField, doc int64) ([]nameRef, error) {
	return readList(e.ctx, e.tx, l, doc)
}

func readList(ctx context.Context, q querier, l ListField, doc int64) ([]nameRef, error) {
	//nolint:gosec // names come from a fixed map, and the collation is a constant
	rs, err := q.QueryContext(ctx, "SELECT v.id, v.name FROM "+l.Join+" j JOIN "+l.Table+" v ON v.id = j."+l.Column+
		" WHERE j.document_id = ? ORDER BY v.name COLLATE "+db.Natural+", v.id", doc)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rs.Close() }()
	out := []nameRef{}
	for rs.Next() {
		var r nameRef
		if err := rs.Scan(&r.ID, &r.Name); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

// markOf is the bit of a history field in the set_by_person mask, 0 for one
// that has none.
func markOf(field string) classify.Field {
	if l, ok := ListFields[field]; ok {
		return l.Bit
	}
	return specs[field].bit
}

// marked reports whether the field is saved as set by a person.
func (e *editor) marked(doc int64, field string) (yes bool, err error) {
	a, ok, err := e.attr(field)
	if err != nil {
		return false, err
	}
	if ok && added(a) {
		err = e.tx.QueryRowContext(e.ctx, "SELECT EXISTS (SELECT 1 FROM document_by_hand WHERE document_id = ? AND attribute_id = ?)", doc, a.ID).Scan(&yes)
		return yes, err
	}
	err = e.tx.QueryRowContext(e.ctx, "SELECT set_by_person & ? <> 0 FROM documents WHERE id = ?", int64(markOf(field)), doc).Scan(&yes)
	return yes, err
}

// log records a change before finish saves its mark, so the mark it finds is
// the one from before. One not found is left for before to work out, since
// the mask of an old document can lag behind its history.
func (e *editor) log(doc int64, field string, oldJSON, newJSON any) error {
	was, err := e.marked(doc, field)
	if err != nil {
		return err
	}
	return e.logMarked(doc, field, oldJSON, newJSON, sql.NullBool{Bool: true, Valid: was})
}

// logMarked is log for a change whose field was marked as was says.
func (e *editor) logMarked(doc int64, field string, oldJSON, newJSON any, was sql.NullBool) error {
	var user, batch any
	if e.p.UserID != 0 {
		user = e.p.UserID
	}
	if e.batch != "" {
		batch = e.batch
	}
	res, err := e.tx.ExecContext(e.ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch, was_set, was_guess)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, doc, e.now, user, e.p.ViaClaude, field, oldJSON, newJSON, batch, was, e.undid)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	e.wrote = append(e.wrote, id)
	return err
}

// fieldSettled marks, in the history, that the latest entry of a field settled a
// needs-a-look, or, with no new side, what an answer left as it was (keptMarks);
// it is bookkeeping and never shown.
const fieldSettled = "settled"

// logSettled records that the newest history entry of field settled the document.
// doubt is the reason it was waiting when a correction of the AI's doubt settled
// it, else nil.
func (e *editor) logSettled(doc int64, field string, doubt any) error {
	var hid sql.NullInt64
	if err := e.tx.QueryRowContext(e.ctx, "SELECT MAX(id) FROM history WHERE document_id = ? AND field = ?", doc, field).Scan(&hid); err != nil {
		return err
	}
	if !hid.Valid {
		return nil
	}
	if err := e.logBookkeeping(doc, doubt, hid.Int64); err != nil {
		return err
	}
	return e.logKept(doc, hid.Int64)
}

func (e *editor) logBookkeeping(doc int64, old, new any) error {
	_, err := e.tx.ExecContext(e.ctx, "INSERT INTO history (document_id, at, user_id, via_claude, field, old, new) VALUES (?, ?, NULL, 0, ?, ?, ?)",
		doc, e.now, fieldSettled, old, new)
	return err
}

// setColumn writes one column and marks the field as person-set.
func (e *editor) setColumn(d *docState, field string, val any) error {
	sp := specs[field]
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET "+sp.col+" = ? WHERE id = ?", val, d.id); err != nil { //nolint:gosec // columns come from a fixed map
		return err
	}
	d.bits |= sp.bit
	return nil
}

func (e *editor) setList(d *docState, l ListField, list []nameRef) error {
	remove, of := "DELETE FROM "+l.Join+" WHERE document_id = ?", []any{d.id}                       //nolint:gosec // names come from a fixed map
	insert, with := "INSERT INTO "+l.Join+" (document_id, "+l.Column+") VALUES (?, ?)", []any{d.id} //nolint:gosec // names come from a fixed map
	if l.added != 0 {
		remove, of = "DELETE FROM document_values WHERE document_id = ? AND attribute_id = ?", []any{d.id, l.added}
		insert = "INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (?, ?, ?, 0)"
		with = []any{d.id, l.added}
	}
	if _, err := e.tx.ExecContext(e.ctx, remove, of...); err != nil {
		return err
	}
	for _, v := range list {
		if _, err := e.tx.ExecContext(e.ctx, insert, append(with, v.ID)...); err != nil {
			return err
		}
	}
	// An added attribute has no bit: its caller marks it, once its entry is written.
	d.bits |= l.Bit
	return nil
}

// finish saves the mask and refreshes the search row after a change.
func (e *editor) finish(d *docState) error {
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET set_by_person = ?, updated_at = ? WHERE id = ?", int64(d.bits), e.now, d.id); err != nil {
		return err
	}
	if e.filed == d.id {
		e.filed = 0
		if err := e.nameGuesses(d.id); err != nil {
			return err
		}
	}
	set, err := e.attrs()
	if err != nil {
		return err
	}
	return reindex(e.ctx, e.tx, set, d.id)
}

// Reindex rewrites the search row of each document from its current fields,
// inside the caller's transaction. Documents that no longer exist are skipped.
func Reindex(ctx context.Context, tx *sql.Tx, ids []int64) error {
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := reindex(ctx, tx, set, id); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}

// reindex rewrites the search row that holds a document's fields, leaving out
// those of attributes that are off or deleted.
func reindex(ctx context.Context, tx *sql.Tx, set attributes.Set, id int64) error {
	var m search.Meta
	if err := tx.QueryRowContext(ctx, `SELECT d.title, d.note, COALESCE(s.name, ''), COALESCE(t.name, ''), COALESCE(d.doc_date, '')
		FROM documents d LEFT JOIN senders s ON s.id = d.sender_id LEFT JOIN types t ON t.id = d.type_id
		WHERE d.id = ?`, id).
		Scan(&m.Title, &m.Notes, &m.Sender, &m.Type, &m.Date); err != nil {
		return err
	}
	for key, text := range map[string]*string{"sender": &m.Sender, "type": &m.Type, "note": &m.Notes} {
		if !set.On(key) {
			*text = ""
		}
	}
	for field, into := range map[string]*[]string{"tags": &m.Tags, "person": &m.People} {
		if !set.On(attributes.KeyOfHistoryField(field)) {
			continue
		}
		list, err := readList(ctx, tx, ListFields[field], id)
		if err != nil {
			return err
		}
		for _, v := range list {
			*into = append(*into, v.Name)
		}
	}
	others, typed, err := searchable(ctx, tx, set, id)
	if err != nil {
		return err
	}
	m.Others, m.Typed = others, typed
	return search.IndexDetails(ctx, tx, id, m)
}

// One write brings at most staleBatch documents and stalePages pages up to date,
// so that other writes get their turn; a longer document has a write to itself.
const staleBatch, stalePages = 10, 50

// ReindexStale indexes again the documents whose search rows were written
// before the index held what it holds now, until none is left or ctx ends.
func (s *Store) ReindexStale(ctx context.Context) error {
	for done := false; !done; {
		if err := s.db.Write(ctx, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(ctx, `SELECT document_id FROM fts_stale LIMIT ?`, staleBatch)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			var ids []int64
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					return err
				}
				ids = append(ids, id)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
			set, err := attributes.Load(ctx, tx)
			if err != nil {
				return err
			}
			pages := 0
			for i, id := range ids {
				n, err := search.CountPages(ctx, tx, id)
				if err != nil {
					return err
				}
				if pages += n; i > 0 && pages > stalePages {
					break
				}
				if err := reindex(ctx, tx, set, id); err != nil {
					return err
				}
				if err := search.RespellPages(ctx, tx, id); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM fts_stale WHERE document_id = ?`, id); err != nil {
					return err
				}
			}
			done = len(ids) == 0
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// edit applies r to one live document and reports whether anything changed.
func (e *editor) edit(id int64, r api.PatchRequest) (bool, error) {
	d, err := e.load(id, authz.Live)
	if err != nil {
		return false, err
	}
	if err := e.usablePatch(r); err != nil {
		return false, err
	}
	changed := false
	e.kept = nil
	var gaveDate, gaveSender, gaveCollection bool
	var corrected []string // changed fields that can answer the AI's doubt
	// Two notes joined by an answer can be over the limit: they may be corrected, not made longer.
	text := func(field string, in *string, cur string, limit int, nonEmpty bool) error {
		if in == nil {
			return nil
		}
		v := strings.TrimSpace(*in)
		over := utf8.RuneCountInString(v) - max(limit, utf8.RuneCountInString(cur))
		// A note over the limit can be typed into its box, so its refusal is worded for the reader.
		if field == "note" && over > 0 {
			characters := "characters"
			if over == 1 {
				characters = "character"
			}
			return invalid("The note is %d %s too long. Shorten it first.", over, characters)
		}
		if (nonEmpty && v == "") || over > 0 {
			return invalid("bad %s", field)
		}
		if v == cur {
			return e.answer(d, field)
		}
		changed = true
		if field == "title" {
			corrected = append(corrected, field)
		}
		if err := e.setColumn(d, field, v); err != nil {
			return err
		}
		return e.log(id, field, jsonString(cur), jsonString(v))
	}
	if err := text("title", r.Title, d.title, maxTitleRunes, true); err != nil {
		return false, err
	}
	if err := text("note", r.Note, d.note, maxNoteRunes, false); err != nil {
		return false, err
	}
	if r.Date != nil {
		v := strings.TrimSpace(*r.Date)
		// A date already stored is left be, so saving other fields still works.
		if v == d.date.String {
			if err := e.answer(d, "date"); err != nil {
				return false, err
			}
		} else {
			if v != "" && !classify.PlausibleDate(v, time.Unix(e.now, 0)) {
				return false, invalid("bad date: use a day from 1900 to a year from now")
			}
			changed = true
			var oldJSON, newJSON, arg any
			if d.date.Valid {
				oldJSON = jsonString(d.date.String)
			}
			if v != "" {
				newJSON, arg = jsonString(v), v
				gaveDate = true
				corrected = append(corrected, "date")
			}
			if err := e.setColumn(d, "date", arg); err != nil {
				return false, err
			}
			if err := e.log(id, "date", oldJSON, newJSON); err != nil {
				return false, err
			}
		}
	}
	for _, f := range []struct {
		field string
		in    *api.SetRef
	}{{"sender", r.Sender}, {"type", r.Type}} {
		if f.in == nil {
			continue
		}
		table := specs[f.field].table
		a, err := e.builtin(f.field)
		if err != nil {
			return false, err
		}
		var nv nameRef
		if f.in.ID != 0 || strings.TrimSpace(f.in.Name) != "" {
			if nv, err = e.resolve(a, *f.in); err != nil {
				return false, err
			}
		}
		cur := d.ids[f.field]
		if nv.ID == cur.Int64 {
			if err := e.answer(d, f.field); err != nil {
				return false, err
			}
			continue
		}
		if f.field == "sender" && nv.ID != 0 {
			gaveSender = true
		}
		old, err := e.refFor(table, cur)
		if err != nil {
			return false, err
		}
		changed = true
		if nv.ID != 0 {
			corrected = append(corrected, f.field)
		}
		var arg any
		if nv.ID != 0 {
			arg = nv.ID
		}
		if err := e.setColumn(d, f.field, arg); err != nil {
			return false, err
		}
		if err := e.log(id, f.field, old.json(), nv.json()); err != nil {
			return false, err
		}
	}
	// Naming the collection a waiting document is already in is a choice too.
	// One the caller may not see reads as 0, so 0 sent back leaves it where it is.
	if r.Collection != nil && *r.Collection == 0 && !e.canSeeCollection(d.collection) {
		r.Collection = nil
	}
	if r.Collection != nil && !e.canSeeCollection(*r.Collection) {
		return false, invalid("unknown collection")
	}
	if r.Collection != nil && (*r.Collection != d.collection || d.awaiting) {
		nv, err := e.collection(*r.Collection)
		if err != nil {
			return false, err
		}
		old, err := e.refFor("collections", sql.NullInt64{Int64: d.collection, Valid: true})
		if err != nil {
			return false, err
		}
		old.Waiting = d.awaiting
		// Unnamed when nothing moves, so the entry reads as setting the collection.
		if nv.ID == d.collection {
			old.Name = ""
		}
		changed, gaveCollection = true, true
		if err := e.setColumn(d, "collection", nv.ID); err != nil {
			return false, err
		}
		if err := e.log(id, "collection", old.json(), nv.json()); err != nil {
			return false, err
		}
	}
	people := r.AddPeople
	if r.People != nil {
		if len(r.AddPeople) > 0 || len(r.RemovePeople) > 0 {
			return false, invalid("send people, or add_people and remove_people, not both")
		}
		people = *r.People
	}
	for _, c := range []struct {
		field  string
		whole  bool // add replaces what is there
		add    []api.SetRef
		remove []int64
	}{{"person", r.People != nil, people, r.RemovePeople}, {"tags", false, r.AddTags, r.RemoveTags}} {
		if !c.whole && len(c.add) == 0 && len(c.remove) == 0 {
			continue
		}
		l := ListFields[c.field]
		a, err := e.builtin(c.field)
		if err != nil {
			return false, err
		}
		before, err := e.list(l, id)
		if err != nil {
			return false, err
		}
		after := slices.DeleteFunc(slices.Clone(before), func(v nameRef) bool { return c.whole || slices.Contains(c.remove, v.ID) })
		for _, in := range c.add {
			v, err := e.resolve(a, in)
			if err != nil {
				return false, err
			}
			if !slices.ContainsFunc(after, func(x nameRef) bool { return x.ID == v.ID }) {
				after = append(after, v)
			}
		}
		// Answering with the set already there is still a person saying who it is.
		said := c.whole && r.Confirm && d.bits&l.Bit == 0
		if said || !sameValues(after, before) {
			changed = true
			if err := e.setList(d, l, after); err != nil {
				return false, err
			}
			// Read back, so that the entry lists them in the order a reader sees.
			if after, err = e.list(l, id); err != nil {
				return false, err
			}
			if err := e.log(id, l.Field, listJSON(before), listJSON(after)); err != nil {
				return false, err
			}
		} else if c.whole || len(c.add) > 0 {
			if err := e.answer(d, a.Key); err != nil {
				return false, err
			}
		}
	}
	set, err := e.attrs()
	if err != nil {
		return false, err
	}
	for _, a := range set {
		c, ok := r.Attributes[a.Key]
		if !ok {
			continue
		}
		did, holds, err := e.change(d, a, c, r.Confirm)
		if err != nil {
			return false, err
		}
		changed = changed || did
		if did && holds {
			corrected = append(corrected, a.Key)
		}
	}
	if !changed {
		return false, nil
	}
	if d.held {
		return true, e.finish(d)
	}
	// An edit settles a document waiting on a date, sender or collection only by supplying
	// that field, and one the AI doubted by correcting what it could have got wrong,
	// on this document alone: a bulk change says nothing about its other details.
	// Neither says anything about pages that could not be read.
	pages, err := e.asksPages(id, d.reason)
	if err != nil {
		return false, err
	}
	if d.status == "needs_look" && (d.step == "date" && gaveDate || d.step == "sender" && gaveSender || d.step == "collection" && gaveCollection) {
		if d.step == "date" {
			err = e.settleDate(d)
		} else {
			err = e.corrected(id, e.p.ViaClaude)
		}
		if err != nil {
			return false, err
		}
		if err := e.logSettled(id, d.step, nil); err != nil {
			return false, err
		}
	} else if d.status == "needs_look" && d.doubt && !pages && len(corrected) > 0 && !e.bulk {
		if err := e.corrected(id, e.p.ViaClaude); err != nil {
			return false, err
		}
		for _, field := range corrected {
			if err := e.logSettled(id, field, jsonString(d.reason)); err != nil {
				return false, err
			}
		}
	}
	return true, e.finish(d)
}

// sameValues reports whether two lists, neither with a value twice, hold the same ones.
func sameValues(a, b []nameRef) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(x nameRef) bool {
		return !slices.ContainsFunc(b, func(y nameRef) bool { return y.ID == x.ID })
	})
}

// corrected files a document by the correction of one detail. Made through
// Claude, no person saw what else the document asks about.
func (e *editor) corrected(id int64, viaClaude bool) error {
	if viaClaude {
		asked, err := UnconfirmedAsked(e.ctx, e.tx, id)
		if err != nil {
			return err
		}
		if err := SetUnsure(e.ctx, e.tx, id, Unsure{Guessed: asked}); err != nil {
			return err
		}
	}
	return e.markReady(id)
}

func (e *editor) markReady(id int64) error {
	e.filed = id
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET status = 'ready', step = '', reason = '' WHERE id = ?", id); err != nil {
		return err
	}
	return e.askForCollection(id)
}

// noDateMark is the history value of "this document has no date".
const noDateMark = "no date"

// noDate records that d has no date, once the caller has settled it.
func (e *editor) noDate(d *docState) error {
	d.bits |= classify.FieldDate
	if err := e.log(d.id, "date", nil, jsonString(noDateMark)); err != nil {
		return err
	}
	if err := e.logSettled(d.id, "date", nil); err != nil {
		return err
	}
	return e.finish(d)
}

// NoDate settles a document waiting on a date by recording that it has none.
func (s *Store) NoDate(ctx context.Context, p authz.Principal, id int64) (api.DocumentResponse, error) {
	if err := need(p, authz.Edit); err != nil {
		return api.DocumentResponse{}, err
	}
	var wrote []int64
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		e := s.newEditor(ctx, tx, p, "")
		d, err := e.load(id, authz.Live)
		if err != nil {
			return err
		}
		if d.status != "needs_look" || d.step != "date" {
			return invalid("this document is not waiting on a date")
		}
		if err := e.settleDate(d); err != nil {
			return err
		}
		err = e.noDate(d)
		wrote = e.wrote
		return err
	})
	if err != nil {
		return api.DocumentResponse{}, err
	}
	return s.saved(ctx, p, id, wrote)
}

// saved is Get as the answer to a change, which names the entries it wrote.
func (s *Store) saved(ctx context.Context, p authz.Principal, id int64, wrote []int64) (api.DocumentResponse, error) {
	doc, err := s.Get(ctx, p, id)
	doc.Wrote = wrote
	return doc, err
}

// Edit changes the fields of one live document that r names, records each
// change in its history and marks the fields as set by a person.
func (s *Store) Edit(ctx context.Context, p authz.Principal, id int64, r api.PatchRequest) (api.DocumentResponse, error) {
	if err := need(p, authz.Edit); err != nil {
		return api.DocumentResponse{}, err
	}
	var wrote []int64
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		e := s.newEditor(ctx, tx, p, "")
		order, err := e.orderAnswered(id, r)
		if err != nil {
			return err
		}
		if order != nil {
			e.batch = NewBatch()
		}
		err = s.save(e, id, r)
		// Before what is learnt of it, whose entries are of other documents.
		wrote = e.wrote
		if err != nil {
			return err
		}
		if order != nil {
			if err := e.learnOrder(id, order); err != nil {
				return err
			}
		}
		return e.learnAccounts(id, r)
	})
	if err != nil {
		return api.DocumentResponse{}, err
	}
	if r.Confirm {
		s.wake()
	}
	return s.saved(ctx, p, id, wrote)
}

// save is Edit in e's transaction.
func (s *Store) save(e *editor, id int64, r api.PatchRequest) error {
	if r.Seen != nil {
		if err := e.unchanged(id, *r.Seen, r.Confirm); err != nil {
			return err
		}
	}
	if _, err := e.edit(id, r); err != nil || !r.Confirm {
		return err
	}
	d, err := e.load(id, authz.Live)
	switch {
	case err != nil:
		return err
	case d.status != "needs_look" || d.held || d.awaiting || d.reason == ReasonProviderDown:
		return nil
	case d.step == "date" && !d.date.Valid:
		if r.Date != nil && *r.Date == "" {
			if err := e.markReady(id); err != nil {
				return err
			}
			return e.noDate(d)
		}
		return nil
	}
	return s.confirm(e, d)
}

// unchanged answers ErrChanged when a value in seen is no longer the document's,
// or when an answer is to a document that no longer needs a look.
func (e *editor) unchanged(id int64, seen api.Seen, answer bool) error {
	d, err := e.load(id, authz.Live)
	if err != nil {
		return err
	}
	if err := e.usableSeen(seen); err != nil {
		return err
	}
	if answer && d.status != "needs_look" {
		return ErrChanged
	}
	for _, key := range slices.Sorted(maps.Keys(seen.Attributes)) {
		a, _ := e.set.ByKey(key)
		shown, err := e.shownValues(id, a)
		if err != nil {
			return err
		}
		if !slices.Contains(shown, seen.Attributes[key]) {
			return ErrChanged
		}
	}
	now := map[*string]string{seen.Title: d.title, seen.Date: d.date.String}
	for field, was := range map[string]*string{"sender": seen.Sender, "type": seen.Type} {
		ref, err := e.refFor(specs[field].table, d.ids[field])
		if err != nil {
			return err
		}
		if was != nil {
			now[was] = ref.Name
		}
	}
	if seen.People != nil {
		people, err := e.list(ListFields["person"], id)
		if err != nil {
			return err
		}
		names := make([]string, len(people))
		for i, v := range people {
			names[i] = v.Name
		}
		// All of them, as the answer would replace them all.
		slices.Sort(names)
		if !slices.Equal(names, slices.Compact(slices.Sorted(slices.Values(*seen.People)))) {
			return ErrChanged
		}
	}
	for was, is := range now {
		if was != nil && *was != is {
			return ErrChanged
		}
	}
	// A collection the caller may not see reads as 0.
	collection := d.collection
	if !e.canSeeCollection(collection) {
		collection = 0
	}
	if seen.Collection != nil && *seen.Collection != collection {
		return ErrChanged
	}
	return nil
}

// usableSeen refuses values seen of an attribute that cannot be written.
func (e *editor) usableSeen(seen api.Seen) error {
	r := api.PatchRequest{Attributes: map[string]api.AttributeChange{}}
	if seen.Sender != nil {
		r.Sender = &api.SetRef{}
	}
	if seen.Type != nil {
		r.Type = &api.SetRef{}
	}
	if seen.People != nil {
		r.People = &[]api.SetRef{}
	}
	for key := range seen.Attributes {
		r.Attributes[key] = api.AttributeChange{}
	}
	return e.usablePatch(r)
}
