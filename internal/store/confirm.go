package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/jobs"
)

// embedKind is the pipeline's job that indexes a document for meaning search.
const embedKind = "embed"

// confirmation is what a confirmation's history entry keeps: why the document
// was waiting.
type confirmation struct {
	Step    string `json:"step"`
	Reason  string `json:"reason"`
	Doubt   bool   `json:"doubt"`
	Blocked bool   `json:"blocked"`
}

// Confirm settles a document waiting for a person by accepting it as it is.
// One that was never read is refused: there is nothing to accept.
func (s *Store) Confirm(ctx context.Context, p authz.Principal, id int64) (api.DocumentResponse, error) {
	if err := need(p, authz.Edit); err != nil {
		return api.DocumentResponse{}, err
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		e := s.newEditor(ctx, tx, p, "")
		d, err := e.load(id, authz.Live)
		if err != nil {
			return err
		}
		if d.status != "needs_look" {
			return invalid("this document does not need a look")
		}
		// Settled like this, it would stay unshared with nobody asked to file it.
		if d.awaiting {
			return invalid("choose a collection first")
		}
		var hasText bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pages WHERE document_id = ? AND TRIM(text) <> '')", id).Scan(&hasText); err != nil {
			return err
		}
		if !hasText {
			return invalid("this document has no text yet, so read it again instead")
		}
		if err := e.markReady(id); err != nil {
			return err
		}
		// Accepted as it is, so saving the AI settings no longer starts it again; it
		// still has to be indexed, which the AI never got to.
		res, err := tx.ExecContext(ctx, "UPDATE documents SET ai_blocked = 0 WHERE id = ? AND ai_blocked = 1", id)
		if err != nil {
			return err
		}
		blocked, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if blocked > 0 {
			if _, err := jobs.NewQueue(s.db).Enqueue(ctx, tx, id, embedKind, nil); err != nil {
				return err
			}
		}
		was, err := json.Marshal(confirmation{Step: d.step, Reason: d.reason, Doubt: d.doubt, Blocked: blocked > 0})
		if err != nil {
			return err
		}
		if err := e.log(id, "confirmed", string(was), nil); err != nil {
			return err
		}
		return e.finish(d)
	})
	if err != nil {
		return api.DocumentResponse{}, err
	}
	if s.Wake != nil {
		s.Wake()
	}
	return s.Get(ctx, p, id)
}
