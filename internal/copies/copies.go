// Package copies keeps the pairs of papers that look like two scans of one, and
// the papers that wait unfiled until a person has said which scan to keep.
//
// A pair is finding while its suggestion is not settled, then open, then
// answered, or gone when one of its papers left before the answer. It hangs on
// one of the two, which waits if it is not filed yet. A paper waits while
// documents.held is set, whatever its status and step say.
//
// What queues a job does so in the caller's transaction: wake the queue after
// the commit.
package copies

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/query"
)

const (
	live = `state IN ('finding', 'open')`
	// busy holds while a job that would read or file the document d is queued or
	// running. An embed job does not count: it ends without filing.
	busy = `EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state IN ('queued', 'running') AND j.kind IN ('extract', 'ocr', 'classify'))`

	// ByAI is true of a history entry h that Archive wrote as it filed or
	// reprocessed the paper. One by a person whose account is gone has no user either.
	ByAI = `(h.user_id IS NULL AND h.user_gone = 0 AND h.via_claude = 0
		AND h.field NOT IN ('created', 'reread', 'reclassify', 'settled', 'copy', 'unsure'))`
	// filing is true of a history entry h with which its paper was filed: by the
	// AI, by a person who confirmed it, or by an answer that gave it what was filed
	// on another scan.
	filing = `(h.field = 'confirmed' AND h.undone_at IS NULL
		OR h.field = 'copy' AND h.undone_at IS NULL AND h.new ->> '$.filed' = 1
		OR ` + ByAI + `)`
)

// Pair is an open question: two papers, which of them came in first, and the one
// the question hangs on.
type Pair struct {
	ID, Old, New, Asks int64
	Look               *api.CopyLook
}

// Found records that the papers asks and other look alike, hanging the question
// on asks, unless the two already have a pair in any state.
func Found(ctx context.Context, tx *sql.Tx, asks, other int64, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO copy_pairs (old_id, new_id, asks_id, state, created_at)
		SELECT o.id, n.id, ?, 'finding', ? FROM documents o, documents n
		WHERE o.id IN (?, ?) AND n.id IN (?, ?) AND (o.created_at, o.id) < (n.created_at, n.id)
		ON CONFLICT (old_id, new_id) DO NOTHING`, asks, now.Unix(), asks, other, asks, other)
	return err
}

// Filed reports whether the paper has been filed before: it is ready, or the AI
// has filed it, or a person has confirmed it, or it asks about what was filed, or
// it took over what was filed on another scan. The status alone does not tell,
// since reading it again sets it back.
func Filed(ctx context.Context, q db.Queryer, doc int64) (bool, error) {
	var filed bool
	err := q.QueryRowContext(ctx, `SELECT status = 'ready'
		OR status = 'needs_look' AND NOT `+query.Held("d")+` AND (doubt = 1 OR step IN ('date', 'sender', 'collection'))
		OR EXISTS (SELECT 1 FROM history h WHERE h.document_id = d.id AND `+filing+`)
		FROM documents d WHERE d.id = ?`, doc).Scan(&filed)
	return filed, err
}

// FiledSince reports whether the paper was filed after the history entry, by the
// AI, a person or an answer.
func FiledSince(ctx context.Context, q db.Queryer, doc, entry int64) (bool, error) {
	var filed bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history h WHERE h.document_id = ? AND h.id > ? AND `+filing+`)`, doc, entry).Scan(&filed)
	return filed, err
}

// Eligible reports whether the two papers may be asked about: both are out of
// the Trash, the owner of the newer one sees the older, and somebody may answer.
func Eligible(ctx context.Context, q db.Queryer, a, b int64) (bool, error) {
	var older, owner int64
	err := q.QueryRowContext(ctx, `SELECT o.id, n.owner_id FROM documents o, documents n
		WHERE o.id IN (?, ?) AND n.id IN (?, ?) AND (o.created_at, o.id) < (n.created_at, n.id)
		AND o.trashed_at IS NULL AND n.trashed_at IS NULL`, a, b, a, b).Scan(&older, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// An owner who is gone or disabled sees only their own documents.
	p, err := auth.PrincipalIn(ctx, q, owner)
	switch {
	case errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound):
		p = authz.Principal{UserID: owner}
	case err != nil:
		return false, err
	case !p.Has(authz.View):
		return false, nil
	}
	if n, err := sees(ctx, q, p, older); err != nil || n == 0 {
		return false, err
	}

	users, err := activeUsers(ctx, q)
	if err != nil {
		return false, err
	}
	for _, id := range users {
		p, err := auth.PrincipalIn(ctx, q, id)
		if err != nil {
			return false, err
		}
		if !p.Has(authz.View | authz.Edit | authz.Trash) {
			continue
		}
		if n, err := sees(ctx, q, p, a, b); err != nil || n == 2 {
			return err == nil, err
		}
	}
	return false, nil
}

// sees counts which of the live documents p sees.
func sees(ctx context.Context, q db.Queryer, p authz.Principal, ids ...int64) (n int, err error) {
	visible, args := authz.Visible(p, "d", authz.Live)
	in := "?"
	all := []any{ids[0]}
	for _, id := range ids[1:] {
		in += ", ?"
		all = append(all, id)
	}
	err = q.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE d.id IN ("+in+") AND "+visible, append(all, args...)...).Scan(&n)
	return n, err
}

// SeenWith reports whether every active user who sees doc also sees other, and
// goes on doing so: the rules may yet file a doc that waits for them where
// others read it. Both are out of the Trash.
func SeenWith(ctx context.Context, q db.Queryer, doc, other int64) (bool, error) {
	var opens bool
	if err := q.QueryRowContext(ctx, `SELECT d.awaiting_rules > o.awaiting_rules FROM documents d, documents o WHERE d.id = ? AND o.id = ?`, doc, other).
		Scan(&opens); err != nil || opens {
		return false, err
	}
	users, err := activeUsers(ctx, q)
	if err != nil {
		return false, err
	}
	for _, id := range users {
		p, err := auth.PrincipalIn(ctx, q, id)
		if err != nil {
			return false, err
		}
		if !p.Has(authz.View) {
			continue
		}
		if n, err := sees(ctx, q, p, doc); err != nil {
			return false, err
		} else if n == 0 {
			continue
		}
		if n, err := sees(ctx, q, p, other); err != nil || n == 0 {
			return false, err
		}
	}
	return true, nil
}

func activeUsers(ctx context.Context, q db.Queryer) ([]int64, error) {
	return column(ctx, q, `SELECT id FROM users WHERE disabled = 0 ORDER BY id`)
}

// column reads a query of ids, closing the rows before the caller asks more of
// its transaction.
func column(ctx context.Context, q db.Queryer, stmt string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, stmt, args...)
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
	return out, rows.Err()
}

// MayAnswer reports whether p may answer the pair.
func MayAnswer(ctx context.Context, q db.Queryer, p authz.Principal, pair int64) (bool, error) {
	cond, args := query.MayAnswer(p, "cp")
	var may bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM copy_pairs cp WHERE cp.id = ? AND "+cond+")",
		append([]any{pair}, args...)...).Scan(&may)
	return may, err
}

// Asked is the oldest open question hanging on the paper that p may answer, nil
// when there is none.
func Asked(ctx context.Context, q db.Queryer, p authz.Principal, doc int64) (*Pair, error) {
	cond, args := query.MayAnswer(p, "cp")
	var pair Pair
	var look sql.NullString
	err := q.QueryRowContext(ctx, `SELECT cp.id, cp.old_id, cp.new_id, cp.asks_id, cp.look FROM copy_pairs cp
		WHERE cp.asks_id = ? AND cp.`+live+` AND cp.state = 'open' AND `+cond+`
		AND NOT EXISTS (SELECT 1 FROM documents t WHERE t.id IN (cp.old_id, cp.new_id) AND t.trashed_at IS NOT NULL)
		ORDER BY cp.created_at, cp.id LIMIT 1`, append([]any{doc}, args...)...).
		Scan(&pair.ID, &pair.Old, &pair.New, &pair.Asks, &look)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if look.Valid {
		if err := json.Unmarshal([]byte(look.String), &pair.Look); err != nil {
			return nil, err
		}
	}
	return &pair, nil
}

// Hold makes the paper wait for the answer: unfiled, shown as needing a look,
// and with nothing queued that would file it. A queued classify job is ended, not
// deleted: Release carries on what it holds.
func Hold(ctx context.Context, tx *sql.Tx, doc int64, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET held = 1, status = 'needs_look', step = 'copy', reason = '', ai_blocked = 0, updated_at = ?
		WHERE id = ?`, now.Unix(), doc); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'done', updated_at = ? WHERE document_id = ? AND state = 'queued' AND kind = 'classify'`,
		now.Unix(), doc); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE document_id = ? AND state = 'queued' AND kind IN ('extract', 'ocr')`, doc)
	return err
}

// Release sends a paper that waited on to be filed. It does nothing while a
// question still hangs on it, while it is in the Trash, or if it was not waiting.
func Release(ctx context.Context, tx *sql.Tx, doc int64, now time.Time) error {
	res, err := tx.ExecContext(ctx, `UPDATE documents SET held = 0, status = 'processing', step = 'classifying', reason = '', ai_blocked = 0, updated_at = ?
		WHERE id = ? AND held = 1 AND trashed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM copy_pairs WHERE asks_id = documents.id AND `+live+`)`, now.Unix(), doc)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	return queueFiling(ctx, tx, doc)
}

// queueFiling queues the job that files the paper, unless one that reads or
// files it is queued or running. It carries what the last one did, so that pages
// given up on stay known.
func queueFiling(ctx context.Context, tx *sql.Tx, doc int64) error {
	var already bool
	if err := tx.QueryRowContext(ctx, `SELECT `+busy+` FROM documents d WHERE d.id = ?`, doc).Scan(&already); err != nil || already {
		return err
	}
	var payload any
	var last string
	err := tx.QueryRowContext(ctx, `SELECT json_remove(payload, '$.waiting_since') FROM jobs
		WHERE document_id = ? AND kind = 'classify' ORDER BY id DESC LIMIT 1`, doc).Scan(&last)
	switch {
	case err == nil:
		payload = json.RawMessage(last)
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	_, err = jobs.NewQueue(nil).Enqueue(ctx, tx, doc, "classify", payload)
	return err
}

// Left is called when the paper was put in the Trash: its questions are gone,
// and whoever waited only for them is filed.
func Left(ctx context.Context, tx *sql.Tx, doc int64, now time.Time) error {
	const its = live + ` AND (old_id = ?1 OR new_id = ?1)`
	asked, err := column(ctx, tx, `SELECT DISTINCT asks_id FROM copy_pairs WHERE `+its, doc)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET state = 'gone' WHERE `+its, doc); err != nil {
		return err
	}
	for _, id := range asked {
		if err := Release(ctx, tx, id, now); err != nil {
			return err
		}
	}
	return nil
}

// Back is called when the paper was taken out of the Trash by hand. An answer
// that had dropped it counts as keeping both, and a question that went when it
// left is asked again, unless it went because the two were told apart.
func Back(ctx context.Context, tx *sql.Tx, doc int64, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET answer = 'both', undo = NULL
		WHERE state = 'answered' AND (answer = 'new' AND old_id = ?1 OR answer = 'old' AND new_id = ?1)`, doc); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM dropped_scans WHERE dropped_id = ?`, doc); err != nil {
		return err
	}
	if err := Reopen(ctx, tx, doc); err != nil {
		return err
	}
	return Release(ctx, tx, doc, now)
}

// Reopen asks again the questions that went when the paper left, now that it is
// back, but none that went because the two were told apart, nor one whose other
// paper is still away. What is asked again is a person's to answer.
func Reopen(ctx context.Context, tx *sql.Tx, doc int64) error {
	gone, err := column(ctx, tx, `SELECT id FROM copy_pairs WHERE state = 'gone' AND look ->> '$.apart' IS NOT 1 AND (old_id = ?1 OR new_id = ?1)`, doc)
	if err != nil {
		return err
	}
	for _, id := range gone {
		ok, err := EligiblePair(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET state = CASE WHEN look IS NULL THEN 'finding' ELSE 'open' END, untried = 0 WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// EligiblePair is Eligible of the two papers of a pair. An answer asks it too,
// since access can change before the next sweep ends the question.
func EligiblePair(ctx context.Context, tx *sql.Tx, pair int64) (bool, error) {
	var a, b int64
	if err := tx.QueryRowContext(ctx, `SELECT old_id, new_id FROM copy_pairs WHERE id = ?`, pair).Scan(&a, &b); err != nil {
		return false, err
	}
	return Eligible(ctx, tx, a, b)
}

// Sweep puts right what changed around the pairs: a question that may no longer
// be asked goes, a paper with none left is filed, one whose status was written
// over gets it back, and one left with no job to file it gets one.
func Sweep(ctx context.Context, tx *sql.Tx, now time.Time) error {
	pairs, err := column(ctx, tx, `SELECT id FROM copy_pairs WHERE `+live)
	if err != nil {
		return err
	}
	for _, id := range pairs {
		ok, err := EligiblePair(ctx, tx, id)
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET state = 'gone' WHERE id = ?`, id); err != nil {
			return err
		}
	}

	held, err := column(ctx, tx, `SELECT id FROM documents d WHERE `+query.Held("d"))
	if err != nil {
		return err
	}
	for _, id := range held {
		if err := Release(ctx, tx, id, now); err != nil {
			return err
		}
	}

	//nolint:gosec // built from constants and query.Held
	if _, err := tx.ExecContext(ctx, `UPDATE documents AS d SET status = 'needs_look', step = 'copy', reason = '', ai_blocked = 0, updated_at = ?
		WHERE `+query.Held("d")+` AND d.trashed_at IS NULL
		AND (d.status <> 'needs_look' OR d.step <> 'copy' OR d.reason <> '' OR d.ai_blocked <> 0)
		AND EXISTS (SELECT 1 FROM copy_pairs cp WHERE cp.asks_id = d.id AND cp.state = 'open')
		AND NOT `+busy, now.Unix()); err != nil {
		return err
	}

	// A job is marked done only after its work returns, so a paper released in
	// between found one that was not going to file it.
	stranded, err := column(ctx, tx, `SELECT id FROM documents d WHERE NOT `+query.Held("d")+` AND d.status = 'processing' AND d.trashed_at IS NULL
		AND d.id IN (SELECT old_id FROM copy_pairs UNION SELECT new_id FROM copy_pairs)
		AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state IN ('queued', 'running'))`)
	if err != nil {
		return err
	}
	for _, id := range stranded {
		if err := queueFiling(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// Viewers lists the active users who see the live paper doc.
func Viewers(ctx context.Context, q db.Queryer, doc int64) ([]int64, error) {
	users, err := activeUsers(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, id := range users {
		p, err := auth.PrincipalIn(ctx, q, id)
		if err != nil {
			return nil, err
		}
		if !p.Has(authz.View) {
			continue
		}
		n, err := sees(ctx, q, p, doc)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

// OwnerMayAnswer reports whether whoever added the newer paper of the pair could
// answer it. One who is gone or disabled could not.
func OwnerMayAnswer(ctx context.Context, q db.Queryer, pair int64) (bool, error) {
	var owner int64
	if err := q.QueryRowContext(ctx, `SELECT n.owner_id FROM copy_pairs cp JOIN documents n ON n.id = cp.new_id WHERE cp.id = ?`, pair).Scan(&owner); err != nil {
		return false, err
	}
	p, err := auth.PrincipalIn(ctx, q, owner)
	switch {
	case errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return MayAnswer(ctx, q, p, pair)
}
