package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/rossetv/archive/internal/authz"
)

// ErrNewSignIn is a change that gives people more than whoever made the link they
// set up signing in through has. It is made only once it may end those ways in.
type ErrNewSignIn struct{ Names []string }

func (e ErrNewSignIn) Error() string {
	return "a new way to sign in is needed: " + strings.Join(e.Names, ", ")
}

type endsWaysIn struct{}

// EndingWaysIn allows a change to end what ErrNewSignIn is about.
func EndingWaysIn(ctx context.Context) context.Context {
	return context.WithValue(ctx, endsWaysIn{}, true)
}

// maker is whose link this is.
func (p PasskeyIssuer) maker() int64 {
	if p.Via != 0 {
		return p.Via
	}
	return p.By
}

// SessionMaker returns whose link a session goes back to, zero when nobody's, and
// ErrNoSession when it has ended. A request without a session (id 0) has no maker.
func (s *Service) SessionMaker(ctx context.Context, tx *sql.Tx, id, userID int64) (by int64, err error) {
	if id == 0 {
		return 0, nil
	}
	err = tx.QueryRowContext(ctx, `SELECT link_by FROM sessions WHERE id = ? AND user_id = ?`, id, userID).Scan(&by)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNoSession
	}
	return by, err
}

// LinkMaker returns whose the person's passkey link with this token hash is.
func (s *Service) LinkMaker(ctx context.Context, tx *sql.Tx, hash []byte, userID int64) (int64, error) {
	var payload string
	if err := tx.QueryRowContext(ctx, `SELECT payload FROM links WHERE token_hash = ? AND kind = ? AND user_id = ?`, hash, LinkPasskey, userID).Scan(&payload); err != nil {
		return 0, mapNoRows(err)
	}
	var p PasskeyIssuer
	err := json.Unmarshal([]byte(payload), &p)
	return p.maker(), err
}

// endOutgrown ends the ways in and sessions a person has through the links of people
// who hold less than after, what the person now holds, and Claude's connections with them.
func (s *Service) endOutgrown(ctx context.Context, tx *sql.Tx, after authz.Principal) error {
	id := after.UserID
	makers, err := int64s(ctx, tx, `SELECT password_by FROM users WHERE id = ?1 UNION SELECT code_by FROM users WHERE id = ?1
		UNION SELECT made_by FROM passkeys WHERE user_id = ?1 UNION SELECT link_by FROM sessions WHERE user_id = ?1`, id)
	if err != nil {
		return err
	}
	var short []int64
	for _, by := range makers {
		if by == 0 || by == id {
			continue
		}
		maker, err := holdings(ctx, tx, by)
		if err != nil {
			return err
		}
		if gains(maker, after) {
			short = append(short, by)
		}
	}
	if len(short) == 0 {
		return nil
	}
	if ctx.Value(endsWaysIn{}) == nil {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT CASE name WHEN '' THEN email ELSE name END FROM users WHERE id = ?`, id).Scan(&name); err != nil {
			return err
		}
		return ErrNewSignIn{Names: []string{name}}
	}
	for _, by := range short {
		for _, q := range []string{
			`UPDATE users SET password_hash = NULL, totp_secret_enc = NULL, password_by = 0, code_by = 0 WHERE id = ? AND ? IN (password_by, code_by)`,
			`DELETE FROM passkeys WHERE user_id = ? AND made_by = ?`,
			`DELETE FROM sessions WHERE user_id = ? AND link_by = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, id, by); err != nil {
				return err
			}
		}
	}
	for _, q := range []string{`DELETE FROM oauth_codes WHERE user_id = ?`, `DELETE FROM oauth_tokens WHERE user_id = ?`} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}
