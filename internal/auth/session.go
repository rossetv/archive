package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

const (
	KindNormal   = "normal"
	KindRecovery = "recovery"

	// touchEvery is the least gap between two writes of a session's last_seen or expiry.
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
	Link bool
	// LinkBy is who made that link, or the one the way in used was set up through; zero when nobody did.
	LinkBy    int64
	IP        string
	UserAgent string
	// lifetime is how long the session runs from when its expiry last moved, in seconds.
	lifetime int64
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
	ttl, err := s.SessionLifetime(ctx, kind)
	if err != nil {
		return "", err
	}
	var plain string
	err = s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		plain, err = s.insertSession(ctx, tx, Session{UserID: userID, Kind: kind, IP: ip, UserAgent: ua}, ttl, fresh)
		return err
	})
	return plain, err
}

// EnrolSession starts the first session of somebody who has just used link to set up or join.
func (s *Service) EnrolSession(ctx context.Context, userID int64, link, ip, ua string) (string, error) {
	return s.startSession(ctx, Session{UserID: userID, IP: ip, UserAgent: ua}, func(tx *sql.Tx) (by int64, err error) {
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(payload, '$.by'), 0) FROM links WHERE token_hash = ?`, hashToken(link)).Scan(&by)
		return by, err
	})
}

// PasskeySession starts a session for somebody who has just signed in with a passkey,
// unless that passkey has been removed meanwhile.
func (s *Service) PasskeySession(ctx context.Context, userID, passkeyID int64, ip, ua string) (string, error) {
	return s.startSession(ctx, Session{UserID: userID, IP: ip, UserAgent: ua}, func(tx *sql.Tx) (by int64, err error) {
		err = tx.QueryRowContext(ctx, `SELECT made_by FROM passkeys WHERE id = ? AND user_id = ?`, passkeyID, userID).Scan(&by)
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrInvalidCredentials
		}
		return by, err
	})
}

// startSession makes a fresh normal session that goes back to the link of whoever maker says.
func (s *Service) startSession(ctx context.Context, x Session, maker func(*sql.Tx) (int64, error)) (plain string, err error) {
	x.Kind = KindNormal
	ttl, err := s.SessionLifetime(ctx, x.Kind)
	if err != nil {
		return "", err
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		if x.LinkBy, err = maker(tx); err != nil {
			return err
		}
		plain, err = s.insertSession(ctx, tx, x, ttl, true)
		return err
	})
	return plain, err
}

// UsePasskeyLink spends a passkey link and starts, in the same transaction, the
// short recovery session it gives.
func (s *Service) UsePasskeyLink(ctx context.Context, link, ip, ua string) (session string, userID int64, err error) {
	ttl, err := s.SessionLifetime(ctx, KindRecovery)
	if err != nil {
		return "", 0, err
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		l, err := s.consumeTx(ctx, tx, LinkPasskey, link)
		if err != nil {
			return err
		}
		var disabled bool
		if err := tx.QueryRowContext(ctx, `SELECT disabled FROM users WHERE id = ?`, l.UserID).Scan(&disabled); err != nil {
			return mapNoRows(err)
		}
		if disabled {
			return ErrInvalidLink
		}
		var p PasskeyIssuer
		if err := json.Unmarshal(l.Payload, &p); err != nil {
			return ErrInvalidLink
		}
		userID = l.UserID
		session, err = s.insertSession(ctx, tx, Session{UserID: userID, Kind: KindRecovery, Link: true, LinkBy: p.maker(), IP: ip, UserAgent: ua}, ttl, false)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return session, userID, nil
}

func (s *Service) insertSession(ctx context.Context, tx *sql.Tx, x Session, ttl time.Duration, fresh bool) (string, error) {
	now := s.now()
	var freshUntil any
	if fresh {
		freshUntil = now.Add(limits.FreshSignIn).Unix()
	}
	plain, hash := NewToken()
	_, err := tx.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, kind, created_at, last_seen, expires_at, fresh_until, ip, user_agent, link, link_by, lifetime)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, hash, x.UserID, x.Kind, now.Unix(), now.Unix(), now.Add(ttl).Unix(), freshUntil, x.IP, truncate(x.UserAgent, 300), x.Link, x.LinkBy, int64(ttl/time.Second))
	return plain, err
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

const sessionCols = `id, user_id, kind, created_at, last_seen, expires_at, COALESCE(fresh_until, 0), ip, user_agent, link, link_by, lifetime`

func scanSession(sc interface{ Scan(...any) error }) (Session, error) {
	var x Session
	err := sc.Scan(&x.ID, &x.UserID, &x.Kind, &x.CreatedAt, &x.LastSeen, &x.ExpiresAt, &x.FreshUntil, &x.IP, &x.UserAgent, &x.Link, &x.LinkBy, &x.lifetime)
	return x, err
}

type unprompted struct{}

// Unprompted marks a request no person asked for, which leaves a session's expiry as it is.
func Unprompted(ctx context.Context) context.Context {
	return context.WithValue(ctx, unprompted{}, true)
}

// LookupSession finds a live session by its plain token, records when a normal
// one was seen and slides its expiry forward, each at most once a minute.
func (s *Service) LookupSession(ctx context.Context, plain string) (Session, error) {
	now := s.now()
	x, err := scanSession(s.DB.R.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE token_hash = ? AND expires_at > ?`, hashToken(plain), now.Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNoSession
	}
	if err != nil {
		return Session{}, err
	}
	if x.Link {
		// A link session must not outlive what made its link safe.
		short, err := issuerFallsShort(ctx, s.DB.R, x.LinkBy, x.UserID)
		if err != nil {
			return Session{}, err
		}
		if short {
			return Session{}, ErrNoSession
		}
	}
	if x.Kind != KindNormal {
		return x, nil
	}
	length := x.lifetime
	if length == 0 {
		length = x.ExpiresAt - x.LastSeen
	}
	every := int64(touchEvery / time.Second)
	slide := ctx.Value(unprompted{}) == nil && now.Unix()-(x.ExpiresAt-length) >= every
	if !slide && now.Unix()-x.LastSeen < every {
		return x, nil
	}
	exp := x.ExpiresAt
	if slide {
		// Slide by the session's own length, capped at the current setting so a shortened one bites.
		cur, err := s.SessionLifetime(ctx, x.Kind)
		if err != nil {
			return Session{}, err
		}
		length = min(length, int64(cur/time.Second))
		exp = now.Unix() + length
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET last_seen = ?, expires_at = ?, lifetime = ? WHERE id = ?`, now.Unix(), exp, length, x.ID)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	x.LastSeen, x.ExpiresAt, x.lifetime, x.Slid = now.Unix(), exp, length, slide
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

// RevokeOtherSessions ends every session of the user but keep (zero keeps none)
// and the unused passkey links, and says how many sessions it ended.
func (s *Service) RevokeOtherSessions(ctx context.Context, userID, keep int64) (ended int64, err error) {
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keep)
		if err != nil {
			return err
		}
		if ended, err = res.RowsAffected(); err != nil {
			return err
		}
		return s.endPasskeyLinks(ctx, tx, userID)
	})
	return ended, err
}

// ChangePassword stores a new password and ends every session but keep and the
// unused passkey links. Claude stays connected: most new passwords replace a
// forgotten one, and cutting it off would surprise the person. linkToken is as
// for spendOwnLink.
func (s *Service) ChangePassword(ctx context.Context, userID int64, password string, keep int64, linkToken string) error {
	h, err := HashPassword(ctx, password)
	if err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		by, err := s.changeMaker(ctx, tx, userID, keep, linkToken)
		if err != nil {
			return err
		}
		if err := setHashTx(ctx, tx, userID, h, by); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keep); err != nil {
			return err
		}
		// Before the links are spent below.
		if err := s.spendOwnLink(ctx, tx, userID, keep, linkToken); err != nil {
			return err
		}
		return s.endPasskeyLinks(ctx, tx, userID)
	})
}

// spendOwnLink uses up linkToken, when it is a live passkey link of the person's
// own, and makes the session keep a fresh sign-in, so that whatever their way of
// signing in still lacks can be set up next. Any other token does nothing.
func (s *Service) spendOwnLink(ctx context.Context, tx *sql.Tx, userID, keep int64, linkToken string) error {
	if linkToken == "" {
		return nil
	}
	now := s.now()
	l, err := liveLinkFor(ctx, tx, LinkPasskey, linkToken, now.Unix())
	if errors.Is(err, ErrInvalidLink) || err == nil && l.UserID != userID {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE id = ?`, now.Unix(), l.ID); err != nil {
		return err
	}
	var p PasskeyIssuer
	if err := json.Unmarshal(l.Payload, &p); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sessions SET fresh_until = ?, link_by = ? WHERE id = ? AND user_id = ?`,
		now.Add(limits.FreshSignIn).Unix(), p.maker(), keep, userID)
	return err
}

// changeMaker is whose link a password or code is being set through: linkToken when
// it is a live one of the person's own, else the one the session keep goes back to.
func (s *Service) changeMaker(ctx context.Context, tx *sql.Tx, userID, keep int64, linkToken string) (int64, error) {
	if linkToken != "" {
		l, err := liveLinkFor(ctx, tx, LinkPasskey, linkToken, s.now().Unix())
		if err == nil && l.UserID == userID {
			var p PasskeyIssuer
			err := json.Unmarshal(l.Payload, &p)
			return p.maker(), err
		}
		if err != nil && !errors.Is(err, ErrInvalidLink) {
			return 0, err
		}
	}
	return s.SessionMaker(ctx, tx, keep, userID)
}

// ClaudeConnections counts the Claude clients that can still act as the person.
func (s *Service) ClaudeConnections(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.DB.R.QueryRowContext(ctx, `SELECT COUNT(DISTINCT client_id) FROM oauth_tokens
		WHERE user_id = ? AND kind = 'refresh' AND revoked_at IS NULL AND expires_at > ?`, userID, s.now().Unix()).Scan(&n)
	return n, err
}
