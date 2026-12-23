// Package seclog writes and reads the security log: sign-ins and changes to
// settings, users and access.
package seclog

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/db"
)

// Kinds of entry.
const (
	SignIn           = "signin"
	SignInFailed     = "signin_failed"
	SettingChanged   = "setting_changed"
	UserChanged      = "user_changed"
	UploadLinkIssued = "upload_link_issued"
	TrashEmptied     = "trash_emptied"
	HeldAccepted     = "held_accepted"
	HeldDropped      = "held_dropped"
	HeldRestored     = "held_restored"
	ClaudeConnected  = "claude_connected"
	RecoveryLink     = "recovery_link"
	DeletedForever   = "deleted_forever"
	PasskeyAdded     = "passkey_added"
	PasskeyRemoved   = "passkey_removed"
	AuthenticatorSet = "authenticator_set"
	PasswordChanged  = "password_changed"
	SessionEnded     = "session_ended"
	FirstAdmin       = "first_admin_created"
	UploadLinkUsed   = "upload_link_used"
	UploadRefused    = "upload_refused"
)

// Entry is one row of the log.
type Entry struct {
	ID     int64          `json:"id"`
	At     int64          `json:"at"`
	UserID *int64         `json:"user_id"`
	Kind   string         `json:"kind"`
	Detail map[string]any `json:"detail"`
	IP     string         `json:"ip"`
}

// Log is the security log over a database.
type Log struct {
	db  *db.DB
	now func() time.Time

	mu      sync.Mutex
	sampled map[[2]string]sample // by kind and reason
}

// The answer to a request waits for a sampled write, and that write for whoever holds the database.
const answerWait = time.Second

type sample struct {
	at      time.Time
	leftOut int
}

// New returns a Log.
func New(d *db.DB) *Log { return &Log{db: d, now: time.Now} }

// Write appends an entry. detail must not hold secrets.
func (l *Log) Write(ctx context.Context, kind string, userID *int64, ip string, detail map[string]any) error {
	return l.db.Write(ctx, func(tx *sql.Tx) error { return l.WriteTx(ctx, tx, kind, userID, ip, detail) })
}

// WriteTx is Write within a transaction, for an entry that must not be lost apart from what it tells of.
func (l *Log) WriteTx(ctx context.Context, tx *sql.Tx, kind string, userID *int64, ip string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO security_log (at, user_id, kind, detail, ip) VALUES (?, ?, ?, ?, ?)`,
		l.now().Unix(), userID, kind, string(b), ip)
	return err
}

// WriteMerged is Write for noisy events: when an entry of the same kind, user,
// address and detail was written within window, that entry's count goes up
// instead of a new one being added, so a flood stays one line.
func (l *Log) WriteMerged(ctx context.Context, kind string, userID *int64, ip string, detail map[string]any, window time.Duration) error {
	want, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	now := l.now().Unix()
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, detail FROM security_log
			WHERE kind = ? AND ip = ? AND user_id IS ? AND at >= ? ORDER BY id DESC LIMIT 50`, kind, ip, userID, now-int64(window/time.Second))
		if err != nil {
			return err
		}
		var hitID int64
		var hit map[string]any
		for rows.Next() && hitID == 0 {
			var id int64
			var raw string
			var have map[string]any
			if err := rows.Scan(&id, &raw); err != nil {
				_ = rows.Close()
				return err
			}
			if json.Unmarshal([]byte(raw), &have) != nil {
				continue
			}
			n := have["count"]
			delete(have, "count")
			if b, _ := json.Marshal(have); string(b) == string(want) {
				have["count"] = n
				hitID, hit = id, have
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if hitID == 0 {
			_, err := tx.ExecContext(ctx, `INSERT INTO security_log (at, user_id, kind, detail, ip) VALUES (?, ?, ?, ?, ?)`,
				now, userID, kind, string(want), ip)
			return err
		}
		count, _ := hit["count"].(float64)
		hit["count"] = max(count, 1) + 1
		b, err := json.Marshal(hit)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE security_log SET detail = ? WHERE id = ?`, string(b), hitID)
		return err
	})
}

// WriteSampled is Write for events anyone can cause: at most one entry a minute
// for each kind and reason, telling how many were left out since the last.
// reason must be one of a few fixed values of the program, never text from a request.
// It waits a second at most, and writes also when ctx is cancelled.
func (l *Log) WriteSampled(ctx context.Context, kind, reason, ip string, detail map[string]any) error {
	key := [2]string{kind, reason}
	now := l.now()
	l.mu.Lock()
	s := l.sampled[key]
	if l.sampled == nil {
		l.sampled = map[[2]string]sample{}
	}
	if !s.at.IsZero() && now.Sub(s.at) < time.Minute {
		s.leftOut++
		l.sampled[key] = s
		l.mu.Unlock()
		return nil
	}
	l.sampled[key] = sample{at: now}
	l.mu.Unlock()

	d := map[string]any{}
	maps.Copy(d, detail)
	d["reason"], d["left_out"] = reason, s.leftOut
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), answerWait)
	defer cancel()
	err := l.Write(ctx, kind, nil, ip, d)
	if err != nil {
		l.mu.Lock()
		lost := l.sampled[key]
		lost.leftOut += s.leftOut + 1
		l.sampled[key] = lost
		l.mu.Unlock()
	}
	return err
}

// List returns up to limit entries, newest first. cursor is the id of the last
// entry of the previous page (0 for the first page); next is the cursor for the
// following page, or 0 when there is none.
func (l *Log) List(ctx context.Context, cursor int64, limit int) (entries []Entry, next int64, err error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if cursor <= 0 {
		cursor = 1<<62 - 1
	}
	rows, err := l.db.R.QueryContext(ctx, `SELECT id, at, user_id, kind, detail, ip FROM security_log
		WHERE id < ? ORDER BY id DESC LIMIT ?`, cursor, limit+1)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	entries = []Entry{}
	for rows.Next() {
		var e Entry
		var uid sql.NullInt64
		var detail string
		if err := rows.Scan(&e.ID, &e.At, &uid, &e.Kind, &detail, &e.IP); err != nil {
			return nil, 0, err
		}
		if uid.Valid {
			e.UserID = &uid.Int64
		}
		_ = json.Unmarshal([]byte(detail), &e.Detail)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(entries) > limit {
		entries = entries[:limit]
		next = entries[limit-1].ID
	}
	return entries, next, nil
}

// Prune deletes entries older than olderThan and returns how many it removed.
func (l *Log) Prune(ctx context.Context, olderThan time.Time) (int64, error) {
	var n int64
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM security_log WHERE at < ?`, olderThan.Unix())
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}
