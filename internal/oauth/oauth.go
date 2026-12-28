// Package oauth is the OAuth 2.1 authorization server Claude's connector signs
// in to in direct mode: discovery metadata, dynamic client registration,
// authorization with PKCE (S256 only), and a token endpoint with rotating
// refresh tokens. Codes and tokens are random and stored only as SHA-256.
//
// Tokens act as the user, with the permissions the user's groups hold at the
// moment of use. Whoever mounts the MCP tools must still withhold empty_trash
// from any principal with ViaClaude set; Verify sets it.
package oauth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

// KeyRedirectURIs is the settings key holding the allowed redirect addresses.
const KeyRedirectURIs = "oauth_redirect_uris"

// DefaultRedirectURIs are the callbacks Claude's connector documents.
var DefaultRedirectURIs = []string{
	"https://claude.ai/api/mcp/auth_callback",
	"https://claude.com/api/mcp/auth_callback",
}

const (
	codeTTL      = 5 * time.Minute
	maxClients   = 200 // registration is open, so the table is capped
	staleAfter   = 24 * time.Hour
	regMaxKeys   = 10000            // bounds the registration limiter's memory
	recentClient = 15 * time.Minute // a client this young may still be mid-authorize
	touchEvery   = 5 * time.Minute
)

// ErrInvalidToken is returned by Verify for any token it does not accept.
var ErrInvalidToken = errors.New("invalid token")

// Server is the authorization server.
type Server struct {
	DB       *db.DB
	Auth     *auth.Service
	Settings *settings.Store
	Log      *seclog.Log // optional
	// Session returns the user signed in to the web app for r, and their session, from its cookie.
	Session func(r *http.Request) (userID, sessionID int64, ok bool)
	// SignInPath is where an unsigned-in person is sent; the original
	// authorize address goes along as ?next=. Empty means "/".
	SignInPath string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// ClientIP returns the caller's address as the trusted-proxy setting reads
	// it; nil means the connection's own address.
	ClientIP func(r *http.Request) string

	regMu   sync.Mutex
	regHits map[string]regCount

	csrfOnce sync.Once
	csrfKey  []byte
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func hash(plain string) []byte {
	h := sha256.Sum256([]byte(plain))
	return h[:]
}

// Handler serves every OAuth path and both well-known documents, under their
// absolute paths. Mount it at the root, in direct mode only.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.metadata)
	mux.HandleFunc("POST /oauth/register", s.register)
	mux.HandleFunc("GET /oauth/authorize", s.authorizeGet)
	mux.HandleFunc("POST /oauth/authorize", s.authorizePost)
	mux.HandleFunc("POST /oauth/token", s.token)
	return mux
}

func (s *Server) base(ctx context.Context) (string, error) {
	u, err := s.Settings.PublicURL(ctx)
	if err != nil {
		return "", err
	}
	u = strings.TrimRight(u, "/")
	if u == "" {
		return "", errors.New("public url is not set")
	}
	return u, nil
}

// loopbackHost returns the host of an RFC 8252 loopback redirect for a native
// client (any port, only /callback over http), or "" when u is not one. Callers
// accept it only while the sign-in setting allows loopback redirects.
func loopbackHost(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "http" || p.User != nil || p.Path != "/callback" ||
		p.RawQuery != "" || p.ForceQuery || p.Fragment != "" || p.Opaque != "" {
		return ""
	}
	if h := p.Hostname(); h == "localhost" || h == "127.0.0.1" {
		if port := p.Port(); port != "" {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return ""
			}
		}
		if strings.HasSuffix(p.Host, ":") {
			return ""
		}
		return h
	}
	return ""
}

// canonicalResource lowercases scheme and host, drops a default port and a
// trailing slash, so equal server URLs compare equal.
func canonicalResource(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return u
	}
	host := strings.ToLower(p.Hostname())
	scheme, port := strings.ToLower(p.Scheme), p.Port()
	if port != "" && (scheme != "https" || port != "443") && (scheme != "http" || port != "80") {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host + strings.TrimRight(p.EscapedPath(), "/")
}

// Challenge is the WWW-Authenticate value for a 401 from a resource guarded by
// Verify, pointing the client at the protected-resource metadata.
func (s *Server) Challenge(ctx context.Context) string {
	base, err := s.base(ctx)
	if err != nil {
		return "Bearer"
	}
	return `Bearer resource_metadata="` + base + `/.well-known/oauth-protected-resource"`
}

func (s *Server) allowedRedirects(ctx context.Context) ([]string, error) {
	var v []string
	ok, err := s.Settings.Get(ctx, KeyRedirectURIs, &v)
	if err != nil {
		return nil, err
	}
	if !ok || len(v) == 0 {
		return DefaultRedirectURIs, nil
	}
	return v, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthErr(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) protectedResource(w http.ResponseWriter, r *http.Request) {
	base, err := s.base(r.Context())
	if err != nil {
		oauthErr(w, http.StatusServiceUnavailable, "server_error", "not configured")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 base + "/mcp",
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
	})
}

func (s *Server) metadata(w http.ResponseWriter, r *http.Request) {
	base, err := s.base(r.Context())
	if err != nil {
		oauthErr(w, http.StatusServiceUnavailable, "server_error", "not configured")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
	})
}

// Verify checks a bearer access token and returns who it acts as. Any failure
// is ErrInvalidToken, except a store error, which is returned as is.
func (s *Server) Verify(ctx context.Context, token string) (authz.Principal, error) {
	if token == "" {
		return authz.Principal{}, ErrInvalidToken
	}
	var id, userID int64
	var lastUsed sql.NullInt64
	now := s.now().Unix()
	err := s.DB.R.QueryRowContext(ctx, `SELECT id, user_id, last_used FROM oauth_tokens
		WHERE token_hash = ? AND kind = 'access' AND revoked_at IS NULL AND expires_at > ?`,
		hash(token), now).Scan(&id, &userID, &lastUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return authz.Principal{}, ErrInvalidToken
	}
	if err != nil {
		return authz.Principal{}, err
	}
	p, err := s.Auth.PrincipalFor(ctx, userID)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		return authz.Principal{}, ErrInvalidToken
	}
	if err != nil {
		return authz.Principal{}, err
	}
	p.ViaClaude = true
	// Best effort, and rare: every write queues on the single writer.
	if stale := now - int64(touchEvery.Seconds()); !lastUsed.Valid || lastUsed.Int64 < stale {
		_ = s.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET last_used = ? WHERE id = ? AND (last_used IS NULL OR last_used < ?)`, now, id, stale)
			return err
		})
	}
	return p, nil
}

// Client is one connected Claude: a registered client and a user who signed in.
type Client struct {
	ID       int64 // oauth_clients row; pass to RevokeClient
	Name     string
	UserID   int64
	Since    int64
	LastUsed int64 // zero when never used
}

// Clients lists connected clients that hold a live refresh token.
func (s *Server) Clients(ctx context.Context) ([]Client, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT c.id, c.name, t.user_id, c.created_at,
			COALESCE((SELECT MAX(u.last_used) FROM oauth_tokens u WHERE u.client_id = c.client_id AND u.user_id = t.user_id), 0)
		FROM oauth_clients c JOIN oauth_tokens t ON t.client_id = c.client_id
		WHERE t.kind = 'refresh' AND t.revoked_at IS NULL AND t.expires_at > ?
		GROUP BY c.id, t.user_id ORDER BY c.id`, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Client{}
	for rows.Next() {
		var c Client
		if err := rows.Scan(&c.ID, &c.Name, &c.UserID, &c.Since, &c.LastUsed); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RevokeClient removes a client with all its codes and tokens, so it can no
// longer sign in or refresh and its access tokens stop working at once. The
// upload links of the people connected through it now go too.
func (s *Server) RevokeClient(ctx context.Context, id int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		// Before the delete takes the tokens that name the people.
		if err := s.endLinksThrough(ctx, tx, id, 0); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM oauth_clients WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return auth.ErrNotFound
		}
		return nil
	})
}

// RevokeUserClient ends one person's connection through a client: their tokens,
// unused codes and, if the connection is live, upload links. The registration and
// other people's connections stay.
func (s *Server) RevokeUserClient(ctx context.Context, clientRowID, userID int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		// Before the delete takes the tokens that show the connection is live.
		if err := s.endLinksThrough(ctx, tx, clientRowID, userID); err != nil {
			return err
		}
		var n int64
		for _, q := range []string{
			`DELETE FROM oauth_tokens WHERE user_id = ? AND client_id = (SELECT client_id FROM oauth_clients WHERE id = ?)`,
			`DELETE FROM oauth_codes WHERE user_id = ? AND client_id = (SELECT client_id FROM oauth_clients WHERE id = ?)`,
		} {
			res, err := tx.ExecContext(ctx, q, userID, clientRowID)
			if err != nil {
				return err
			}
			deleted, _ := res.RowsAffected()
			n += deleted
		}
		if n == 0 {
			return auth.ErrNotFound
		}
		return nil
	})
}

// endLinksThrough removes the upload links of the people connected through a
// client now, or of one of them when userID is not zero. A link does not say
// which connection made it, so someone connected twice loses all of theirs.
func (s *Server) endLinksThrough(ctx context.Context, tx *sql.Tx, clientRowID, userID int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM upload_links WHERE (?3 = 0 OR user_id = ?3) AND user_id IN (
		SELECT t.user_id FROM oauth_tokens t JOIN oauth_clients c ON c.client_id = t.client_id
		WHERE c.id = ?1 AND t.revoked_at IS NULL AND t.expires_at > ?2)`, clientRowID, s.now().Unix(), userID)
	return err
}

// endUploadLinks removes a person's upload links, which also stops uploads under way.
func endUploadLinks(ctx context.Context, tx *sql.Tx, userID int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM upload_links WHERE user_id = ?`, userID)
	return err
}

// RevokeAll ends every token, unused code and upload link the server has issued, so nobody
// stays connected across a change of sign-in mode.
func (s *Server) RevokeAll(ctx context.Context) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE revoked_at IS NULL`, s.now().Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_codes`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM upload_links`)
		return err
	})
}

// addr is the caller's address without a port, as the trusted-proxy setting reads it.
func (s *Server) addr(r *http.Request) string {
	if s.ClientIP != nil {
		if ip := s.ClientIP(r); ip != "" {
			return ip
		}
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

func (s *Server) logConnected(ctx context.Context, userID int64, r *http.Request, client string) {
	if s.Log != nil {
		_ = s.Log.Write(context.WithoutCancel(ctx), seclog.ClaudeConnected, &userID, s.addr(r), map[string]any{"client": client})
	}
}
