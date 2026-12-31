// Package seclog writes and reads the security log: sign-ins and changes to
// settings, users and access.
package seclog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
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
	TrashAgreed      = "trash_agreed"      // no longer written, here for old entries
	TrashAskedAgain  = "trash_asked_again" // the same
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
	DocumentCopied   = "document_copied"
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
	db    *db.DB
	now   func() time.Time
	after func(time.Duration, func())

	mu      sync.Mutex
	sampled map[[2]string]*sample // by kind and reason
	unsaved map[*sample]struct{}  // rows behind their count, of this hour or an earlier one
}

// The answer to a request waits for a sampled write, and that write for whoever holds the database.
const answerWait = time.Second

// saveTries is how many failed writes in a row, a minute apart, a count gets.
const saveTries = 10

// sample is one row that counts an hour's events of a kind and reason.
type sample struct {
	kind, reason, ip string
	first, last      time.Time
	detail           map[string]any
	n, saved         int   // events, and how many of them the row tells
	id               int64 // 0 until the row is in the log
	many             bool  // more than one address
	busy             bool  // a write or a timer for one is under way
	fails            int   // failed writes since the last that worked
	writing          chan struct{}
}

// New returns a Log.
func New(d *db.DB) *Log {
	return &Log{db: d, now: time.Now, after: func(wait time.Duration, f func()) { time.AfterFunc(wait, f) }}
}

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

// WriteSampled is Write for events anyone can cause: one entry for each kind and
// reason in a clock hour, counting them. The first writes it; the rest are
// counted in memory and added to it at most once a minute, and by Flush. reason must be one of a few fixed values of the program,
// never text from a request. It waits a second at most, and writes also when
// ctx is cancelled.
func (l *Log) WriteSampled(ctx context.Context, kind, reason, ip string, detail map[string]any) error {
	key := [2]string{kind, reason}
	now := l.now()
	l.mu.Lock()
	s := l.sampled[key]
	if s != nil && s.first.Truncate(time.Hour).Equal(now.Truncate(time.Hour)) {
		s.n++
		l.unsaved[s] = struct{}{}
		s.last, s.many = now, s.many || ip != s.ip
		if !s.busy {
			s.busy = true
			l.later(s)
		}
		l.mu.Unlock()
		return nil
	}
	if s != nil && !s.busy {
		delete(l.unsaved, s) // an earlier hour's, given up
	}
	s = &sample{kind: kind, reason: reason, ip: ip, first: now, last: now, detail: maps.Clone(detail), n: 1, busy: true,
		writing: make(chan struct{}, 1)}
	if l.sampled == nil {
		l.sampled, l.unsaved = map[[2]string]*sample{}, map[*sample]struct{}{}
	}
	l.sampled[key], l.unsaved[s] = s, struct{}{}
	l.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), answerWait)
	defer cancel()
	return l.save(ctx, s)
}

// later saves s in a minute.
func (l *Log) later(s *sample) {
	l.after(time.Minute, func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := l.save(ctx, s); err != nil {
			slog.Error("write security log", "err", err)
		}
	})
}

// Flush writes the counts that only memory holds, for when the program stops.
func (l *Log) Flush(ctx context.Context) error {
	l.mu.Lock()
	behind := slices.Collect(maps.Keys(l.unsaved))
	l.mu.Unlock()
	var errs []error
	for _, s := range behind {
		errs = append(errs, l.save(ctx, s))
	}
	return errors.Join(errs...)
}

// save brings the row of s up to what has been counted.
func (l *Log) save(ctx context.Context, s *sample) error {
	// Two saves at once, a timer's and Flush's, could each add the row.
	select {
	case s.writing <- struct{}{}:
		defer func() { <-s.writing }()
	case <-ctx.Done():
		return l.saved(s, 0, 0, ctx.Err())
	}
	l.mu.Lock()
	n, id := s.n, s.id
	d := map[string]any{}
	maps.Copy(d, s.detail)
	d["reason"] = s.reason
	if n > 1 {
		d["count"], d["last"] = n, s.last.Unix()
	}
	if s.many {
		d["many_addresses"] = true
	}
	done := n == s.saved
	l.mu.Unlock()
	if done {
		return l.saved(s, id, n, nil)
	}

	b, err := json.Marshal(d)
	if err == nil {
		err = l.db.Write(ctx, func(tx *sql.Tx) error {
			if id != 0 {
				_, err := tx.ExecContext(ctx, `UPDATE security_log SET detail = ? WHERE id = ?`, string(b), id)
				return err
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO security_log (at, kind, detail, ip) VALUES (?, ?, ?, ?)`,
				s.first.Unix(), s.kind, string(b), s.ip)
			if err != nil {
				return err
			}
			id, err = res.LastInsertId()
			return err
		})
	}

	return l.saved(s, id, n, err)
}

// saved notes how a write of the first n events of s, to row id, ended.
func (l *Log) saved(s *sample, id int64, n int, err error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		s.id, s.saved, s.fails = id, n, 0
	} else {
		s.fails++
	}
	behind := s.n > s.saved
	s.busy = behind && s.fails < saveTries
	switch {
	case s.busy:
		l.later(s)
	// One given up in the running hour is tried again with its next event.
	case !behind || l.sampled[[2]string{s.kind, s.reason}] != s:
		delete(l.unsaved, s)
	}
	return err
}

// List returns up to limit entries, newest first. cursor is the id of the last
// entry of the previous page (0 for the first page); next is the cursor for the
// following page, or 0 when there is none. With kinds, only entries of those.
func (l *Log) List(ctx context.Context, cursor int64, limit int, kinds ...string) (entries []Entry, next int64, err error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if cursor <= 0 {
		cursor = 1<<62 - 1
	}
	query, args := `SELECT id, at, user_id, kind, detail, ip FROM security_log WHERE id < ?`, []any{cursor}
	if len(kinds) > 0 {
		query += ` AND kind IN (?` + strings.Repeat(`, ?`, len(kinds)-1) + `)`
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	rows, err := l.db.R.QueryContext(ctx, query+` ORDER BY id DESC LIMIT ?`, append(args, limit+1)...)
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
