package store

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/money"
)

// patchFor turns a bulk edit op into the single-document edit it repeats.
func (e *editor) patchFor(req api.BulkRequest) (api.PatchRequest, error) {
	var r api.PatchRequest
	v := req.Value
	named := v != nil && (v.ID != 0 || v.Name != "")
	if req.Change != nil && req.Op != "set_value" {
		return r, invalid("%s takes no change", req.Op)
	}
	switch req.Op {
	case "add_tag":
		if !named {
			return r, invalid("add_tag needs a value")
		}
		r.AddTags = []api.SetRef{*v}
	case "add_people":
		if !named {
			return r, invalid("add_people needs a value")
		}
		r.AddPeople = []api.SetRef{*v}
	case "remove_tag", "remove_people":
		if !named {
			return r, invalid("%s needs a value", req.Op)
		}
		list, into := "tags", &r.RemoveTags
		if req.Op == "remove_people" {
			list, into = "person", &r.RemovePeople
		}
		a, err := e.builtin(list)
		if err != nil {
			return r, err
		}
		id, err := e.idOf(a, *v)
		if err != nil {
			return r, err
		}
		*into = []int64{id}
	case "set_type", "set_sender":
		ref := &api.SetRef{}
		if v != nil {
			ref = v
		}
		if req.Op == "set_type" {
			r.Type = ref
		} else {
			r.Sender = ref
		}
	case "set_collection":
		if v == nil || v.ID == 0 {
			return r, invalid("set_collection needs a collection id")
		}
		r.Collection = &v.ID
	case "set_value", "add_value", "remove_value":
		return e.patchValue(req)
	default:
		return r, invalid("unknown bulk op %q", req.Op)
	}
	return r, nil
}

// idOf is the id of the value ref means, 0 for a name that no value goes by.
func (e *editor) idOf(a attributes.Attribute, ref api.SetRef) (int64, error) {
	if ref.ID != 0 {
		return ref.ID, nil
	}
	id, err := attributes.Find(e.ctx, e.tx, a, ref.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// patchValue is patchFor of the ops that name their attribute.
func (e *editor) patchValue(req api.BulkRequest) (api.PatchRequest, error) {
	var r api.PatchRequest
	a, err := e.usableKey(req.Attribute)
	if err != nil {
		return r, err
	}
	if req.Op == "set_value" && HoldsDetail(a) {
		if req.Change == nil || req.Value != nil {
			return r, invalid("set_value on “%s” takes a change, not a value", a.Name)
		}
		r.Attributes = map[string]api.AttributeChange{a.Key: *req.Change}
		return r, CheckChange(a, *req.Change)
	}
	if req.Change != nil {
		return r, invalid("%s on “%s” takes a value, not a change", req.Op, a.Name)
	}
	// What else can be done to several documents is what can be done with today's
	// sender, type, people and tags.
	want := attributes.Several
	if req.Op == "set_value" {
		want = attributes.One
	}
	if a.Kind != want {
		return r, invalid("%s cannot be used on “%s”", req.Op, a.Name)
	}
	ref := api.SetRef{}
	if req.Value != nil {
		ref = *req.Value
	}
	if req.Op != "set_value" && ref.ID == 0 && ref.Name == "" {
		return r, invalid("%s needs a value", req.Op)
	}
	var remove []int64
	if req.Op == "remove_value" {
		id, err := e.idOf(a, ref)
		if err != nil {
			return r, err
		}
		remove = []int64{id}
	}
	switch {
	case a.Builtin == "sender":
		r.Sender = &ref
	case a.Builtin == "type":
		r.Type = &ref
	case a.Builtin == "person" && remove != nil:
		r.RemovePeople = remove
	case a.Builtin == "person":
		r.AddPeople = []api.SetRef{ref}
	case a.Builtin == "tag" && remove != nil:
		r.RemoveTags = remove
	case a.Builtin == "tag":
		r.AddTags = []api.SetRef{ref}
	default:
		c := api.AttributeChange{Remove: remove}
		if req.Op == "set_value" {
			c.Ref = &ref
		} else if remove == nil {
			c.Add = []api.SetRef{ref}
		}
		r.Attributes = map[string]api.AttributeChange{a.Key: c}
	}
	return r, nil
}

// NewBatch returns the id under which the history entries of one action are kept.
func NewBatch() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// HoldsDetail reports whether a holds one value that no list of names does: an
// account, a date, an amount or a text. The note is a field of its own.
func HoldsDetail(a attributes.Attribute) bool {
	switch a.Kind {
	case attributes.ID, attributes.Date, attributes.Amount, attributes.Text:
		return a.Builtin != "note"
	}
	return false
}

// uncovered reports whether a does not apply in the document's collection and
// the document holds nothing of it: nothing to change there by hand.
func (e *editor) uncovered(id int64, a attributes.Attribute) (bool, error) {
	d, err := e.load(id, authz.Live)
	if err != nil || a.Applies(d.collection) {
		return false, err
	}
	var held bool
	// The condition outside, so that it reaches the index of the one document.
	err = e.tx.QueryRowContext(e.ctx, "SELECT EXISTS (SELECT 1 FROM ("+carriers(a)+") WHERE document_id = ?)", id).Scan(&held) //nolint:gosec // carriers is fixed text and an id of ours
	return !held, err
}

// filling is the attribute that the op puts something into, none when it only
// takes off or clears.
func (e *editor) filling(req api.BulkRequest, patch api.PatchRequest) (a attributes.Attribute) {
	switch req.Op {
	case "set_value", "add_value", "add_tag", "add_people", "set_type", "set_sender":
	default:
		return a
	}
	if c := req.Change; c != nil {
		if clears(*c) {
			return a
		}
	} else if v := req.Value; v == nil || v.ID == 0 && strings.TrimSpace(v.Name) == "" {
		return a
	}
	for _, key := range append(named(patch), slices.Collect(maps.Keys(patch.Attributes))...) {
		a, _ = e.set.ByKey(key)
	}
	return a
}

// whyGone is said alike of a document that is missing, out of scope or in the
// Trash, so that it tells nobody which. The page puts "N are" before it.
const whyGone = "no longer here"

// Bulk applies one operation to many documents in a single transaction and
// returns the batch id to undo it with. At most limit ids are accepted
// (limits.WebBulkCap when limit is not above zero). Ids that are missing, out of
// scope, or not live are listed as skipped, all in the same words; documents the
// operation would not change are not counted; a bad value fails the whole call
// and changes nothing. A document whose collection the attribute does not cover
// is listed as skipped too.
func (s *Store) Bulk(ctx context.Context, p authz.Principal, req api.BulkRequest, limit int) (api.BulkResponse, error) {
	out, err := s.bulk(ctx, p, req, limit, nil)
	if err == nil {
		s.wake()
	}
	return out, err
}

// Replaced is what a change of an account, date, amount or text would take from
// documents: those that would lose what they hold, what each holds now, and the
// amount as it would be written.
type Replaced struct {
	IDs    []int64
	Was    []string
	Amount string
}

var errTried = errors.New("store: tried only")

// TryBulk says what the Bulk call of req would replace or clear, and writes nothing.
func (s *Store) TryBulk(ctx context.Context, p authz.Principal, req api.BulkRequest, limit int) (Replaced, error) {
	var out Replaced
	_, err := s.bulk(ctx, p, req, limit, func(e *editor) error {
		out = Replaced{}
		a, err := e.usableKey(req.Attribute)
		if err != nil {
			return err
		}
		rows, err := e.tx.QueryContext(e.ctx, "SELECT document_id, old, new FROM history WHERE batch = ? AND field = ? ORDER BY document_id", e.batch, a.Key)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			var old, now sql.NullString
			if err := rows.Scan(&id, &old, &now); err != nil {
				return err
			}
			if a.Kind == attributes.Amount && now.Valid {
				var v amountRef
				if err := json.Unmarshal([]byte(now.String), &v); err != nil {
					return err
				}
				out.Amount = money.Format(v.Amount, v.Currency)
			}
			// An ID added to the account a document is on takes nothing from it.
			var was, is nameRef
			same := a.Kind == attributes.ID && json.Unmarshal([]byte(old.String), &was) == nil &&
				json.Unmarshal([]byte(now.String), &is) == nil && was.ID == is.ID && was.Name == is.Name
			if old.Valid && !same {
				out.IDs, out.Was = append(out.IDs, id), append(out.Was, old.String)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return errTried
	})
	if errors.Is(err, errTried) {
		err = nil
	}
	return out, err
}

// bulk is Bulk that runs then in the same transaction, whose error undoes it all.
func (s *Store) bulk(ctx context.Context, p authz.Principal, req api.BulkRequest, limit int, then func(*editor) error) (api.BulkResponse, error) {
	perm := authz.Edit
	if req.Op == "trash" {
		perm = authz.Trash
	}
	if err := need(p, perm); err != nil {
		return api.BulkResponse{}, err
	}
	if limit <= 0 {
		limit = limits.WebBulkCap
	}
	if len(req.IDs) == 0 || len(req.IDs) > limit {
		return api.BulkResponse{}, invalid("between 1 and %d ids", limit)
	}
	ids := slices.Compact(slices.Sorted(slices.Values(req.IDs)))
	out := api.BulkResponse{Batch: NewBatch()}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		out.Count, out.Skipped = 0, nil
		e := s.newEditor(ctx, tx, p, out.Batch)
		e.bulk = true
		var patch api.PatchRequest
		if req.Op != "trash" {
			var err error
			if patch, err = e.patchFor(req); err != nil {
				return err
			}
			// Refused even when none of the documents is one to change.
			if err := e.usablePatch(patch); err != nil {
				return err
			}
		}
		filled := e.filling(req, patch)
		// An account picked, not typed: the documents on it stay as they are.
		var kept int64
		if req.Keep && filled.Kind == attributes.ID {
			for _, id := range idsOfChange(*req.Change) {
				var err error
				if kept, err = e.owner(filled, id); err != nil {
					return err
				}
			}
		}
		if c := req.Change; filled.Kind == attributes.Amount {
			_, code, err := readAmount(c.Amount.Figure, c.Amount.Currency)
			if err == nil && code == "" {
				code, err = e.sharedCurrency(filled, ids)
				patch.Attributes[filled.Key] = api.AttributeChange{Amount: &api.AmountValue{Figure: c.Amount.Figure, Currency: code}}
			}
			if err != nil {
				return err
			}
		}
		skip := func(id int64, why string) {
			out.Skipped = append(out.Skipped, api.SkippedDocument{ID: id, Why: why})
		}
		for _, id := range ids {
			var changed bool
			var err error
			if filled.ID != 0 {
				left, err := e.uncovered(id, filled)
				if errors.Is(err, ErrNotFound) {
					skip(id, whyGone)
					continue
				}
				if err != nil {
					return err
				}
				if left {
					skip(id, "in a collection “"+filled.Name+"” does not cover")
					continue
				}
			}
			if kept != 0 {
				cur, err := e.account(id, filled)
				if err != nil {
					return err
				}
				if cur.ID == kept {
					// Picking it again still says that a guess of it is right.
					d, err := e.load(id, authz.Live)
					if err != nil {
						return err
					}
					if err := e.answer(d, filled.Key); err != nil {
						return err
					}
					continue
				}
			}
			if req.Op == "trash" {
				err = e.moveToTrash(id)
				changed = err == nil
			} else {
				changed, err = e.edit(id, patch)
			}
			if errors.Is(err, ErrNotFound) {
				skip(id, whyGone)
				continue
			}
			if errors.Is(err, refusedWaitingPair) {
				skip(id, WhyWaitingPair)
				continue
			}
			if err != nil {
				return err
			}
			if changed {
				out.Count++
			}
		}
		if then != nil {
			return then(e)
		}
		return nil
	})
	return out, err
}

// Skipped is a document a batch undo left as it is, and why.
type Skipped struct {
	ID  int64
	Why string
}

// UndoBatch reverses what a bulk call did, skipping documents whose change a
// later edit replaced or that p cannot see, and returns how many it restored.
func (s *Store) UndoBatch(ctx context.Context, p authz.Principal, batch string) (api.BulkResponse, error) {
	out, _, err := s.UndoBatchSkips(ctx, p, batch)
	return out, err
}

// UndoBatchSkips is UndoBatch that also lists the documents it left, by id. One
// p cannot see is listed, as not found, only when p made the change. A trashed
// document someone has since restored is listed too. The batch it answers with is
// the undo's own where Claude's undo is recorded, so that it can be undone.
// The documents in except keep what the batch gave them, and are not listed.
func (s *Store) UndoBatchSkips(ctx context.Context, p authz.Principal, batch string, except ...int64) (api.BulkResponse, []Skipped, error) {
	if !p.Has(authz.View) {
		return api.BulkResponse{}, nil, ErrNotFound
	}
	var out api.BulkResponse
	var left []Skipped
	err := s.db.Write(ctx, func(tx *sql.Tx) (err error) {
		out, left, err = s.UndoBatchIn(ctx, tx, p, batch, except...)
		return err
	})
	if err == nil {
		s.wake()
	}
	return out, left, err
}

// UndoBatchIn is UndoBatchSkips in a transaction already open; the caller runs
// Committed after the commit.
func (s *Store) UndoBatchIn(ctx context.Context, tx *sql.Tx, p authz.Principal, batch string, except ...int64) (out api.BulkResponse, left []Skipped, err error) {
	if !p.Has(authz.View) {
		return out, nil, ErrNotFound
	}
	out.Batch = batch
	put := map[int64]bool{} // a document has one entry for each detail changed
	// A change to a list is undone as a whole, with the right to manage settings.
	var list bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM value_changes WHERE batch = ?1)
		OR EXISTS (SELECT 1 FROM attribute_changes WHERE batch = ?1)`, batch).Scan(&list); err != nil {
		return out, left, err
	}
	if list {
		return out, left, invalid("this is a change to a list, not to documents")
	}
	var run bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM reprocess_runs WHERE batch = ?)", batch).Scan(&run); err != nil {
		return out, left, err
	}
	if run {
		return out, left, invalid("this is a reprocessing, which is undone as a whole")
	}
	rs, err := tx.QueryContext(ctx, `SELECT id, document_id, field, COALESCE(user_id, 0), undone_at IS NOT NULL FROM history
		WHERE batch = ? AND (undone_at IS NULL OR field = ?) ORDER BY id DESC`, batch, fieldTrash)
	if err != nil {
		return out, left, err
	}
	type entry struct {
		id, doc, by int64
		field       string
		restored    bool
	}
	var entries []entry
	var open []int64
	for rs.Next() {
		var h entry
		if err := rs.Scan(&h.id, &h.doc, &h.field, &h.by, &h.restored); err != nil {
			_ = rs.Close()
			return out, left, err
		}
		if slices.Contains(except, h.doc) {
			continue
		}
		entries = append(entries, h)
		if !h.restored {
			open = append(open, h.id)
		}
	}
	if err := rs.Close(); err != nil {
		return out, left, err
	}
	e := s.newEditor(ctx, tx, p, NewBatch())
	// One that writes what cannot be written is refused whole.
	for _, h := range entries {
		if h.restored {
			continue
		}
		a, ok, err := e.attr(h.field)
		if err != nil {
			return out, left, err
		}
		if !ok || a.On() {
			continue
		}
		// The entry of one p does not hear of is left to undoRow, which
		// finds nothing there.
		if heard, err := e.hears(a); err != nil {
			return out, left, err
		} else if heard {
			return out, left, usable(a)
		}
	}
	record, err := e.records(open)
	if err != nil {
		return out, left, err
	}
	defer func() {
		if e.recorded {
			out.Batch = e.batch
		}
	}()
	for _, h := range entries {
		var why string
		// Restoring a document uses up the entry of its trashing.
		if h.restored {
			if why, err = e.restored(h.doc, h.by == p.UserID); err != nil {
				return out, left, err
			}
			if why != "" {
				left = append(left, Skipped{h.doc, why})
			}
			continue
		}
		_, err := e.undoEntry(h.id, record)
		switch {
		case err == nil:
			put[h.doc] = true
			continue
		case errors.Is(err, ErrInvalid):
			why = strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
		case errors.Is(err, ErrNotFound):
			if why, err = e.unreachable(h.doc, h.field, h.by == p.UserID); err != nil {
				return out, left, err
			}
		default:
			return out, left, err
		}
		if why != "" {
			left = append(left, Skipped{h.doc, why})
		}
	}
	out.Count = len(put)
	slices.SortFunc(left, func(a, b Skipped) int { return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Why, b.Why)) })
	left = slices.Compact(left)
	return out, left, nil
}

// unreachable says why the entry's document could not be loaded to undo it, or
// nothing when p may not hear of it.
func (e *editor) unreachable(doc int64, field string, own bool) (string, error) {
	// The Trash entry wants the document in the Trash, every other one out of it.
	other, why := authz.InTrash, "in the Trash"
	if field == fieldTrash {
		other, why = authz.Live, "no longer in the Trash"
	}
	_, err := e.load(doc, other)
	switch {
	case err == nil && (other == authz.Live || canSeeTrash(e.p)):
		return why, nil
	case err != nil && !errors.Is(err, ErrNotFound):
		return "", err
	case own:
		return "not found", nil
	}
	return "", nil
}

// restored is what a batch undo says of a document whose trashing was already
// taken back, or nothing when p may not hear of it.
func (e *editor) restored(doc int64, own bool) (string, error) {
	places := []authz.Which{authz.Live}
	if canSeeTrash(e.p) {
		places = append(places, authz.InTrash)
	}
	for _, which := range places {
		_, err := e.load(doc, which)
		if err == nil {
			if which == authz.InTrash {
				return "moved to the Trash again later", nil
			}
			return "already restored", nil
		}
		if !errors.Is(err, ErrNotFound) {
			return "", err
		}
	}
	if own {
		return "not found", nil
	}
	return "", nil
}
