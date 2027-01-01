package classify

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
)

// FileUnread applies the collection rules to the documents not yet read, once,
// when the database asks for it, in one transaction.
func FileUnread(ctx context.Context, d *db.DB, now time.Time) error {
	rules, err := collections.Load(ctx, d)
	if errors.Is(err, collections.ErrNoDefault) {
		return nil // nowhere to file them yet: asked again at the next start
	}
	if err != nil {
		return err
	}
	return d.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = 'upgrade.file_unread'`)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n == 0 {
			return err
		}
		// A person's choice, a finished document and one the model has read all stay.
		rows, err := tx.QueryContext(ctx, `SELECT d.id, d.collection_id, d.received_at_address, d.owner_id FROM documents d
			WHERE d.awaiting_rules = 0 AND d.set_by_person & ? = 0 AND d.status <> 'ready' AND d.step NOT IN ('filing', 'date', 'sender')
				AND NOT EXISTS (SELECT 1 FROM history h WHERE h.document_id = d.id AND (h.field = 'collection'
					OR (h.user_id IS NULL AND h.via_claude = 0 AND h.field NOT IN ('created', 'reread', 'reclassify', 'settled', 'copy', 'unsure'))))`,
			int64(FieldCollection))
		if err != nil {
			return err
		}
		type unread struct {
			id, collection int64
			doc            collections.Doc
		}
		var all []unread
		for rows.Next() {
			var s unread
			if err := rows.Scan(&s.id, &s.collection, &s.doc.ReceivedAt, &s.doc.BroughtBy); err != nil {
				_ = rows.Close()
				return err
			}
			all = append(all, s)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, s := range all {
			if to := rules.Resolve(s.doc, nil); to != rules.Default && to != s.collection {
				if _, err := tx.ExecContext(ctx, `UPDATE documents SET collection_id = ?, updated_at = ? WHERE id = ?`, to, now.Unix(), s.id); err != nil {
					return err
				}
			}
			// After the move: moving a waiting document ends its wait.
			if len(rules.Candidates(s.doc)) > 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE documents SET awaiting_rules = 1, updated_at = ? WHERE id = ?`, now.Unix(), s.id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
