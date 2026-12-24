package store

import (
	"context"
	"database/sql"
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

// ListAfterUndo is the list the entry's document would have in the entry's field,
// one of ListFields, were the entry undone now, as history records a list.
func (s *Store) ListAfterUndo(ctx context.Context, p authz.Principal, entry int64) (out sql.NullString, err error) {
	tx, err := s.db.R.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()
	var doc int64
	var field string
	var old, new sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT document_id, field, old, new FROM history WHERE id = ?", entry).Scan(&doc, &field, &old, &new); err != nil {
		return out, err
	}
	e, l := s.newEditor(ctx, tx, p, ""), ListFields[field]
	if old, err = e.ownList(l, doc, old, new); err != nil {
		return out, err
	}
	var list []nameRef
	if err := json.Unmarshal([]byte(old.String), &list); err != nil {
		return old, nil //nolint:nilerr // shown as recorded: its undo is refused
	}
	if list, err = e.followList(l, doc, list); err != nil {
		return out, err
	}
	b, err := json.Marshal(list)
	return sql.NullString{String: string(b), Valid: true}, err
}
