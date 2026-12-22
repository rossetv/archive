package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

const (
	KindNormal   = "normal"
	KindRecovery = "recovery"

	// touchEvery is the least gap between two writes of a session's last_seen.
	touchEvery = time.Minute
)

// Session is a signed-in browser.
type Session struct {
	ID         int64
	UserID     int64
	Kind       string
	CreatedAt  int64
	LastSeen   int64
	ExpiresAt  int64
	FreshUntil int64 // zero when not fresh
	// Link marks a session an admin's passkey link started.
	Link      bool
	IP        string
	UserAgent string
	// Slid is set when this lookup moved the expiry, so the cookie needs a new Max-Age.
	Slid bool
}

// Fresh reports whether the sign-in is recent enough for sensitive steps.
func (s Session) Fresh(now time.Time) bool { return s.FreshUntil > now.Unix() }

// SessionLifetime is how long a new session of this kind lasts: the sign-in
// setting for a normal one, a fixed hour for a recovery one.
func (s *Service) SessionLifetime(ctx context.Context, kind string) (time.Duration, error) {
	switch kind {
	case KindNormal:
		cfg, err := settings.New(s.DB).SignIn(ctx)
		if err != nil {
			return 0, err
		}
		if cfg.SessionDays <= 0 {
			return limits.SessionTTL, nil
		}
		return time.Duration(cfg.SessionDays) * 24 * time.Hour, nil
	case KindRecovery:
		return limits.RecoverySessionTTL, nil
	}
	return 0, errBad("unknown session kind")
}

// CreateSession makes a session and returns its plain token. fresh marks a
// session created right after password and code.
func (s *Service) CreateSession(ctx context.Context, userID int64, kind, ip, ua string, fresh bool) (string, error) {
	return s.createSession(ctx, userID, kind, ip, ua, fresh, false)
}

// CreateLinkSession makes the short recovery session a passkey link starts.
func (s *Service) CreateLinkSession(ctx context.Context, userID int64, ip, ua string) (string, error) {
	return s.createSession(ctx, userID, KindRecovery, ip, ua, false, true)
}

func (s *Service) createSession(ctx context.Context, userID int64, kind, ip, ua string, fresh, link bool) (string, error) {
	ttl, err := s.SessionLifetime(ctx, kind)
	if err != nil {
		return "", err
	}
	now := s.now()
	var freshUntil any
	if fresh {
		freshUntil = now.Add(limits.FreshSignIn).Unix()
	}
	plain, hash := NewToken()
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, kind, created_at, last_seen, expires_at, fresh_until, ip, user_agent, link)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, hash, userID, kind, now.Unix(), now.Unix(), now.Add(ttl).Unix(), freshUntil, ip, truncate(ua, 300), link)
		return err
	})
	return plain, err
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

const sessionCols = `id, user_id, kind, created_at, last_seen, expires_at, COALESCE(fresh_until, 0), ip, user_agent, link`

func scanSession(sc interface{ Scan(...any) error }) (Session, error) {
	var x Session
	err := sc.Scan(&x.ID, &x.UserID, &x.Kind, &x.CreatedAt, &x.LastSeen, &x.ExpiresAt, &x.FreshUntil, &x.IP, &x.UserAgent, &x.Link)
	return x, err
}

// LookupSession finds a live session by its plain token and slides a normal
// session's expiry forward, writing at most once a minute.
func (s *Service) LookupSession(ctx context.Context, plain string) (Session, error) {
	now := s.now()
	x, err := scanSession(s.DB.R.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE token_hash = ? AND expires_at > ?`, hashToken(plain), now.Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNoSession
	}
	if err != nil {
		return Session{}, err
	}
	if x.Kind == KindNormal && now.Unix()-x.LastSeen >= int64(touchEvery/time.Second) {
		// Slide by the session's own length, capped at the current setting so a shortened one bites.
		cur, err := s.SessionLifetime(ctx, x.Kind)
		if err != nil {
			return Session{}, err
		}
		exp := now.Add(min(time.Duration(x.ExpiresAt-x.LastSeen)*time.Second, cur)).Unix()
		err = s.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE sessions SET last_seen = ?, expires_at = ? WHERE id = ?`, now.Unix(), exp, x.ID)
			return err
		})
		if err != nil {
			return Session{}, err
		}
		x.LastSeen, x.ExpiresAt, x.Slid = now.Unix(), exp, true
	}
	return x, nil
}

// ListSessions returns a user's live sessions, newest first.
func (s *Service) ListSessions(ctx context.Context, userID int64) ([]Session, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE user_id = ? AND expires_at > ? ORDER BY id DESC`, userID, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// RevokeSession ends one of the user's sessions.
func (s *Service) RevokeSession(ctx context.Context, id, userID int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id = ? AND user_id = ?`, id, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// RevokeAllSessions ends every session of the user.
func (s *Service) RevokeAllSessions(ctx context.Context, userID int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
		return err
	})
}

// ChangePassword stores a new password and ends everything else that could get
// into the account: every session but keep, and the unused passkey links.
func (s *Service) ChangePassword(ctx context.Context, userID int64, password string, keep int64) error {
	h, err := HashPassword(ctx, password)
	if err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := setHashTx(ctx, tx, userID, h); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keep); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE user_id = ? AND kind = ? AND used_at IS NULL`,
			s.now().Unix(), userID, LinkPasskey)
		return err
	})
}
