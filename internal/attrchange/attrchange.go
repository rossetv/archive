// Package attrchange makes, edits, turns on and off, deletes, merges and undoes
// the attributes themselves. Each operation is one transaction. Work on the
// values of an attribute is in internal/taxonomy.
package attrchange

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/store"
)

// Service changes attributes. Only DB is required.
type Service struct {
	DB  *db.DB
	Now func() time.Time
	// Client is what a rule is checked with: a nil client and no error means
	// there is none, and the attribute is saved without a verdict.
	Client func(ctx context.Context) (client *ai.Client, model string, err error)
	// Changed is called once a change to what is on, a name or a rule is
	// committed.
	Changed func()
}

// Refusal is a change that cannot be made as things stand. It wraps
// store.ErrInvalid.
type Refusal struct {
	Message string
	why     string // "" for the general answer
}

func (r *Refusal) Error() string { return r.Message }

// Text is what a person is told.
func (r *Refusal) Text() string { return r.Message }

// Why is what Undoable says of a change whose undo is refused so.
func (r *Refusal) Why() string { return cmp.Or(r.why, whyNever) }

// Unwrap makes a Refusal a store.ErrInvalid.
func (r *Refusal) Unwrap() error { return store.ErrInvalid }

func refuse(format string, args ...any) error {
	return &Refusal{Message: fmt.Sprintf(format, args...)}
}

// ImpactError is returned, with nothing changed, by a delete that was not
// confirmed: it is what the documents would lose.
type ImpactError struct {
	Key, Name string
	Impact    Impact
}

func (e *ImpactError) Error() string { return "the delete was not confirmed" }

// Impact is what deleting an attribute takes, as the principal sees it.
// Documents are the live ones that lose its value and InTrash those in Trash,
// Samples a few of the former by title, and Values the names or accounts that
// go with it. NamesAccounts is set for Sender while an account is named after
// its sender, and would show only its ID.
type Impact struct {
	Documents, InTrash int
	Samples            []string
	Values             int
	NamesAccounts      bool
}

// MergeImpact is how many documents the principal may see carry an attribute,
// and how many of those the one it would be merged into too. NamesAccounts is
// as in Impact.
type MergeImpact struct {
	Documents, Both int
	NamesAccounts   bool
}

// Attribute is an attribute as Settings shows it. Documents is how many of the
// principal's live documents carry it and Advice the verdict on its rule, nil
// while there is none. Values are Origin's two, digital first.
type Attribute struct {
	attributes.Attribute
	Documents int
	Advice    *rulecheck.Advice
	Values    []Value
	// RuleEdited: the rule was changed since the attribute was added or last
	// turned on, so filed documents may hold what an older rule said.
	RuleEdited bool
}

// Value is one name of an attribute's list.
type Value struct {
	ID   int64
	Name string
}

// Overview is every attribute that is not deleted, in order. On of at most Most
// are on, Filed is how many live documents the principal sees, and PutBack
// holds the ready-made ones that can be put back.
type Overview struct {
	Attributes      []Attribute
	On, Most, Filed int
	PutBack         []attributes.Attribute
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Committed tells what listens that a change to what is on, a name or a rule
// is committed. Only a caller of UndoIn or UndoEditsIn needs it.
func (s *Service) Committed() { s.changed() }

func (s *Service) changed() {
	if s.Changed != nil {
		s.Changed()
	}
}

func admin(p authz.Principal) error {
	if !p.Admin() {
		return store.ErrForbidden
	}
	return nil
}

func seesEverything(p authz.Principal) bool { return p.AllCollections && p.Has(authz.View) }

// SeesTrash reports whether p may be told what the Trash holds.
func SeesTrash(p authz.Principal) bool {
	return p.Has(authz.Trash) || p.Has(authz.Restore) || p.Has(authz.EmptyTrash)
}

const onlyWhoSeesAll = "Only somebody who sees every collection can delete or merge an attribute."

// find is the attribute with the key, which must not be deleted.
func find(set attributes.Set, key string) (attributes.Attribute, error) {
	a, ok := set.ByKey(key)
	if !ok || a.DeletedAt != 0 {
		return a, store.ErrNotFound
	}
	return a, nil
}

func countOn(set attributes.Set) int {
	n := 0
	for _, a := range set {
		if a.On() {
			n++
		}
	}
	return n
}

// puttable reports whether a ready-made attribute can be put back: it is
// deleted and no longer to be undone.
func (s *Service) puttable(a attributes.Attribute) bool {
	return a.Builtin != "" && a.DeletedAt != 0 &&
		(a.ClearedAt != 0 || s.now().Sub(time.Unix(a.DeletedAt, 0)) > limits.AttributeUndo)
}

// Overview lists the attributes as Settings shows them.
func (s *Service) Overview(ctx context.Context, p authz.Principal) (Overview, error) {
	out := Overview{Most: limits.AttributesOn, Attributes: []Attribute{}, PutBack: []attributes.Attribute{}}
	if err := admin(p); err != nil {
		return out, err
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return out, err
	}
	out.On = countOn(set)
	for _, a := range set {
		if s.puttable(a) {
			out.PutBack = append(out.PutBack, a)
		}
		if a.DeletedAt != 0 {
			continue
		}
		shown, err := s.shown(ctx, p, a)
		if err != nil {
			return out, err
		}
		out.Attributes = append(out.Attributes, shown)
	}
	scope, args := authz.Visible(p, "d", authz.Live)
	err = s.DB.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+scope, args...).Scan(&out.Filed) //nolint:gosec // the condition is authz's
	return out, err
}

// Get is one attribute of Overview.
func (s *Service) Get(ctx context.Context, p authz.Principal, key string) (Attribute, error) {
	if err := admin(p); err != nil {
		return Attribute{}, err
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return Attribute{}, err
	}
	a, err := find(set, key)
	if err != nil {
		return Attribute{}, err
	}
	return s.shown(ctx, p, a)
}

func (s *Service) shown(ctx context.Context, p authz.Principal, a attributes.Attribute) (Attribute, error) {
	out := Attribute{Attribute: a}
	scope, args := authz.Visible(p, "d", authz.Live)
	err := s.DB.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+scope+" AND d.id IN ("+carriers(a)+")", args...).Scan(&out.Documents) //nolint:gosec // conditions are fixed text
	if err != nil {
		return out, err
	}
	if a.ByArchive() {
		out.Values, err = originValues(ctx, s.DB.R, a.ID)
		return out, err
	}
	// A change older than the history kept is forgotten, and with it that the rule was edited.
	if err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM attribute_changes c
		WHERE c.attribute_id = ?1 AND c.action = 'edit' AND c.undone_at IS NULL AND json_extract(c.new, '$.rule') IS NOT NULL
		AND c.id > COALESCE((SELECT MAX(f.id) FROM attribute_changes f WHERE f.attribute_id = ?1 AND f.undone_at IS NULL
			AND (f.action IN ('add', 'put_back') OR f.action = 'edit' AND json_extract(f.new, '$.on'))), 0))`, a.ID).Scan(&out.RuleEdited); err != nil {
		return out, err
	}
	advice, err := rulecheck.ForAttribute(ctx, s.DB, draft(a))
	if err == nil && advice.Verdict != "" {
		out.Advice = &advice
	}
	return out, err
}

// originValues are the values that stand for born digital and for scanned, as
// the household calls them.
func originValues(ctx context.Context, q db.Queryer, attribute int64) ([]Value, error) {
	rows, err := q.QueryContext(ctx, `SELECT v.id, v.name FROM origin_values o JOIN attribute_values v ON v.id = o.value_id AND v.attribute_id = ?
		ORDER BY o.which`, attribute)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Value
	for rows.Next() {
		var v Value
		if err := rows.Scan(&v.ID, &v.Name); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

func draft(a attributes.Attribute) rulecheck.Draft {
	return rulecheck.Draft{Key: a.Key, Name: a.Name, Kind: a.Kind, Rule: a.Rule}
}

// checkWait is how long Claude is kept waiting for a verdict.
const checkWait = time.Minute

// check asks the AI about the attribute's rule for a change made through Claude,
// who is given the verdict; a page asks for its own. The attribute is saved
// already, so nothing that goes wrong here undoes it.
func (s *Service) check(ctx context.Context, p authz.Principal, key string) {
	if !p.ViaClaude || s.Client == nil || key == "origin" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, checkWait)
	defer cancel()
	err := func() error {
		set, err := attributes.Load(ctx, s.DB.R)
		if err != nil {
			return err
		}
		a, err := find(set, key)
		if err != nil {
			return err
		}
		c, model, err := s.Client(ctx)
		if err != nil {
			return err
		}
		_, err = rulecheck.CheckAttribute(ctx, s.DB, c, model, draft(a))
		return err
	}()
	if err != nil && !errors.Is(err, rulecheck.ErrNotReady) {
		slog.WarnContext(ctx, "attrchange: check a rule", "attribute", key, "err", err)
	}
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

func ids(ctx context.Context, q db.Queryer, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// reindex writes again the search details of every document that carries a.
func reindex(ctx context.Context, tx *sql.Tx, a attributes.Attribute) error {
	docs, err := ids(ctx, tx, carriers(a))
	if err != nil {
		return err
	}
	return store.Reindex(ctx, tx, docs)
}

const impactSamples = 3

// Impact is what deleting the attribute would take.
func (s *Service) Impact(ctx context.Context, p authz.Principal, key string) (Impact, error) {
	if err := admin(p); err != nil {
		return Impact{}, err
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return Impact{}, err
	}
	a, err := find(set, key)
	if err != nil {
		return Impact{}, err
	}
	return impact(ctx, s.DB.R, p, a)
}

type querier interface {
	db.Queryer
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func impact(ctx context.Context, q querier, p authz.Principal, a attributes.Attribute) (Impact, error) {
	out := Impact{Samples: []string{}}
	scope, args := authz.Visible(p, "d", authz.Live)
	held := " AND d.id IN (" + carriers(a) + ")"
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+scope+held, args...).Scan(&out.Documents); err != nil { //nolint:gosec // conditions are fixed text
		return out, err
	}
	rows, err := q.QueryContext(ctx, fmt.Sprintf("SELECT COALESCE(NULLIF(d.title, ''), d.filename, '') FROM documents d WHERE %s%s ORDER BY d.updated_at DESC, d.id DESC LIMIT %d", scope, held, impactSamples), args...)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var title string
		if err := rows.Scan(&title); err != nil {
			return out, err
		}
		out.Samples = append(out.Samples, title)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	if SeesTrash(p) {
		trash, targs := authz.Visible(p, "d", authz.InTrash)
		if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+trash+held, targs...).Scan(&out.InTrash); err != nil { //nolint:gosec // conditions are fixed text
			return out, err
		}
	}
	if out.NamesAccounts, err = namesAccounts(ctx, q, p, a); err != nil {
		return out, err
	}
	source := a.Source()
	if source.Values == "" {
		return out, nil
	}
	if seesEverything(p) {
		return out, q.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+source.Values).Scan(&out.Values) //nolint:gosec // tables are fixed
	}
	err = q.QueryRowContext(ctx, "SELECT COUNT(DISTINCT u.value_id) FROM "+source.Links+" u JOIN documents d ON d.id = u.document_id WHERE "+scope, args...).Scan(&out.Values) //nolint:gosec // conditions are fixed text
	return out, err
}

// namesAccounts reports whether a is Sender and an account is named after it.
func namesAccounts(ctx context.Context, q querier, p authz.Principal, a attributes.Attribute) (bool, error) {
	if a.Builtin != "sender" {
		return false, nil
	}
	var named bool
	scope, args := authz.Visible(p, "d", authz.Live)
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM document_values j JOIN documents d ON d.id = j.document_id
		JOIN attribute_values v ON v.id = j.value_id JOIN attributes a ON a.id = j.attribute_id
		WHERE a.kind = 'id' AND a.deleted_at IS NULL AND v.own_name = '' AND d.sender_id IS NOT NULL AND `+scope+`)`, args...).Scan(&named) //nolint:gosec // conditions are fixed text
	return named, err
}

// MergeImpact is what merging the attribute into another would meet.
func (s *Service) MergeImpact(ctx context.Context, p authz.Principal, key, into string) (MergeImpact, error) {
	var out MergeImpact
	if err := admin(p); err != nil {
		return out, err
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return out, err
	}
	from, to, err := mergeable(p, set, key, into)
	if err != nil {
		return out, err
	}
	query := "SELECT COUNT(*), COUNT(CASE WHEN id IN (" + carriers(to) + ") THEN 1 END) FROM documents WHERE id IN (" + carriers(from) + ")" //nolint:gosec // conditions are fixed text
	if !SeesTrash(p) {
		query += " AND trashed_at IS NULL"
	}
	if err := s.DB.R.QueryRowContext(ctx, query).Scan(&out.Documents, &out.Both); err != nil {
		return out, err
	}
	out.NamesAccounts, err = namesAccounts(ctx, s.DB.R, p, from)
	return out, err
}

// Change is one recorded change to an attribute. Action is "add", "edit",
// "delete", "merge", "put_back" or "undo". Name and Into are what the attribute,
// and for a merge the kept one, were called then. Old and New hold what an edit
// changed.
type Change struct {
	Batch     string
	At        time.Time
	UserID    int64
	Who       string
	ViaClaude bool
	Action    string
	Key, Name string
	IntoKey   string
	Into      string
	Documents int
	Undone    bool
	// CanUndo is whether an undo is to be offered; a later change may still
	// refuse it.
	CanUndo  bool
	Old, New Patch
}

type entry struct {
	Change
	id, attribute, into int64
}

const selectChange = `SELECT c.id, c.batch, c.at, COALESCE(c.user_id, 0), COALESCE(NULLIF(u.name, ''), u.email, ''), c.via_claude, c.action,
	c.attribute_id, a.key, c.name, COALESCE(c.into_id, 0), COALESCE(i.key, ''), COALESCE(c.into_name, ''), c.documents, c.undone_at IS NOT NULL,
	a.cleared_at IS NOT NULL, COALESCE(c.old, '{}'), COALESCE(c.new, '{}')
	FROM attribute_changes c JOIN attributes a ON a.id = c.attribute_id
	LEFT JOIN attributes i ON i.id = c.into_id LEFT JOIN users u ON u.id = c.user_id `

func (s *Service) scanChange(row interface{ Scan(...any) error }) (entry, error) {
	var e entry
	var at int64
	var cleared bool
	var old, new string
	if err := row.Scan(&e.id, &e.Batch, &at, &e.UserID, &e.Who, &e.ViaClaude, &e.Action, &e.attribute, &e.Key, &e.Name,
		&e.into, &e.IntoKey, &e.Into, &e.Documents, &e.Undone, &cleared, &old, &new); err != nil {
		return e, err
	}
	e.At = time.Unix(at, 0)
	e.CanUndo = !e.Undone && e.Action != actionUndo && !cleared && s.now().Sub(e.At) <= limits.AttributeUndo
	return e, errors.Join(json.Unmarshal([]byte(old), &e.Old), json.Unmarshal([]byte(new), &e.New))
}

// Changes lists what Claude changed in attributes, or what people did, newest
// first. Unless p sees everything, only those p made. limit <= 0 means no limit.
// The records of undos are left out: the change taken back says it was.
func (s *Service) Changes(ctx context.Context, p authz.Principal, claude bool, limit int) ([]Change, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = -1
	}
	rows, err := s.DB.R.QueryContext(ctx, selectChange+`WHERE (? OR c.user_id = ?) AND c.via_claude = ? AND c.action <> 'undo' ORDER BY c.id DESC LIMIT ?`,
		seesEverything(p), p.UserID, claude, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Change{}
	for rows.Next() {
		e, err := s.scanChange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e.Change)
	}
	return out, rows.Err()
}

// CountByClaude counts the changes to attributes, undos included, that Claude
// has made for the user since the given time.
func (s *Service) CountByClaude(ctx context.Context, userID int64, since time.Time) (int, error) {
	var n int
	err := s.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM attribute_changes WHERE user_id = ? AND via_claude = 1 AND at >= ?`,
		userID, since.Unix()).Scan(&n)
	return n, err
}

const (
	actionAdd     = "add"
	actionEdit    = "edit"
	actionDelete  = "delete"
	actionMerge   = "merge"
	actionPutBack = "put_back"
	actionUndo    = "undo"
)

// record writes a change made by p, inside its own transaction. into is nil but
// for a merge.
func (s *Service) record(ctx context.Context, tx *sql.Tx, p authz.Principal, batch, action string, a attributes.Attribute, into *attributes.Attribute, documents int, old, new *Patch) error {
	var user, intoID, intoName, was, is any
	if p.UserID != 0 {
		user = p.UserID
	}
	if into != nil {
		intoID, intoName = into.ID, into.Name
	}
	for _, v := range []struct {
		patch *Patch
		to    *any
	}{{old, &was}, {new, &is}} {
		if v.patch == nil {
			continue
		}
		b, err := json.Marshal(v.patch)
		if err != nil {
			return err
		}
		*v.to = string(b)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO attribute_changes (batch, at, user_id, via_claude, action, attribute_id, into_id, name, into_name, old, new, documents)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, batch, s.now().Unix(), user, p.ViaClaude, action, a.ID, intoID, a.Name, intoName, was, is, documents)
	return err
}

// onKeys lists the attributes that are on.
func onKeys(set attributes.Set) []string {
	var keys []string
	for _, a := range set {
		if a.On() {
			keys = append(keys, a.Key)
		}
	}
	slices.Sort(keys)
	return keys
}

// write runs one operation in a transaction, with the attributes as they stand
// at its start.
func (s *Service) write(ctx context.Context, p authz.Principal, do func(*sql.Tx, attributes.Set) error) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		recheck, err := Watch(ctx, tx)
		if err != nil {
			return err
		}
		set, err := attributes.Load(ctx, tx)
		if err != nil {
			return err
		}
		if err := do(tx, set); err != nil {
			return err
		}
		return recheck()
	})
}

// Watch notes which attributes are on. What it returns, called in the same
// transaction after the changes, makes due again the rules that depend on that.
func Watch(ctx context.Context, tx *sql.Tx) (func() error, error) {
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return nil, err
	}
	on := onKeys(set)
	return func() error {
		after, err := attributes.Load(ctx, tx)
		if err != nil || slices.Equal(on, onKeys(after)) {
			return err
		}
		return rulecheck.Recheck(ctx, tx)
	}, nil
}
