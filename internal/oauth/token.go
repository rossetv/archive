package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/limits"
)

const usedPrefix = "used:"

// refreshGrace is how long after a rotation the same client may present the
// retired refresh token again (a lost response, a retry) and get a fresh pair.
const refreshGrace = 30 * time.Second

var errGrant = errors.New("invalid grant")

// token never reads cookies: the caller proves itself by code, verifier or
// refresh token alone.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "bad form")
		return
	}
	var resp map[string]any
	var err error
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		resp, err = s.exchangeCode(r)
	case "refresh_token":
		resp, err = s.refresh(r)
	default:
		oauthErr(w, http.StatusBadRequest, "unsupported_grant_type", "")
		return
	}
	switch {
	case errors.Is(err, errGrant):
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "")
	case err != nil:
		oauthErr(w, http.StatusInternalServerError, "server_error", "")
	default:
		writeJSON(w, http.StatusOK, resp)
	}
}

func (s *Server) exchangeCode(r *http.Request) (map[string]any, error) {
	ctx := r.Context()
	f := r.PostForm
	var clientID, challenge, redirect, resource string
	var userID, expires int64
	var origin auth.Origin
	family, _ := auth.NewToken()
	now := s.now().Unix()
	var resp map[string]any
	var grantErr error
	// The code is marked used and the tokens issued in one transaction, so a
	// concurrent replay either sees the marker and revokes them, or loses.
	// The row stays as a used marker (challenge "used:<family>", which no real
	// challenge can equal) so a replay can end the tokens the code produced.
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		resp, grantErr = nil, nil
		if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_codes WHERE expires_at <= ?`, now); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT client_id, user_id, challenge, redirect_uri, resource, expires_at, origin
			FROM oauth_codes WHERE code_hash = ?`, hash(f.Get("code"))).
			Scan(&clientID, &userID, &challenge, &redirect, &resource, &expires, &origin)
		if errors.Is(err, sql.ErrNoRows) {
			grantErr = errGrant
			return nil
		}
		if err != nil {
			return err
		}
		if used, ok := strings.CutPrefix(challenge, usedPrefix); ok {
			grantErr = errGrant
			return endFamily(ctx, tx, now, used, userID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE oauth_codes SET challenge = ?, expires_at = ? WHERE code_hash = ?`,
			usedPrefix+family, s.now().Add(codeTTL).Unix(), hash(f.Get("code"))); err != nil {
			return err
		}
		verifier := f.Get("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		want := base64.RawURLEncoding.EncodeToString(sum[:])
		if expires <= now || clientID != f.Get("client_id") || redirect != f.Get("redirect_uri") ||
			len(verifier) < 43 || len(verifier) > 128 ||
			subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) != 1 {
			grantErr = errGrant // the code stays burnt
			return nil
		}
		resp, err = s.issueIn(ctx, tx, family, clientID, userID, resource, origin, 0)
		return err
	})
	if err != nil {
		return nil, err
	}
	if grantErr != nil {
		return nil, grantErr
	}
	return resp, nil
}

// endFamily revokes a family's tokens and, if any were still live, the person's upload links.
func endFamily(ctx context.Context, tx *sql.Tx, now int64, family string, userID int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE family_id = ? AND revoked_at IS NULL`, now, family)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	return endUploadLinks(ctx, tx, userID)
}

func (s *Server) refresh(r *http.Request) (map[string]any, error) {
	resp, err := s.refreshOnce(r)
	if errors.Is(err, errGrant) {
		// Two calls rotated at once: the loser now finds a token retired a moment ago.
		return s.refreshOnce(r)
	}
	return resp, err
}

func (s *Server) refreshOnce(r *http.Request) (map[string]any, error) {
	ctx := r.Context()
	f := r.PostForm
	var id, userID, expires int64
	var clientID, family, resource string
	var revoked sql.NullInt64
	var origin auth.Origin
	err := s.DB.R.QueryRowContext(ctx, `SELECT id, client_id, user_id, family_id, resource, expires_at, revoked_at, origin
		FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh'`, hash(f.Get("refresh_token"))).
		Scan(&id, &clientID, &userID, &family, &resource, &expires, &revoked, &origin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errGrant
	}
	if err != nil {
		return nil, err
	}
	if clientID != f.Get("client_id") {
		return nil, errGrant
	}
	now := s.now().Unix()
	graceful := false
	if revoked.Valid && now-revoked.Int64 <= int64(refreshGrace.Seconds()) {
		// Retired by rotation, not by ending the family: a live refresh token remains.
		err := s.DB.R.QueryRowContext(ctx, liveFamily, family, now).Scan(&graceful)
		if err != nil {
			return nil, err
		}
	}
	if revoked.Valid && !graceful {
		// A rotated token came back: someone else holds a copy, so end the family.
		err := s.DB.Write(ctx, func(tx *sql.Tx) error {
			return endFamily(ctx, tx, now, family, userID)
		})
		if err != nil {
			return nil, err
		}
		return nil, errGrant
	}
	if expires <= now {
		return nil, errGrant
	}
	if _, err := s.Auth.PrincipalFor(ctx, userID); err != nil {
		if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
			return nil, errGrant
		}
		return nil, err
	}
	if graceful {
		return s.issue(r, family, clientID, userID, resource, origin, 0)
	}
	return s.issue(r, family, clientID, userID, resource, origin, id)
}

const liveFamily = `SELECT EXISTS (SELECT 1 FROM oauth_tokens WHERE family_id = ? AND kind = 'refresh'
	AND revoked_at IS NULL AND expires_at > ?)`

// issue makes an access and a refresh token in family. When old is not zero it
// is retired in the same transaction, and fails the exchange if another call
// retired it first; when it is zero the family must still be live there.
func (s *Server) issue(r *http.Request, family, clientID string, userID int64, resource string, origin auth.Origin, old int64) (map[string]any, error) {
	ctx := r.Context()
	var resp map[string]any
	err := s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		if old == 0 {
			var live bool
			if err := tx.QueryRowContext(ctx, liveFamily, family, s.now().Unix()).Scan(&live); err != nil {
				return err
			}
			if !live {
				return errGrant
			}
		}
		resp, err = s.issueIn(ctx, tx, family, clientID, userID, resource, origin, old)
		return err
	})
	return resp, err
}

func (s *Server) issueIn(ctx context.Context, tx *sql.Tx, family, clientID string, userID int64, resource string, origin auth.Origin, old int64) (map[string]any, error) {
	now := s.now()
	access, ah := auth.NewToken()
	refresh, rh := auth.NewToken()
	if old != 0 {
		res, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET revoked_at = ?, last_used = ? WHERE id = ? AND family_id = ? AND user_id = ? AND revoked_at IS NULL`,
			now.Unix(), now.Unix(), old, family, userID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, errGrant
		}
	}
	if err := pruneTx(ctx, tx, now.Unix(), clientID); err != nil {
		return nil, err
	}
	for _, t := range []struct {
		kind string
		h    []byte
		exp  time.Time
	}{
		{"access", ah, now.Add(limits.OAuthAccessTTL)},
		{"refresh", rh, now.Add(limits.OAuthRefreshIdle)},
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO oauth_tokens (kind, token_hash, family_id, client_id, user_id, resource, expires_at, origin)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, t.kind, t.h, family, clientID, userID, resource, t.exp.Unix(), origin); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(limits.OAuthAccessTTL.Seconds()),
		"refresh_token": refresh,
	}, nil
}

// pruneTx deletes tokens a day after they expire (a retired refresh token must
// outlive its grace to catch a replay), and clients that are a day old and hold
// no token or code.
// The client named keep is never deleted.
func pruneTx(ctx context.Context, tx *sql.Tx, now int64, keep string) error {
	cut := now - int64(staleAfter.Seconds())
	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_tokens WHERE expires_at < ?`, cut); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_codes WHERE expires_at <= ?`, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM oauth_clients WHERE created_at < ? AND client_id <> ?
		AND NOT EXISTS (SELECT 1 FROM oauth_tokens t WHERE t.client_id = oauth_clients.client_id)
		AND NOT EXISTS (SELECT 1 FROM oauth_codes k WHERE k.client_id = oauth_clients.client_id)`, cut, keep)
	return err
}

// Prune removes stale tokens and the clients left without any.
func (s *Server) Prune(ctx context.Context) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error { return pruneTx(ctx, tx, s.now().Unix(), "") })
}
