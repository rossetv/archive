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
// was waiting, and the added attributes the answer marked as set by a person
// without changing them.
type confirmation struct {
	Step    string  `json:"step"`
	Reason  string  `json:"reason"`
	Doubt   bool    `json:"doubt"`
	Blocked int     `json:"blocked"` // ai_blocked
	Marked  []int64 `json:"marked,omitempty"`
}

// Confirm settles a document waiting for a person by accepting it as it is,
// also one that could not be read.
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
		return s.confirm(e, d)
	})
	if err != nil {
		return api.DocumentResponse{}, err
	}
	if s.Wake != nil {
		s.Wake()
	}
	return s.Get(ctx, p, id)
}

// confirm settles d, loaded live in e's transaction.
func (s *Store) confirm(e *editor, d *docState) error {
	id := d.id
	if d.status != "needs_look" {
		return invalid("this document does not need a look")
	}
	// Settled like this, it would stay unshared with nobody asked to file it.
	if d.awaiting {
		return invalid("choose a collection first")
	}
	// A job still retrying the provider would file it over the confirmation.
	if d.reason == ReasonProviderDown {
		var retrying bool
		if err := e.tx.QueryRowContext(e.ctx, "SELECT EXISTS (SELECT 1 FROM jobs WHERE document_id = ? AND state IN ('queued', 'running'))", id).Scan(&retrying); err != nil {
			return err
		}
		if retrying {
			return invalid("Archive tries this again by itself; wait, or edit the details")
		}
	}
	// A file with no text may never have any, but not while a job is on it.
	var textless, reading bool
	var blocked int // 1: the AI stopped it; 2: filed with pages left to read
	if err := e.tx.QueryRowContext(e.ctx, `SELECT NOT EXISTS (SELECT 1 FROM pages WHERE document_id = d.id AND TRIM(text) <> ''),
		EXISTS (SELECT 1 FROM jobs WHERE document_id = d.id AND kind IN ('extract', 'ocr', 'classify') AND state IN ('queued', 'running')), d.ai_blocked
		FROM documents d WHERE d.id = ?`, id).Scan(&textless, &reading, &blocked); err != nil {
		return err
	}
	if textless && reading {
		return invalid("this document is still being read, so try again when that has finished")
	}
	if err := e.markReady(id); err != nil {
		return err
	}
	// Accepted as it is, so saving the AI settings no longer starts it again; one
	// the AI stopped still has to be indexed. With no text it stays marked, so
	// that a working AI connection still reads it.
	if blocked != 0 && !textless {
		if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET ai_blocked = 0 WHERE id = ?", id); err != nil {
			return err
		}
	}
	// One filed with pages left was indexed then.
	if blocked == 1 && !textless {
		if _, err := jobs.NewQueue(s.db).Enqueue(e.ctx, e.tx, id, embedKind, nil); err != nil {
			return err
		}
	}
	was, err := json.Marshal(confirmation{Step: d.step, Reason: d.reason, Doubt: d.doubt, Blocked: blocked, Marked: e.kept})
	if err != nil {
		return err
	}
	if err := e.log(id, "confirmed", string(was), nil); err != nil {
		return err
	}
	return e.finish(d)
}
