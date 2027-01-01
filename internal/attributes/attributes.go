// Package attributes is what a household records about a document beside its
// title, date and collection: the ready-made sender, type, people, tags, note and
// the rest, and those the household adds. It is the one place that knows where
// each keeps its values, so that the other packages treat them alike.
package attributes

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/rossetv/archive/internal/db"
)

// Kind is what an attribute holds. It never changes once the attribute is made.
type Kind string

const (
	One     Kind = "one"     // one name from a list
	Several Kind = "several" // several names from a list
	ID      Kind = "id"      // an ID that comes back
	Text    Kind = "text"    // free text
	Date    Kind = "date"
	Amount  Kind = "amount" // money, with its currency
)

// Unsure is what happens to a value the AI is not sure of.
type Unsure string

const (
	Guess Unsure = "guess" // the AI's best guess is used
	AskMe Unsure = "ask"   // the document waits in Review
	Leave Unsure = "leave" // the value stays empty
)

// Attribute is a row of attributes. The times are Unix seconds, 0 for never.
type Attribute struct {
	ID int64
	// Key names it in addresses, the API, the AI's form and, through
	// HistoryField, history. It never changes.
	Key        string
	Builtin    string // the key of a ready-made one, else empty
	Name       string
	Kind       Kind
	Rule       string
	Line       string
	Enabled    bool
	Unsure     Unsure
	Everywhere bool // else only in Collections
	OnRows     bool
	Position   int
	MadeAt     int64
	DeletedAt  int64
	MergedInto int64
	ClearedAt  int64
	// Collections are where it applies when it does not apply everywhere.
	Collections []int64
}

// On reports whether the attribute is shown, filled and written at all.
func (a Attribute) On() bool { return a.Enabled && a.DeletedAt == 0 }

// Applies reports whether the attribute applies to documents of the collection.
func (a Attribute) Applies(collection int64) bool {
	return a.Everywhere || slices.Contains(a.Collections, collection)
}

// Source is where a list attribute, one of the kinds One, Several and ID, keeps
// its values and which documents carry them. Each is an item of a FROM clause.
type Source struct {
	Values string // the values, with id and name
	Links  string // one row for each value on a document, with document_id and value_id
}

// Source says where the attribute's values and links are. It is empty for the
// kinds that keep no list.
func (a Attribute) Source() Source {
	switch a.Builtin {
	case "sender":
		return Source{"senders", "(SELECT id AS document_id, sender_id AS value_id FROM documents WHERE sender_id IS NOT NULL)"}
	case "type":
		return Source{"types", "(SELECT id AS document_id, type_id AS value_id FROM documents WHERE type_id IS NOT NULL)"}
	case "person":
		return Source{"people", "(SELECT document_id, person_id AS value_id FROM document_people)"}
	case "tag":
		return Source{"tags", "(SELECT document_id, tag_id AS value_id FROM document_tags)"}
	}
	if a.Kind != One && a.Kind != Several && a.Kind != ID {
		return Source{}
	}
	id := strconv.FormatInt(a.ID, 10)
	return Source{
		"(SELECT id, name, own_name FROM attribute_values WHERE attribute_id = " + id + ")",
		"(SELECT document_id, value_id, printed FROM document_values WHERE attribute_id = " + id + ")",
	}
}

// Set is attributes in the household's order. Load returns every one, deleted
// ones included, since history and undo still speak of them.
type Set []Attribute

// Load reads the attributes.
func Load(ctx context.Context, q db.Queryer) (Set, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, key, COALESCE(builtin, ''), name, kind, rule, line, enabled, unsure, everywhere, on_rows,
		position, made_at, COALESCE(deleted_at, 0), COALESCE(merged_into, 0), COALESCE(cleared_at, 0)
		FROM attributes ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var set Set
	at := map[int64]int{}
	for rows.Next() {
		var a Attribute
		if err := rows.Scan(&a.ID, &a.Key, &a.Builtin, &a.Name, &a.Kind, &a.Rule, &a.Line, &a.Enabled, &a.Unsure, &a.Everywhere, &a.OnRows,
			&a.Position, &a.MadeAt, &a.DeletedAt, &a.MergedInto, &a.ClearedAt); err != nil {
			return nil, err
		}
		at[a.ID] = len(set)
		set = append(set, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	limits, err := q.QueryContext(ctx, `SELECT attribute_id, collection_id FROM attribute_collections ORDER BY attribute_id, collection_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = limits.Close() }()
	for limits.Next() {
		var attribute, collection int64
		if err := limits.Scan(&attribute, &collection); err != nil {
			return nil, err
		}
		if i, ok := at[attribute]; ok {
			set[i].Collections = append(set[i].Collections, collection)
		}
	}
	return set, limits.Err()
}

// ByKey returns the attribute with the key, on or not.
func (s Set) ByKey(key string) (Attribute, bool) {
	i := slices.IndexFunc(s, func(a Attribute) bool { return a.Key == key })
	if i < 0 {
		return Attribute{}, false
	}
	return s[i], true
}

// On reports whether the attribute with the key is on. Everything that is off or
// deleted is left out, and refused a write, by this one question.
func (s Set) On(key string) bool {
	a, ok := s.ByKey(key)
	return ok && a.On()
}

// Applies returns the attributes that are on and apply to documents of the collection.
func (s Set) Applies(collection int64) Set {
	var out Set
	for _, a := range s {
		if a.On() && a.Applies(collection) {
			out = append(out, a)
		}
	}
	return out
}

// HistoryField is what history.field calls the attribute with the key.
func HistoryField(key string) string {
	if key == "tag" {
		return "tags"
	}
	return key
}

// KeyOfHistoryField is the key of the attribute a history field speaks of, if it
// speaks of one.
func KeyOfHistoryField(field string) string {
	if field == "tags" {
		return "tag"
	}
	return field
}

// words are what sentences call the five that documents had before attributes
// could be renamed.
var words = map[string]struct{ name, word string }{
	"sender": {"Sender", "sender"},
	"type":   {"Type", "type"},
	"person": {"People", "people"},
	"tag":    {"Tags", "tags"},
	"note":   {"Note", "note"},
}

// Word is what a sentence calls the attribute of a history field: the plain word
// while one of the first five has its own name, else the name it has now. A field
// that is no attribute is returned as it is.
func (s Set) Word(field string) string {
	a, ok := s.ByKey(KeyOfHistoryField(field))
	if !ok {
		return field
	}
	if w, ok := words[a.Builtin]; ok && a.Name == w.name {
		return w.word
	}
	return a.Name
}

// Find returns the id of the value of the list attribute that goes by the name,
// among the values first and then among their other names, or sql.ErrNoRows.
func Find(ctx context.Context, q db.Queryer, a Attribute, name string) (int64, error) {
	name = strings.TrimSpace(name)
	id, err := db.Named(ctx, q, a.Source().Values, name, 0)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	aliases := "(SELECT value_id AS id, name FROM attribute_aliases WHERE attribute_id = " + strconv.FormatInt(a.ID, 10) + ")"
	return db.Named(ctx, q, aliases, name, 0)
}

// Upsert is Find, making the value when the name is new. The caller cleans the
// name and bounds its length.
func Upsert(ctx context.Context, tx *sql.Tx, a Attribute, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("attributes: a value needs a name")
	}
	id, err := Find(ctx, tx, a, name)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	var r sql.Result
	// One of the first four has a table of its own, the others share one.
	if table := a.Source().Values; !strings.HasPrefix(table, "(") {
		r, err = tx.ExecContext(ctx, "INSERT INTO "+table+" (name) VALUES (?)", name) //nolint:gosec // table names are fixed
	} else {
		r, err = tx.ExecContext(ctx, `INSERT INTO attribute_values (attribute_id, name) VALUES (?, ?)`, a.ID, name)
	}
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// AddAlias makes name another name of the value, in place of whatever it was
// another name of. batch is the change that added it, so that its undo can take
// back exactly what it added.
func AddAlias(ctx context.Context, tx *sql.Tx, a Attribute, name string, value int64, batch string) error {
	if err := DropAlias(ctx, tx, a, name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO attribute_aliases (attribute_id, name, value_id, batch) VALUES (?, ?, ?, ?)`,
		a.ID, strings.TrimSpace(name), value, batch)
	return err
}

// DropAlias takes the name away from the other names of the attribute's values.
func DropAlias(ctx context.Context, tx *sql.Tx, a Attribute, name string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM attribute_aliases WHERE attribute_id = ? AND name = ? COLLATE "+db.SameNames, //nolint:gosec // the collation is a constant
		a.ID, strings.TrimSpace(name))
	return err
}
