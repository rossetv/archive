// Package taxonomy holds the senders, types, tags and people that documents
// carry: scoped listing for filters and autocomplete, the silent upsert used
// when a document is edited, and the admin rename, merge and delete.
package taxonomy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
)

// Kinds, singular as in the API.
const (
	Sender = "sender"
	Type   = "type"
	Tag    = "tag"
	Person = "person"
)

var (
	// ErrForbidden is returned when the principal lacks manage_settings.
	ErrForbidden = errors.New("forbidden")
	// ErrBadKind is returned for a kind that is not sender, type, tag or person.
	ErrBadKind = errors.New("unknown taxonomy kind")
	// ErrBadName is returned for an empty or over-long name.
	ErrBadName = errors.New("invalid name")
	// ErrNameUnusable is returned by Rename when the name belongs to a value the
	// caller cannot see; it answers like any name that cannot be used.
	ErrNameUnusable = errors.New("that name can't be used")
)

// NameUnusableText is what a person is told of ErrNameUnusable.
const NameUnusableText = "That name can't be used here. To use it, set it on each document instead."

// maxName caps a value's length so a bad client cannot store a novel.
const maxName = 200

// Value is a taxonomy value with the number of in-scope live documents using it.
type Value struct {
	ID    int64
	Name  string
	Count int
}

// Impact is what changing a value would touch, as the principal sees it.
type Impact struct {
	ID        int64
	Name      string
	Documents int
	InTrash   int
	Samples   []string
}

// ReindexFunc refreshes the search index (the sender and tags text of the
// first row of each document) for documents whose taxonomy changed. It runs
// inside the write transaction.
type ReindexFunc func(ctx context.Context, tx *sql.Tx, docIDs []int64) error

// Service reads and changes taxonomy values.
type Service struct {
	DB      *db.DB
	Now     func() time.Time
	Reindex ReindexFunc // optional
}

type kindInfo struct {
	table string
	col   string // documents column; empty for a list field
	bit   classify.Field
	list  store.ListField
}

var kinds = map[string]kindInfo{
	Sender: {"senders", "sender_id", classify.FieldSender, store.ListField{}},
	Type:   {"types", "type_id", classify.FieldType, store.ListField{}},
	Person: {"people", "", classify.FieldPerson, store.ListFields["person"]},
	Tag:    {"tags", "", classify.FieldTags, store.ListFields["tags"]},
}

func lookup(kind string) (kindInfo, error) {
	k, ok := kinds[kind]
	if !ok {
		return kindInfo{}, ErrBadKind
	}
	return k, nil
}

func cleanName(name string) (string, error) {
	name, cut := cleantext.Cut(name, maxName)
	if name == "" || cut || len(name) > maxName {
		return "", ErrBadName
	}
	return name, nil
}

// asWritten finds the value, other than except, that has name as it was given:
// one kept before names were cleaned must still be found.
func asWritten(ctx context.Context, tx *sql.Tx, k kindInfo, name string, except int64) (int64, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxName {
		return 0, sql.ErrNoRows
	}
	return db.Named(ctx, tx, k.table, name, except)
}

// usage returns a SELECT of (value id, document id) for the kind, over every
// document when alias scope is empty, or the scope condition given.
func usage(k kindInfo, scope string) string {
	if k.col == "" {
		return "SELECT j." + k.list.Column + " AS vid, d.id AS did FROM " + k.list.Join + " j JOIN documents d ON d.id = j.document_id WHERE " + scope
	}
	return "SELECT d." + k.col + " AS vid, d.id AS did FROM documents d WHERE d." + k.col + " IS NOT NULL AND " + scope
}

// Upsert returns the id of the value with this name, creating it when it is
// new. Names compare case-insensitively and are trimmed. It never reports
// that a name exists, so a caller cannot probe names it may not see.
func Upsert(ctx context.Context, tx *sql.Tx, kind, name string) (int64, error) {
	k, err := lookup(kind)
	if err != nil {
		return 0, err
	}
	id, err := asWritten(ctx, tx, k, name, 0)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	if name, err = cleanName(name); err != nil {
		return 0, err
	}
	id, err = db.Named(ctx, tx, k.table, name, 0)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	r, err := tx.ExecContext(ctx, "INSERT INTO "+k.table+" (name) VALUES (?)", name) //nolint:gosec // table names come from a fixed map
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// Values lists values attached to live documents p can see, most used first,
// whose name contains q (when not empty). limit <= 0 means no limit.
func (s *Service) Values(ctx context.Context, p authz.Principal, kind, q string, limit int) ([]Value, error) {
	k, err := lookup(kind)
	if err != nil {
		return nil, err
	}
	if !p.Has(authz.View) {
		return nil, ErrForbidden
	}
	scope, args := authz.Visible(p, "d", authz.Live)
	query := "SELECT v.id, v.name, COUNT(*) FROM (" + usage(k, scope) + ") u JOIN " + k.table + " v ON v.id = u.vid"
	query += " GROUP BY v.id ORDER BY COUNT(*) DESC, v.name COLLATE " + db.Natural
	all, err := s.scanValues(ctx, query, args)
	if err != nil {
		return nil, err
	}
	// Matched here because SQL's LIKE cannot ignore accents.
	want := db.Fold(db.Straight(strings.TrimSpace(q)))
	out := slices.DeleteFunc(all, func(v Value) bool { return !strings.Contains(db.Fold(db.Straight(v.Name)), want) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SeesTrash reports whether p may see the Trash.
func SeesTrash(p authz.Principal) bool {
	return p.Has(authz.View) && (p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash))
}

// seesEverything reports whether p views every collection.
func seesEverything(p authz.Principal) bool { return p.AllCollections && p.Has(authz.View) }

// seenScope is a condition on the documents p can see, with its arguments.
func seenScope(p authz.Principal, alias string) (string, []any) {
	if !p.Has(authz.View) {
		return "0", nil
	}
	live, la := authz.Visible(p, alias, authz.Live)
	if !SeesTrash(p) {
		return live, la
	}
	trash, ta := authz.Visible(p, alias, authz.InTrash)
	return "(" + live + " OR " + trash + ")", append(la, ta...)
}

// OnSeen reports whether a document p can see uses the value.
func (s *Service) OnSeen(ctx context.Context, p authz.Principal, kind string, id int64) (bool, error) {
	k, err := lookup(kind)
	if err != nil {
		return false, err
	}
	seen, args := seenScope(p, "d")
	var ok bool
	err = s.DB.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM ("+usage(k, seen)+") WHERE vid = ?)", append(args, id)...).Scan(&ok) //nolint:gosec // table names come from a fixed map
	return ok, err
}

// hiddenScope is a condition on documents p can see neither live nor in the
// Trash, with its arguments.
func hiddenScope(p authz.Principal, alias string) (string, []any) {
	live, la := authz.Visible(p, alias, authz.Live)
	trash, ta := authz.Visible(p, alias, authz.InTrash)
	return "NOT (" + live + " OR " + trash + ")", append(la, ta...)
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// checkReach refuses with store.ErrNotFound a value that List does not give p:
// changing one used on a document p cannot see would rewrite it unseen. It
// answers as for a missing value so the refusal reveals nothing.
func checkReach(ctx context.Context, tx rowQuerier, p authz.Principal, k kindInfo, id int64) error {
	scope, args := hiddenScope(p, "d")
	var n int
	err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM ("+usage(k, scope)+") WHERE vid = ?", append(args, id)...).Scan(&n) //nolint:gosec // table names come from a fixed map
	if err != nil {
		return err
	}
	if n > 0 {
		return store.ErrNotFound
	}
	if seesEverything(p) {
		return nil
	}
	seen, sargs := seenScope(p, "d")
	err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM ("+usage(k, seen)+") WHERE vid = ?", append(sargs, id)...).Scan(&n) //nolint:gosec // table names come from a fixed map
	if err == nil && n == 0 {
		return store.ErrNotFound
	}
	return err
}

// List is the settings view: the values of the kind that are used on no
// document p cannot see, with the count of live documents p can see (possibly
// zero). Unless p sees everything, a value must also be on a document p can
// see. It needs manage_settings.
func (s *Service) List(ctx context.Context, p authz.Principal, kind string) ([]Value, error) {
	k, err := lookup(kind)
	if err != nil {
		return nil, err
	}
	if !p.Admin() {
		return nil, ErrForbidden
	}
	scope, args := authz.Visible(p, "d", authz.Live)
	hidden, hargs := hiddenScope(p, "d")
	args = append(args, hargs...)
	query := "SELECT v.id, v.name, COUNT(u.did) FROM " + k.table + " v LEFT JOIN (" + usage(k, scope) +
		") u ON u.vid = v.id WHERE v.id NOT IN (SELECT vid FROM (" + usage(k, hidden) + "))"
	if !seesEverything(p) {
		seen, sargs := seenScope(p, "d")
		query += " AND v.id IN (SELECT vid FROM (" + usage(k, seen) + "))"
		args = append(args, sargs...)
	}
	query += " GROUP BY v.id ORDER BY COUNT(u.did) DESC, v.name COLLATE " + db.Natural
	return s.scanValues(ctx, query, args)
}

func (s *Service) scanValues(ctx context.Context, query string, args []any) ([]Value, error) {
	rows, err := s.DB.R.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Value{}
	for rows.Next() {
		var v Value
		if err := rows.Scan(&v.ID, &v.Name, &v.Count); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

const impactSamples = 5

// Impact reports how many live documents use the value, with a few titles, and,
// for those who may see the Trash, how many in it do, all of them documents p
// can see. A missing id, or one List does not give p, is store.ErrNotFound.
func (s *Service) Impact(ctx context.Context, p authz.Principal, kind string, id int64) (Impact, error) {
	k, err := lookup(kind)
	if err != nil {
		return Impact{}, err
	}
	if !p.Admin() {
		return Impact{}, ErrForbidden
	}
	name, err := valueName(ctx, s.DB.R, k, id)
	if err != nil {
		return Impact{}, err
	}
	im, err := s.impact(ctx, p, k, []int64{id})
	im.ID, im.Name = id, name
	return im, err
}

// ImpactAll is Impact for several values at once, each document counted once.
func (s *Service) ImpactAll(ctx context.Context, p authz.Principal, kind string, ids []int64) (Impact, error) {
	k, err := lookup(kind)
	if err != nil {
		return Impact{}, err
	}
	if !p.Admin() {
		return Impact{}, ErrForbidden
	}
	for _, id := range ids {
		if _, err := valueName(ctx, s.DB.R, k, id); err != nil {
			return Impact{}, err
		}
	}
	return s.impact(ctx, p, k, ids)
}

func (s *Service) impact(ctx context.Context, p authz.Principal, k kindInfo, ids []int64) (Impact, error) {
	for _, id := range ids {
		if err := checkReach(ctx, s.DB.R, p, k, id); err != nil {
			return Impact{}, err
		}
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return Impact{}, err
	}
	im := Impact{Samples: []string{}}
	scope, args := authz.Visible(p, "d", authz.Live)
	args = append(args, string(list))
	rows, err := s.DB.R.QueryContext(ctx,
		"SELECT d.title, d.filename FROM documents d WHERE d.id IN (SELECT did FROM ("+usage(k, scope)+") WHERE vid IN (SELECT value FROM json_each(?))) ORDER BY d.updated_at DESC, d.id DESC", args...) //nolint:gosec // table names come from a fixed map
	if err != nil {
		return Impact{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var title, filename string
		if err := rows.Scan(&title, &filename); err != nil {
			return Impact{}, err
		}
		im.Documents++
		if title == "" {
			title = filename
		}
		if len(im.Samples) < impactSamples {
			im.Samples = append(im.Samples, title)
		}
	}
	if err := rows.Err(); err != nil {
		return Impact{}, err
	}
	if !SeesTrash(p) {
		return im, nil
	}
	trash, targs := authz.Visible(p, "d", authz.InTrash)
	err = s.DB.R.QueryRowContext(ctx, "SELECT COUNT(DISTINCT did) FROM ("+usage(k, trash)+") WHERE vid IN (SELECT value FROM json_each(?))", append(targs, string(list))...).Scan(&im.InTrash) //nolint:gosec // table names come from a fixed map
	return im, err
}

// Rename changes a value's name. When another value already has the name
// (ignoring case) the two are merged and the surviving id is returned with
// merged true.
func (s *Service) Rename(ctx context.Context, p authz.Principal, kind string, id int64, name string) (newID int64, merged bool, err error) {
	k, err := lookup(kind)
	if err != nil {
		return 0, false, err
	}
	if !p.Admin() {
		return 0, false, ErrForbidden
	}
	written := name
	if name, err = cleanName(name); err != nil {
		return 0, false, err
	}
	newID = id
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		old, err := valueName(ctx, tx, k, id)
		if err != nil {
			return err
		}
		if err := checkReach(ctx, tx, p, k, id); err != nil {
			return err
		}
		// Saved as it stands, a name is not cleaned into one that another value has.
		if written == old {
			return nil
		}
		other, err := asWritten(ctx, tx, k, written, id)
		if errors.Is(err, sql.ErrNoRows) {
			other, err = db.Named(ctx, tx, k.table, name, id)
		}
		switch {
		case err == nil:
			var used bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM ("+usage(k, "1")+") WHERE vid = ?)", other).Scan(&used); err != nil { //nolint:gosec // table names come from a fixed map
				return err
			}
			// A name on no document is there to be taken.
			if used {
				if err := checkReach(ctx, tx, p, k, other); errors.Is(err, store.ErrNotFound) {
					return ErrNameUnusable
				} else if err != nil {
					return err
				}
			}
			newID, merged = other, true
			_, docs, err := s.merge(ctx, tx, p, kind, k, id, other, true)
			if err != nil {
				return err
			}
			return s.reindex(ctx, tx, docs)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if name == old {
			return nil
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+k.table+" SET name = ? WHERE id = ?", name, id); err != nil { //nolint:gosec // table names come from a fixed map
			return err
		}
		batch := store.NewBatch()
		if err := renameInHistory(ctx, tx, kind, batch, ref{id, old}, ref{id, name}); err != nil {
			return err
		}
		docs, err := affected(ctx, tx, k, id)
		if err != nil {
			return err
		}
		c := Change{Batch: batch, Kind: kind, Action: ActionRename, OldName: old, NewName: name, Documents: len(docs)}
		if err := s.record(ctx, tx, p, c, id, id); err != nil {
			return err
		}
		return s.reindex(ctx, tx, docs)
	})
	if err != nil {
		return 0, false, err
	}
	return newID, merged, nil
}

// Merge moves every document of from to into and removes from.
func (s *Service) Merge(ctx context.Context, p authz.Principal, kind string, from, into int64) error {
	_, err := s.MergeAll(ctx, p, kind, []int64{from}, into)
	return err
}

// MergeAll is Merge for several values, all of them or none. Each is recorded
// as a change of its own. It returns their names, in the order of from.
func (s *Service) MergeAll(ctx context.Context, p authz.Principal, kind string, from []int64, into int64) ([]string, error) {
	if slices.Contains(from, into) {
		return nil, fmt.Errorf("taxonomy: cannot merge a value into itself")
	}
	return s.removeAll(ctx, p, kind, from, into)
}

// Delete removes a value; documents lose it (a tag or person is taken off, a
// sender or type is cleared).
func (s *Service) Delete(ctx context.Context, p authz.Principal, kind string, id int64) error {
	_, err := s.DeleteAll(ctx, p, kind, []int64{id})
	return err
}

// DeleteAll is Delete for several values, all of them or none. Each is recorded
// as a change of its own. It returns their names, in the order of ids.
func (s *Service) DeleteAll(ctx context.Context, p authz.Principal, kind string, ids []int64) ([]string, error) {
	return s.removeAll(ctx, p, kind, ids, 0)
}

func (s *Service) removeAll(ctx context.Context, p authz.Principal, kind string, ids []int64, into int64) ([]string, error) {
	k, err := lookup(kind)
	if err != nil {
		return nil, err
	}
	if !p.Admin() {
		return nil, ErrForbidden
	}
	names := make([]string, len(ids))
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var touched []int64
		for i, id := range ids {
			name, docs, err := s.merge(ctx, tx, p, kind, k, id, into, false)
			if err != nil {
				return err
			}
			names[i] = name
			touched = append(touched, docs...)
		}
		// Once per document, however many of its values went.
		slices.Sort(touched)
		return s.reindex(ctx, tx, slices.Compact(touched))
	})
	if err != nil {
		return nil, err
	}
	return names, nil
}

func (s *Service) reindex(ctx context.Context, tx *sql.Tx, docs []int64) error {
	if s.Reindex == nil || len(docs) == 0 {
		return nil
	}
	return s.Reindex(ctx, tx, docs)
}

func valueName(ctx context.Context, tx rowQuerier, k kindInfo, id int64) (string, error) {
	var name string
	err := tx.QueryRowContext(ctx, "SELECT name FROM "+k.table+" WHERE id = ?", id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.ErrNotFound
	}
	return name, err
}

// renameInHistory lets undoing an earlier change follow a value to its new
// self instead of bringing back a name that no longer exists.
func renameInHistory(ctx context.Context, tx *sql.Tx, kind, batch string, old, now ref) error {
	return store.Renamed(ctx, tx, historyField(kind), batch, old.id, old.name, now.id, now.name)
}

// merge moves documents from value from to value into (0 means delete: the
// documents just lose it), records history on every affected document and drops
// from. It returns from's name and those documents, whose search index the
// caller refreshes. It refuses a source, or a target not yet allowed by the
// caller, that checkReach refuses.
func (s *Service) merge(ctx context.Context, tx *sql.Tx, p authz.Principal, kind string, k kindInfo, from, into int64, allowed bool) (string, []int64, error) {
	fromName, err := valueName(ctx, tx, k, from)
	if err != nil {
		return "", nil, err
	}
	var intoName string
	if into != 0 {
		if intoName, err = valueName(ctx, tx, k, into); err != nil {
			return "", nil, err
		}
	}
	if err := checkReach(ctx, tx, p, k, from); err != nil {
		return "", nil, err
	}
	if into != 0 && !allowed {
		if err := checkReach(ctx, tx, p, k, into); err != nil {
			return "", nil, err
		}
	}
	docs, err := affected(ctx, tx, k, from)
	if err != nil {
		return "", nil, err
	}
	batch := store.NewBatch()
	// Before this merge's own entries, which must keep the old value to undo it.
	if into != 0 {
		if err := renameInHistory(ctx, tx, kind, batch, ref{from, fromName}, ref{into, intoName}); err != nil {
			return "", nil, err
		}
	}
	now := s.now()
	if err := logRemoval(ctx, tx, p, kind, k, batch, now.Unix(), ref{from, fromName}, ref{into, intoName}); err != nil {
		return "", nil, err
	}
	c := Change{Batch: batch, Kind: kind, Action: ActionDelete, OldName: fromName, Documents: len(docs)}
	if into != 0 {
		c.Action, c.NewName = ActionMerge, intoName
	}
	if err := s.record(ctx, tx, p, c, from, into); err != nil {
		return "", nil, err
	}
	if k.col == "" {
		if into != 0 {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO "+k.list.Join+" (document_id, "+k.list.Column+") SELECT document_id, ? FROM "+k.list.Join+" WHERE "+k.list.Column+" = ?", into, from); err != nil { //nolint:gosec // names come from a fixed map
				return "", nil, err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+k.list.Join+" WHERE "+k.list.Column+" = ?", from); err != nil { //nolint:gosec // names come from a fixed map
			return "", nil, err
		}
	} else {
		var target any
		if into != 0 {
			target = into
		}
		if _, err := tx.ExecContext(ctx, "UPDATE documents SET "+k.col+" = ? WHERE "+k.col+" = ?", target, from); err != nil { //nolint:gosec // table names come from a fixed map
			return "", nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET updated_at = ? WHERE id IN (SELECT document_id FROM history WHERE batch = ?)`, now.Unix(), batch); err != nil {
		return "", nil, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM "+k.table+" WHERE id = ?", from); err != nil { //nolint:gosec // table names come from a fixed map
		return "", nil, err
	}
	return fromName, docs, nil
}

// logRemoval writes the history entry of every document that from is taken off
// (into is zero for a delete), all carrying batch.
func logRemoval(ctx context.Context, tx *sql.Tx, p authz.Principal, kind string, k kindInfo, batch string, at int64, from, into ref) error {
	var user any
	if p.UserID != 0 {
		user = p.UserID
	}
	const insert = `INSERT INTO history (document_id, at, user_id, via_claude, field, old, new, batch, was_set) `
	if k.col != "" {
		var to any
		if into.id != 0 {
			to = into.json()
		}
		_, err := tx.ExecContext(ctx, insert+"SELECT id, ?, ?, ?, ?, ?, ?, ?, CASE WHEN set_by_person & ? <> 0 THEN 1 END FROM documents WHERE "+k.col+" = ?", //nolint:gosec // columns come from a fixed map
			at, user, p.ViaClaude, kind, from.byList(), to, batch, int64(k.bit), from.id)
		return err
	}
	docs, lists, err := listsWith(ctx, tx, k.list, from.id)
	if err != nil {
		return err
	}
	entries := make([][3]any, len(docs))
	for i, doc := range docs {
		after := []ref{}
		for _, v := range lists[doc] {
			if v.id != from.id {
				after = append(after, v)
			}
		}
		if into.id != 0 && !hasRef(lists[doc], into.id) {
			after = append(after, into)
		}
		entries[i] = [3]any{doc, strings.Replace(listJSON(lists[doc]), from.json(), from.byList(), 1), listJSON(after)}
	}
	rows, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, insert+`SELECT value ->> 0, ?, ?, ?, ?, value ->> 1, value ->> 2, ?,
		(SELECT CASE WHEN set_by_person & ? <> 0 THEN 1 END FROM documents WHERE id = value ->> 0) FROM json_each(?)`,
		at, user, p.ViaClaude, k.list.Field, batch, int64(k.bit), string(rows))
	return err
}

func affected(ctx context.Context, tx *sql.Tx, k kindInfo, id int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT did FROM ("+usage(k, "1=1")+") WHERE vid = ? ORDER BY did", id) //nolint:gosec // table names come from a fixed map
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var d int64
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type ref struct {
	id   int64
	name string
}

func (r ref) json() string {
	b, _ := json.Marshal(struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}{r.id, r.name})
	return string(b)
}

// byList is json marked as taken off a document by a change to the list, which
// undo must not count as a person's choice.
func (r ref) byList() string {
	return strings.TrimSuffix(r.json(), "}") + `,"by_list":true}`
}

// listsWith returns the documents carrying the value and the list of each.
func listsWith(ctx context.Context, tx *sql.Tx, l store.ListField, value int64) ([]int64, map[int64][]ref, error) {
	//nolint:gosec // names come from a fixed map, and the collation is a constant
	rows, err := tx.QueryContext(ctx, "SELECT j.document_id, v.id, v.name FROM "+l.Join+" j JOIN "+l.Table+" v ON v.id = j."+l.Column+
		" WHERE j.document_id IN (SELECT document_id FROM "+l.Join+" WHERE "+l.Column+" = ?) ORDER BY j.document_id, v.name COLLATE "+db.Natural, value)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var docs []int64
	lists := map[int64][]ref{}
	for rows.Next() {
		var doc int64
		var r ref
		if err := rows.Scan(&doc, &r.id, &r.name); err != nil {
			return nil, nil, err
		}
		if _, ok := lists[doc]; !ok {
			docs = append(docs, doc)
		}
		lists[doc] = append(lists[doc], r)
	}
	return docs, lists, rows.Err()
}

func hasRef(l []ref, id int64) bool {
	for _, r := range l {
		if r.id == id {
			return true
		}
	}
	return false
}

func listJSON(l []ref) string {
	parts := make([]string, len(l))
	for i, r := range l {
		parts[i] = r.json()
	}
	return "[" + strings.Join(parts, ",") + "]"
}
