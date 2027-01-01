package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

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
	Blocked int    `json:"blocked"` // ai_blocked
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
		held, sees, err := heldFrom(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if held {
			if sees {
				// The answer drops a scan, so it takes the right to.
				if !p.Has(authz.Trash) {
					return invalid("It waits for someone who may move papers to the Trash to choose in Archive which scan to keep")
				}
				return invalid("Choose in Archive which scan to keep")
			}
			return invalid("this document does not need a look")
		}
		// Recorded as having none, or the next reading would ask for the date again.
		if d.status == "needs_look" && d.step == "date" && !d.date.Valid && !d.awaiting {
			if err := e.markReady(id); err != nil {
				return err
			}
			return e.noDate(d)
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
	// Only an answer files a paper that waits for one.
	var held bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT held FROM documents WHERE id = ?", id).Scan(&held); err != nil || held {
		return err
	}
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
	was, err := json.Marshal(confirmation{Step: d.step, Reason: d.reason, Doubt: d.doubt, Blocked: blocked})
	if err != nil {
		return err
	}
	if err := e.log(id, "confirmed", string(was), nil); err != nil {
		return err
	}
	var hid int64
	if err := e.tx.QueryRowContext(e.ctx, "SELECT MAX(id) FROM history WHERE document_id = ? AND field = 'confirmed'", id).Scan(&hid); err != nil {
		return err
	}
	if err := e.logKept(id, hid); err != nil {
		return err
	}
	return e.finish(d)
}

// keptMarks notes the added attributes that the answer of the entry By marked as
// set by a person, without changing them.
type keptMarks struct {
	By         int64   `json:"by"`
	Attributes []int64 `json:"attributes"`
	// DateGuessed says that the answer took the date off what is guessed.
	DateGuessed bool `json:"date_guessed,omitempty"`
}

// logKept notes under the entry hid the attributes the last edit kept as they were.
func (e *editor) logKept(doc, hid int64) error {
	if len(e.kept) == 0 {
		return nil
	}
	return e.logBookkeeping(doc, marshal(keptMarks{By: hid, Attributes: e.kept}).String, nil)
}

// remark takes off the marks that logKept noted under the entry hid, or with on
// puts them back. An attribute set by a person since stays marked, and its
// entries since then recall the mark as it is without the answer.
func (e *editor) remark(doc, hid int64, on bool) error {
	var raw string
	err := e.tx.QueryRowContext(e.ctx, "SELECT old FROM history WHERE document_id = ? AND field = ? AND new IS NULL AND old ->> 'by' = ?", doc, fieldSettled, hid).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var kept keptMarks
	if err := json.Unmarshal([]byte(raw), &kept); err != nil {
		return err
	}
	if kept.DateGuessed {
		if err := SetGuessRow(e.ctx, e.tx, doc, "date", !on); err != nil {
			return err
		}
	}
	set, err := e.attrs()
	if err != nil {
		return err
	}
	for _, a := range set {
		if !slices.Contains(kept.Attributes, a.ID) {
			continue
		}
		marked, err := e.markSince(doc, a.Key, hid, on)
		if err != nil {
			return err
		}
		if err := e.hand(doc, a.ID, marked); err != nil {
			return err
		}
	}
	return nil
}

// markSince is the mark a field has now if it was as marked says right after the
// entry hid. It goes through the entries since, and corrects what each recalls
// of the mark before it.
func (e *editor) markSince(doc int64, field string, hid int64, marked bool) (bool, error) {
	// Claude's undo is an entry too, made as the one it took back was undone. That
	// one still counts: undoing the undo brings its value back.
	const undid = "o.document_id = u.document_id AND o.field = u.field AND o.id < u.id AND u.via_claude = 1 AND o.undone_at = u.at"
	rows, err := e.tx.QueryContext(e.ctx, `SELECT u.id, instr(COALESCE(u.old, ''), '"by_list":true') > 0,
		COALESCE((SELECT MAX(o.id) FROM history o WHERE `+undid+`), 0)
		FROM history u WHERE u.document_id = ? AND u.field = ? AND u.id > ? AND (u.undone_at IS NULL OR EXISTS (
			SELECT 1 FROM history c WHERE c.document_id = u.document_id AND c.field = u.field AND c.id > u.id AND c.via_claude = 1 AND c.at = u.undone_at))
		ORDER BY u.id`, doc, field, hid)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	before := map[int64]bool{}
	var ids []int64
	for rows.Next() {
		var id, tookBack int64
		var settings bool
		if err := rows.Scan(&id, &settings, &tookBack); err != nil {
			return false, err
		}
		ids, before[id] = append(ids, id), marked
		if was, ok := before[tookBack]; ok {
			marked = was
		} else if !settings { // a change in Settings chose nothing for the document
			marked = true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	for _, id := range ids {
		if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET was_set = ?1 WHERE id = ?2 AND COALESCE(was_set, 0) <> ?1", before[id], id); err != nil {
			return false, err
		}
	}
	return marked, nil
}
