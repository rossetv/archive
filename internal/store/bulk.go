package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
)

// patchFor turns a bulk edit op into the single-document edit it repeats.
func (e *editor) patchFor(req api.BulkRequest) (api.PatchRequest, error) {
	var r api.PatchRequest
	v := req.Value
	named := v != nil && (v.ID != 0 || v.Name != "")
	switch req.Op {
	case "add_tag":
		if !named {
			return r, invalid("add_tag needs a value")
		}
		r.AddTags = []api.SetRef{*v}
	case "remove_tag":
		if !named {
			return r, invalid("remove_tag needs a value")
		}
		id := v.ID
		if id == 0 {
			err := e.tx.QueryRowContext(e.ctx, "SELECT id FROM tags WHERE name = ?", v.Name).Scan(&id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return r, err
			}
		}
		r.RemoveTags = []int64{id}
	case "set_type", "set_sender", "set_person":
		ref := &api.SetRef{}
		if v != nil {
			ref = v
		}
		switch req.Op {
		case "set_type":
			r.Type = ref
		case "set_sender":
			r.Sender = ref
		default:
			r.Person = ref
		}
	case "set_collection":
		if v == nil || v.ID == 0 {
			return r, invalid("set_collection needs a collection id")
		}
		r.Collection = &v.ID
	default:
		return r, invalid("unknown bulk op %q", req.Op)
	}
	return r, nil
}

func newBatch() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Bulk applies one operation to many documents in a single transaction and
// returns the batch id to undo it with. At most limit ids are accepted
// (limits.WebBulkCap when limit is not above zero). Ids that are missing, out of
// scope, or not live are skipped and not counted, as are documents the
// operation would not change; a bad value fails the whole call and changes
// nothing.
func (s *Store) Bulk(ctx context.Context, p authz.Principal, req api.BulkRequest, limit int) (api.BulkResponse, error) {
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
	out := api.BulkResponse{Batch: newBatch()}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		out.Count = 0
		e := s.newEditor(ctx, tx, p, out.Batch)
		var patch api.PatchRequest
		if req.Op != "trash" {
			var err error
			if patch, err = e.patchFor(req); err != nil {
				return err
			}
		}
		for _, id := range ids {
			var changed bool
			var err error
			if req.Op == "trash" {
				if err = e.moveToTrash(id); err == nil {
					changed, err = true, e.log(id, fieldTrash, nil, jsonString("trashed"))
				}
			} else {
				changed, err = e.edit(id, patch)
			}
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if changed {
				out.Count++
			}
		}
		return nil
	})
	return out, err
}

// UndoBatch reverses what a bulk call did, skipping documents whose change a
// later edit replaced or that p cannot see, and returns how many it restored.
func (s *Store) UndoBatch(ctx context.Context, p authz.Principal, batch string) (api.BulkResponse, error) {
	if !p.Has(authz.View) {
		return api.BulkResponse{}, ErrNotFound
	}
	out := api.BulkResponse{Batch: batch}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		out.Count = 0
		rs, err := tx.QueryContext(ctx, "SELECT id FROM history WHERE batch = ? AND undone_at IS NULL ORDER BY id DESC", batch)
		if err != nil {
			return err
		}
		var hids []int64
		for rs.Next() {
			var id int64
			if err := rs.Scan(&id); err != nil {
				_ = rs.Close()
				return err
			}
			hids = append(hids, id)
		}
		if err := rs.Close(); err != nil {
			return err
		}
		e := s.newEditor(ctx, tx, p, "")
		for _, h := range hids {
			_, err := e.undoRow(h)
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
				continue
			}
			if err != nil {
				return err
			}
			out.Count++
		}
		return nil
	})
	if err == nil {
		s.wake()
	}
	return out, err
}
