package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

// moveToTrash trashes one live document p may see, as the caller's own act.
func (e *editor) moveToTrash(id int64) error {
	if _, err := e.load(id, authz.Live); err != nil {
		return err
	}
	var by any
	if e.p.UserID != 0 {
		by = e.p.UserID
	}
	_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET trashed_at = ?, trashed_by = ?, trashed_via_claude = ?, updated_at = ? WHERE id = ?",
		e.now, by, e.p.ViaClaude, e.now, id)
	if err != nil {
		return err
	}
	return e.log(id, fieldTrash, nil, jsonString("trashed"))
}

// MoveToTrash puts a live document in the Trash; Restore brings it back.
func (s *Store) MoveToTrash(ctx context.Context, p authz.Principal, id int64) error {
	if err := need(p, authz.Trash); err != nil {
		return err
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error { return s.newEditor(ctx, tx, p, "").moveToTrash(id) })
}

// untrash takes a document out of the Trash, makes the jobs that waited for
// that due and uses up its history's record of the trashing, so that undoing
// that cannot reverse a later one.
func (e *editor) untrash(id int64) error {
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET trashed_at = NULL, trashed_by = NULL, trashed_via_claude = 0, updated_at = ? WHERE id = ?",
		e.now, id); err != nil {
		return err
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET undone_at = ? WHERE document_id = ? AND field = ? AND undone_at IS NULL",
		e.now, id, fieldTrash); err != nil {
		return err
	}
	return jobs.Unpark(e.ctx, e.tx, id)
}

func (s *Store) wake() {
	if s.Wake != nil {
		s.Wake()
	}
}

// Restore takes a document out of the Trash.
func (s *Store) Restore(ctx context.Context, p authz.Principal, id int64) error {
	if err := need(p, authz.Restore); err != nil {
		return err
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		e := s.newEditor(ctx, tx, p, "")
		d, err := e.load(id, authz.InTrash)
		if err != nil {
			return err
		}
		return e.restore(d, fieldTrash, sql.NullString{})
	})
	if err == nil {
		s.wake()
	}
	return err
}

// deleteForever removes a trashed document and its search rows and
// embeddings. Its blobs stay for the orphan sweep.
func (e *editor) deleteForever(id int64) error {
	if _, err := e.load(id, authz.InTrash); err != nil {
		return err
	}
	if err := search.Remove(e.ctx, e.tx, id); err != nil {
		return err
	}
	_, err := e.tx.ExecContext(e.ctx, "DELETE FROM documents WHERE id = ?", id)
	return err
}

// DeleteForever deletes a trashed document for good. stepUp says the caller
// verified and consumed a step-up grant for delete_forever:<id>.
func (s *Store) DeleteForever(ctx context.Context, p authz.Principal, id int64, stepUp bool) error {
	if err := need(p, authz.EmptyTrash); err != nil {
		return err
	}
	if p.ViaClaude || !stepUp {
		return ErrForbidden
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error { return s.newEditor(ctx, tx, p, "").deleteForever(id) })
}

// trashMark sums up what p's Trash holds: how many documents, the latest time
// one arrived and the latest history entry of a move. Times are whole seconds,
// so the entry tells apart what arrived within one.
type trashMark struct{ count, at, entry int64 }

func (m trashMark) String() string { return fmt.Sprintf("%d.%d.%d", m.count, m.at, m.entry) }

// covers reports that now holds nothing that m did not.
func (m trashMark) covers(now trashMark) bool {
	return now.count <= m.count && now.at <= m.at && now.entry <= m.entry
}

func readTrashMark(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, p authz.Principal) (m trashMark, err error) {
	vis, args := authz.Visible(p, "d", authz.InTrash)
	//nolint:gosec // vis is built by authz.Visible
	err = q.QueryRowContext(ctx, `SELECT COUNT(DISTINCT d.id), COALESCE(MAX(d.trashed_at), 0), COALESCE(MAX(h.id), 0)
		FROM documents d LEFT JOIN history h ON h.document_id = d.id AND h.field = ? AND h.undone_at IS NULL
		WHERE `+vis, append([]any{fieldTrash}, args...)...).Scan(&m.count, &m.at, &m.entry)
	return m, err
}

// TrashMark is what EmptyTrash takes to delete only what a listing of the Trash
// showed. Read it before the listing.
func (s *Store) TrashMark(ctx context.Context, p authz.Principal) (string, error) {
	if !canSeeTrash(p) {
		return "", ErrForbidden
	}
	m, err := readTrashMark(ctx, s.db.R, p)
	return m.String(), err
}

// TrashGrewError refuses to empty a Trash that holds more than was listed.
type TrashGrewError struct{ Now int64 }

func (e *TrashGrewError) Error() string {
	return fmt.Sprintf("more has come into the Trash since it was listed, so nothing was deleted. It now holds %d. Reload the page to see them.", e.Now)
}

// EmptyTrash deletes for good every trashed document p may see and returns
// how many. seen is the TrashMark of what the person was shown; with more in
// the Trash than that, nothing is deleted. stepUp says the caller verified and
// consumed a step-up grant for empty_trash.
func (s *Store) EmptyTrash(ctx context.Context, p authz.Principal, seen string, stepUp bool) (int, error) {
	if err := need(p, authz.EmptyTrash); err != nil {
		return 0, err
	}
	if p.ViaClaude || !stepUp {
		return 0, ErrForbidden
	}
	// A mark that cannot be read stays zero, which covers only an empty Trash.
	var shown trashMark
	if _, err := fmt.Sscanf(seen, "%d.%d.%d", &shown.count, &shown.at, &shown.entry); err != nil {
		shown = trashMark{}
	}
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		now, err := readTrashMark(ctx, tx, p)
		if err != nil {
			return err
		}
		if !shown.covers(now) {
			return &TrashGrewError{Now: now.count}
		}
		vis, args := authz.Visible(p, "d", authz.InTrash)
		//nolint:gosec // vis is built by authz.Visible
		rs, err := tx.QueryContext(ctx, "SELECT d.id FROM documents d WHERE "+vis+" ORDER BY d.id", args...)
		if err != nil {
			return err
		}
		var ids []int64
		for rs.Next() {
			var id int64
			if err := rs.Scan(&id); err != nil {
				_ = rs.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rs.Close(); err != nil {
			return err
		}
		e := s.newEditor(ctx, tx, p, "")
		for _, id := range ids {
			if err := e.deleteForever(id); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// TrashPage lists up to limit trashed documents p may see, latest first, from
// where cursor ends, and returns the cursor of the next page, empty on the
// last. The cursor names the last row listed, so restoring documents between
// pages moves no other past it.
func (s *Store) TrashPage(ctx context.Context, p authz.Principal, cursor string, limit int) (api.TrashResponse, string, error) {
	out := api.TrashResponse{Documents: []api.TrashRow{}}
	if !canSeeTrash(p) {
		return out, "", ErrForbidden
	}
	after, err := query.DecodeCursor(cursor)
	if err != nil {
		return out, "", invalid("bad cursor")
	}
	where, args := query.Where(p, query.Filter{Which: authz.InTrash}, "d", query.FacetNone)
	if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents d WHERE "+where, args...).Scan(&out.Total); err != nil { //nolint:gosec // where is built by query.Where
		return out, "", err
	}
	if after != nil {
		at, err := strconv.ParseInt(after.Key, 10, 64)
		if err != nil {
			return out, "", invalid("this cursor is no longer valid; list the Trash again without a cursor")
		}
		where += " AND (d.trashed_at, d.id) < (?, ?)"
		args = append(args, at, after.ID)
	}
	//nolint:gosec // where is built by query.Where
	q := `SELECT d.id, d.title, d.doc_date, d.sender_id, s.name, d.type_id, t.name,
		d.mime, d.trashed_at, d.trashed_via_claude, COALESCE(NULLIF(u.name, ''), u.email, '')
		FROM documents d LEFT JOIN senders s ON s.id = d.sender_id LEFT JOIN types t ON t.id = d.type_id
		LEFT JOIN users u ON u.id = d.trashed_by
		WHERE ` + where + ` ORDER BY d.trashed_at DESC, d.id DESC LIMIT ?`
	rs, err := s.db.R.QueryContext(ctx, q, append(args, limit+1)...)
	if err != nil {
		return out, "", err
	}
	defer func() { _ = rs.Close() }()
	now := s.Now()
	next, last := "", query.Cursor{}
	for rs.Next() {
		var (
			r            api.TrashRow
			date         sql.NullString
			sID, tID     sql.NullInt64
			sName, tName sql.NullString
			mime         string
			trashed      int64
			viaClaude    bool
		)
		if err := rs.Scan(&r.ID, &r.Title, &date, &sID, &sName, &tID, &tName, &mime, &trashed, &viaClaude, &r.MovedBy); err != nil {
			return out, "", err
		}
		if len(out.Documents) == limit {
			next = last.Encode()
			break
		}
		if r.MovedBy == "" && !viaClaude {
			r.MovedBy = "a removed user"
		}
		r.Date, r.Sender, r.Type = date.String, ref(sID, sName), ref(tID, tName)
		r.Photo, r.ByClaude, r.MovedAt = strings.HasPrefix(mime, "image/"), viaClaude, stamp(trashed)
		if !viaClaude {
			left := time.Unix(trashed, 0).Add(limits.TrashRetention).Sub(now)
			days := max(int((left+24*time.Hour-1)/(24*time.Hour)), 0)
			r.DaysLeft = &days
		}
		last = query.Cursor{Key: strconv.FormatInt(trashed, 10), ID: r.ID}
		out.Documents = append(out.Documents, r)
	}
	return out, next, rs.Err()
}
