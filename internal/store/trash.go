package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/copies"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

// WhyWaitingPair is why Claude may not move a scan to the Trash.
const WhyWaitingPair = "it is one of two scans waiting for a person to choose in Archive which to keep, so both stay until they have"

var refusedWaitingPair = invalid(WhyWaitingPair)

// claudeMayTrash keeps Claude from ending a question that is a person's to
// answer. With the other scan out of sight it may: a refusal would tell of it.
func (e *editor) claudeMayTrash(id int64) error {
	if !e.p.ViaClaude {
		return nil
	}
	seen, args := authz.Visible(e.p, "co", authz.Live)
	var waits bool
	//nolint:gosec // seen is built by authz.Visible
	if err := e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM copy_pairs cp JOIN documents co ON co.id = IIF(cp.old_id = ?, cp.new_id, cp.old_id)
		WHERE (cp.old_id = ? OR cp.new_id = ?) AND cp.state IN ('finding', 'open') AND `+seen+`)`, append([]any{id, id, id}, args...)...).Scan(&waits); err != nil {
		return err
	}
	if waits {
		return refusedWaitingPair
	}
	return nil
}

// claudeMayRestore keeps Claude from overruling a person's choice of scan:
// taking the one not kept out of the Trash would turn the answer into "both".
func (e *editor) claudeMayRestore(id int64) error {
	if !e.p.ViaClaude {
		return nil
	}
	var kept int64
	err := e.tx.QueryRowContext(e.ctx, `SELECT IIF(answer = 'new', new_id, old_id) FROM copy_pairs
		WHERE state = 'answered' AND (answer = 'new' AND old_id = ? OR answer = 'old' AND new_id = ?)`, id, id).Scan(&kept)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// With the kept one out of sight it may: a refusal would tell of it.
	places := []authz.Which{authz.Live}
	if canSeeTrash(e.p) {
		places = append(places, authz.InTrash)
	}
	for _, which := range places {
		switch _, err := e.load(kept, which); {
		case err == nil:
			return invalid("a person chose to keep the other scan of this paper, so only a person can put this one back, from the Trash in Archive")
		case !errors.Is(err, ErrNotFound):
			return err
		}
	}
	return nil
}

// moveToTrash trashes one live document p may see, as the caller's own act.
func (e *editor) moveToTrash(id int64) error {
	if _, err := e.load(id, authz.Live); err != nil {
		return err
	}
	if err := e.claudeMayTrash(id); err != nil {
		return err
	}
	if err := e.toTrash(id); err != nil {
		return err
	}
	if err := copies.Left(e.ctx, e.tx, id, time.Unix(e.now, 0)); err != nil {
		return err
	}
	return e.log(id, fieldTrash, nil, jsonString("trashed"))
}

// toTrash puts the document in the Trash as the caller's act, telling nobody.
func (e *editor) toTrash(id int64) error {
	var by any
	if e.p.UserID != 0 {
		by = e.p.UserID
	}
	_, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET trashed_at = ?, trashed_by = ?, trashed_via_claude = ?, agreed_at = NULL, agreed_by = NULL, updated_at = ? WHERE id = ?",
		e.now, by, e.p.ViaClaude, e.now, id)
	return err
}

// MoveToTrash puts a live document in the Trash; Restore brings it back.
func (s *Store) MoveToTrash(ctx context.Context, p authz.Principal, id int64) error {
	if err := need(p, authz.Trash); err != nil {
		return err
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error { return s.newEditor(ctx, tx, p, "").moveToTrash(id) })
	if err == nil {
		s.wake()
	}
	return err
}

// untrash takes a document out of the Trash, makes the jobs that waited for
// that due and uses up its history's record of the trashing, so that undoing
// that cannot reverse a later one.
func (e *editor) untrash(id int64) error {
	if err := e.claudeMayRestore(id); err != nil {
		return err
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE documents SET trashed_at = NULL, trashed_by = NULL, trashed_via_claude = 0, agreed_at = NULL, agreed_by = NULL, updated_at = ? WHERE id = ?",
		e.now, id); err != nil {
		return err
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET undone_at = ? WHERE document_id = ? AND field = ? AND undone_at IS NULL",
		e.now, id, fieldTrash); err != nil {
		return err
	}
	if err := jobs.Unpark(e.ctx, e.tx, id); err != nil {
		return err
	}
	return copies.Back(e.ctx, e.tx, id, time.Unix(e.now, 0))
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
		if err := e.restore(d, fieldTrash, sql.NullString{}); err != nil {
			return err
		}
		return e.log(id, fieldRestored, nil, nil)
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

// trashed returns the documents p sees in the Trash and their mark: a digest of
// each one's id and the time it was put there.
func trashed(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, p authz.Principal) (ids []int64, mark string, err error) {
	vis, args := authz.Visible(p, "d", authz.InTrash)
	//nolint:gosec // vis is built by authz.Visible
	rs, err := q.QueryContext(ctx, "SELECT d.id, d.trashed_at FROM documents d WHERE "+vis+" ORDER BY d.id", args...)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rs.Close() }()
	sum := sha256.New()
	var row [16]byte
	for rs.Next() {
		var id, at int64
		if err := rs.Scan(&id, &at); err != nil {
			return nil, "", err
		}
		ids = append(ids, id)
		binary.BigEndian.PutUint64(row[:8], uint64(id)) //nolint:gosec // only hashed
		binary.BigEndian.PutUint64(row[8:], uint64(at)) //nolint:gosec // only hashed
		sum.Write(row[:])
	}
	return ids, hex.EncodeToString(sum.Sum(nil)[:16]), rs.Err()
}

// TrashMark is what EmptyTrash takes to delete only what a listing of the Trash
// showed. Read it before the listing.
func (s *Store) TrashMark(ctx context.Context, p authz.Principal) (string, error) {
	if !canSeeTrash(p) {
		return "", ErrForbidden
	}
	_, mark, err := trashed(ctx, s.db.R, p)
	return mark, err
}

// TrashChangedError refuses to empty a Trash that no longer holds what was listed.
type TrashChangedError struct{ Now int }

func (e *TrashChangedError) Error() string {
	return fmt.Sprintf("nothing was deleted. Reload the page to see what the Trash holds now (%d), then empty it.", e.Now)
}

// EmptyTrash deletes for good every trashed document p may see and returns
// how many. seen is the TrashMark of what the person was shown; if the Trash
// holds other than that, nothing is deleted. stepUp says the caller verified and
// consumed a step-up grant for empty_trash.
func (s *Store) EmptyTrash(ctx context.Context, p authz.Principal, seen string, stepUp bool) (int, error) {
	if err := need(p, authz.EmptyTrash); err != nil {
		return 0, err
	}
	if p.ViaClaude || !stepUp {
		return 0, ErrForbidden
	}
	n := 0
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		n = 0
		ids, mark, err := trashed(ctx, tx, p)
		if err != nil {
			return err
		}
		if len(ids) > 0 && seen != mark {
			return &TrashChangedError{Now: len(ids)}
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

// Agree records that a person lets the documents Claude moved to the Trash go:
// each is deleted for good the retention from now. Only those p sees that nobody
// had agreed to are changed and returned, so an earlier agreement keeps its date
// and nothing is told of a document p may not see. Claude may never agree.
func (s *Store) Agree(ctx context.Context, p authz.Principal, ids []int64) (api.TrashAgreeResponse, error) {
	now := s.Now().Unix()
	var by any
	if p.UserID != 0 {
		by = p.UserID
	}
	done, err := s.answer(ctx, p, ids, "agreed_at = ?, agreed_by = ?", []any{now, by}, "IS NULL", now)
	out := api.TrashAgreeResponse{IDs: done}
	if len(done) > 0 {
		out.GoesAt = stamp(time.Unix(now, 0).Add(limits.TrashRetention).Unix())
	}
	return out, err
}

// AskAgain takes back a person's agreement, so that the documents wait for a
// person again. Claude may not: that is a person's answer to it.
func (s *Store) AskAgain(ctx context.Context, p authz.Principal, ids []int64) ([]int64, error) {
	return s.answer(ctx, p, ids, "agreed_at = NULL, agreed_by = NULL", nil, "IS NOT NULL", s.Now().Unix())
}

// answer applies set, in one statement, to those of ids that are Claude's in the
// Trash p sees and whose agreed_at passes is, and returns them in order.
func (s *Store) answer(ctx context.Context, p authz.Principal, ids []int64, set string, setArgs []any, is string, now int64) ([]int64, error) {
	if err := need(p, authz.Trash); err != nil {
		return nil, err
	}
	if p.ViaClaude {
		return nil, ErrForbidden
	}
	if len(ids) == 0 || len(ids) > maxTrash {
		return nil, invalid("send 1 to %d documents", maxTrash)
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	vis, visArgs := authz.Visible(p, "d", authz.InTrash)
	//nolint:gosec // set and is are fixed text, vis is built by authz.Visible
	q := "UPDATE documents SET " + set + `, updated_at = ? WHERE id IN (SELECT d.id FROM documents d
		WHERE d.id IN (SELECT value FROM json_each(?)) AND ` + vis + ` AND d.trashed_via_claude = 1 AND d.agreed_at ` + is + `) RETURNING id`
	args := append(append(append([]any{}, setArgs...), now, string(list)), visArgs...)
	out := []int64{}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		out = []int64{}
		rs, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rs.Close() }()
		for rs.Next() {
			var id int64
			if err := rs.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return errors.Join(rs.Err(), rs.Close())
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(out)
	return out, nil
}

// trashColumns are what trashMarks reads, of documents d joined by trashJoins.
const (
	trashColumns = `d.trashed_at, d.trashed_by, d.trashed_via_claude, COALESCE(NULLIF(u.name, ''), u.email, ''),
		d.agreed_at, COALESCE(NULLIF(a.name, ''), a.email, '')`
	trashJoins = ` LEFT JOIN users u ON u.id = d.trashed_by LEFT JOIN users a ON a.id = d.agreed_by`
)

type trashMarks struct {
	trashed, by, agreed sql.NullInt64
	viaClaude           bool
	movedBy, agreedBy   string
}

func (m *trashMarks) dest() []any {
	return []any{&m.trashed, &m.by, &m.viaClaude, &m.movedBy, &m.agreed, &m.agreedBy}
}

// move says what the marks of a trashed document tell, and when it goes: the
// zero time while Claude's move waits for a person.
func (m *trashMarks) move() (api.TrashMove, time.Time) {
	out := api.TrashMove{MovedBy: m.movedBy, MovedByID: m.by.Int64, ByClaude: m.viaClaude, MovedAt: stamp(m.trashed.Int64)}
	if out.MovedBy == "" && !m.viaClaude {
		out.MovedBy = "a removed user"
	}
	from := m.trashed
	if m.viaClaude {
		from = m.agreed
	}
	if m.agreed.Valid {
		out.AgreedAt, out.AgreedBy = stamp(m.agreed.Int64), m.agreedBy
	}
	if !from.Valid {
		return out, time.Time{}
	}
	goes := time.Unix(from.Int64, 0).Add(limits.TrashRetention)
	out.GoesAt = stamp(goes.Unix())
	return out, goes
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
	counts := "SELECT COUNT(*), COUNT(*) FILTER (WHERE d.trashed_via_claude = 1 AND d.agreed_at IS NULL) FROM documents d WHERE " + where
	if err := s.db.R.QueryRowContext(ctx, counts, args...).Scan(&out.Total, &out.Waiting); err != nil { //nolint:gosec // where is built by query.Where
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
		d.mime, d.collection_id, c.name, ` + trashColumns + `
		FROM documents d LEFT JOIN senders s ON s.id = d.sender_id LEFT JOIN types t ON t.id = d.type_id
		JOIN collections c ON c.id = d.collection_id` + trashJoins + `
		WHERE ` + where + ` ORDER BY d.trashed_at DESC, d.id DESC LIMIT ?`
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return out, "", err
	}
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
			m            trashMarks
		)
		dest := []any{&r.ID, &r.Title, &date, &sID, &sName, &tID, &tName, &mime, &r.Collection.ID, &r.Collection.Name}
		if err := rs.Scan(append(dest, m.dest()...)...); err != nil {
			return out, "", err
		}
		if len(out.Documents) == limit {
			next = last.Encode()
			break
		}
		if !query.SeesCollection(p, r.Collection.ID) {
			r.Collection = api.TrashFolder{Name: otherCollection}
		}
		r.Date = date.String
		if set.On("sender") {
			r.Sender = ref(sID, sName)
		}
		if set.On("type") {
			r.Type = ref(tID, tName)
		}
		r.Photo = strings.HasPrefix(mime, "image/")
		var goes time.Time
		r.TrashMove, goes = m.move()
		if !goes.IsZero() {
			days := max(int((goes.Sub(now)+24*time.Hour-1)/(24*time.Hour)), 0)
			r.DaysLeft = &days
		}
		last = query.Cursor{Key: strconv.FormatInt(m.trashed.Int64, 10), ID: r.ID}
		out.Documents = append(out.Documents, r)
	}
	return out, next, rs.Err()
}
