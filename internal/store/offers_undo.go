package store

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/rossetv/archive/internal/authz"
)

// OffersUndo reports whether a document's history would offer p the undo of any
// of these entries. The caller keeps to entries of documents p may see.
func (s *Store) OffersUndo(ctx context.Context, p authz.Principal, entries []int64) (bool, error) {
	open, err := s.stillOpen(ctx, p, entries)
	if err != nil {
		return false, err
	}
	for _, h := range open {
		log, err := readLog(ctx, s.db.R, h.doc)
		if err != nil {
			return false, err
		}
		i := slices.IndexFunc(log.entries, func(l logged) bool { return l.id == h.id })
		if i >= 0 && log.refuse(p, log.entries[i]) == nil {
			return true, nil
		}
	}
	return false, nil
}

type openEntry struct{ id, doc int64 }

// stillOpen keeps, of the entries, those not undone whose document is where their
// undo wants it and which p has the right to undo. One query for all of them, so
// that a change with none left costs no reading of histories.
func (s *Store) stillOpen(ctx context.Context, p authz.Principal, entries []int64) ([]openEntry, error) {
	ids, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT h.id, h.document_id
		FROM json_each(?) j CROSS JOIN history h ON h.id = j.value CROSS JOIN documents d ON d.id = h.document_id
		WHERE h.undone_at IS NULL AND (d.trashed_at IS NOT NULL) = (h.field = ?) AND IIF(h.field = ?, ?, ?)
		ORDER BY j.key`, string(ids), fieldTrash, fieldTrash, p.Has(authz.Restore), p.Has(authz.Edit))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []openEntry
	for rows.Next() {
		var h openEntry
		if err := rows.Scan(&h.id, &h.doc); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
