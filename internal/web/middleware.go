package web

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

// SessionCookie is the name of the session cookie. The __Host- prefix makes
// browsers insist on Secure, Path=/ and no Domain.
const SessionCookie = "__Host-archive"

// CSRFHeader must be present, with value "1", on every state-changing /api call.
const CSRFHeader = "X-Archive"

// Identity is who a request acts as.
type Identity struct {
	Principal authz.Principal
	// SessionID is the session behind the request; 0 when the Access token was used.
	SessionID int64
	Recovery  bool
	// Link is a recovery session an admin's passkey link started.
	Link  bool
	Fresh bool
	// CookieTTL is the session's new length when this request slid it; zero otherwise.
	CookieTTL time.Duration
}

type ctxKey int

const (
	identityKey ctxKey = iota
	clientIPKey
)

// IdentityFrom returns who the request acts as; ok is false on a public route
// with no sign-in.
func IdentityFrom(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey).(Identity)
	return id, ok
}

// PrincipalFrom returns the acting principal; ok is false when not signed in.
func PrincipalFrom(ctx context.Context) (authz.Principal, bool) {
	id, ok := IdentityFrom(ctx)
	return id.Principal, ok
}

// ClientIP returns the caller's address as the trusted-proxy setting reads it.
func ClientIP(ctx context.Context) string {
	s, _ := ctx.Value(clientIPKey).(string)
	return s
}

// WithClientIP names the caller's address for a listener that New does not serve.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPKey, ip)
}

// trusts says whether an address is in one of the prefixes.
func trusts(cidrs []string) func(string) bool {
	var nets []netip.Prefix
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil {
			nets = append(nets, p)
		}
	}
	return func(s string) bool {
		a, err := netip.ParseAddr(strings.TrimSpace(s))
		if err != nil {
			return false
		}
		for _, p := range nets {
			if p.Contains(a.Unmap()) {
				return true
			}
		}
		return false
	}
}

// resolveIP gives the remote address, or, when the peer is a trusted proxy,
// the nearest address in the proxy header that is not itself a trusted proxy.
func resolveIP(r *http.Request, tp settings.TrustedProxies) string {
	remote := r.RemoteAddr
	if h, _, err := net.SplitHostPort(remote); err == nil {
		remote = h
	}
	if len(tp.CIDRs) == 0 || tp.Header == "" {
		return remote
	}
	trusted := trusts(tp.CIDRs)
	if !trusted(remote) {
		return remote
	}
	var parts []string
	for _, v := range r.Header.Values(tp.Header) {
		parts = append(parts, strings.Split(v, ",")...)
	}
	for i := len(parts) - 1; i >= 0; i-- {
		p := strings.TrimSpace(parts[i])
		if _, err := netip.ParseAddr(p); err != nil {
			return remote
		}
		if !trusted(p) {
			return p
		}
	}
	return remote
}

// csrfOK applies the forgery check to a state-changing /api call.
func csrfOK(r *http.Request, publicURL string) bool {
	if r.Header.Get(CSRFHeader) != "1" {
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") == "same-origin" {
		return true
	}
	origin := r.Header.Get("Origin")
	u, err := url.Parse(publicURL)
	if origin == "" || err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	return origin == u.Scheme+"://"+u.Host
}

func hasBearer(r *http.Request) bool {
	a := strings.TrimSpace(r.Header.Get("Authorization"))
	return len(a) >= 6 && strings.EqualFold(a[:6], "bearer")
}

func isSafe(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func slidTTL(sess auth.Session) time.Duration {
	if !sess.Slid {
		return 0
	}
	return time.Duration(sess.ExpiresAt-sess.LastSeen) * time.Second
}

// resolve finds who the request acts as. ok is false when nobody is signed in;
// err is for failures that are not the caller's.
func (s *Server) resolve(r *http.Request, mode settings.SignIn) (Identity, bool, error) {
	ctx := r.Context()
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		// The pages mark what they send by themselves. A picture is never all that a person asks for.
		if r.Header.Get("X-Archive-Unprompted") != "" || r.Header.Get("Sec-Fetch-Dest") == "image" {
			ctx = auth.Unprompted(ctx)
		}
		sess, err := s.auth.LookupSession(ctx, c.Value)
		switch {
		case err == nil:
			// In Cloudflare mode only a recovery session stands in for the Access token.
			if mode.Mode != settings.ModeCloudflare || sess.Kind == auth.KindRecovery {
				return s.identity(ctx, sess.UserID, Identity{SessionID: sess.ID, Recovery: sess.Kind == auth.KindRecovery, Link: sess.Link, Fresh: sess.Fresh(s.now()), CookieTTL: slidTTL(sess)})
			}
		case !errors.Is(err, auth.ErrNoSession):
			return Identity{}, false, err
		}
	}
	if mode.Mode != settings.ModeCloudflare {
		return Identity{}, false, nil
	}
	tok := cfaccess.TokenFrom(r)
	if tok == "" {
		return Identity{}, false, nil
	}
	claims, err := s.verifier.Verify(ctx, tok, mode.CFTeamDomain, mode.WebAudience)
	if err != nil {
		return Identity{}, false, nil
	}
	u, err := s.auth.GetUserByEmail(ctx, claims.Email)
	if errors.Is(err, auth.ErrNotFound) {
		s.accessRefused(ctx, claims.Email)
		return Identity{}, false, nil
	}
	if err != nil {
		return Identity{}, false, err
	}
	id, ok, err := s.identity(ctx, u.ID, Identity{Fresh: s.now().Sub(claims.IssuedAt) <= freshWindow})
	switch {
	case err != nil:
	case !ok:
		s.accessRefused(ctx, claims.Email)
	default:
		s.accessSignedIn(ctx, u.ID, claims)
	}
	return id, ok, err
}

func (s *Server) identity(ctx context.Context, userID int64, id Identity) (Identity, bool, error) {
	p, err := s.auth.PrincipalFor(ctx, userID)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		return Identity{}, false, nil
	}
	if err != nil {
		return Identity{}, false, err
	}
	id.Principal = p
	return id, true, nil
}

// linkRoutes are the only routes a passkey-link session may use.
var linkRoutes = map[string]bool{
	"GET /api/me": true, "POST /api/logout": true, "GET /api/passkeys": true,
	"POST /api/passkeys/begin": true, "POST /api/passkeys/finish": true,
	"POST /api/totp/begin": true, "POST /api/totp/confirm": true, "PUT /api/password": true,
}

// guard wraps a route's handler with sign-in and permission checks.
func (s *Server) guard(rt Route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if hasBearer(r) {
			Error(w, http.StatusUnauthorized, "bearer tokens are not accepted here")
			return
		}
		mode, err := s.settings.SignIn(ctx)
		if err != nil {
			Fail(w, err)
			return
		}
		id, ok, err := s.resolve(r, mode)
		if err != nil {
			Fail(w, err)
			return
		}
		if ok {
			if c, err := r.Cookie(SessionCookie); err == nil && id.CookieTTL > 0 {
				// The browser's copy would otherwise end at the sign-in length, whatever the server slides to.
				setAuthCookie(w, SessionCookie, c.Value, id.CookieTTL)
			}
			ctx = context.WithValue(ctx, identityKey, id)
		} else if !rt.Public {
			Error(w, http.StatusUnauthorized, "sign in required")
			return
		}
		if ok && id.Recovery && !rt.Public && !rt.Recovery {
			Error(w, http.StatusForbidden, "a recovery session can only fix sign-in")
			return
		}
		if ok && id.Link && !rt.Public && !linkRoutes[rt.Method+" "+rt.Pattern] {
			Error(w, http.StatusForbidden, "this link only lets you set up how you sign in")
			return
		}
		if ok && !rt.Public && !id.Principal.Has(rt.Perm) {
			Error(w, http.StatusForbidden, "not allowed")
			return
		}
		if ok && !rt.Public && r.ContentLength != 0 {
			setReadDeadline(w, time.Time{})
		}
		rt.Handler(w, r.WithContext(ctx))
	})
}

// protect adds the checks every /api request gets before routing: caching
// headers, client address and the forgery check.
func (s *Server) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		ctx := r.Context()
		if tp, err := s.settings.TrustedProxies(ctx); err != nil {
			slog.Error("web: read trusted proxies", "err", err)
			ctx = context.WithValue(ctx, clientIPKey, resolveIP(r, settings.TrustedProxies{}))
		} else {
			ctx = context.WithValue(ctx, clientIPKey, resolveIP(r, tp))
		}
		r = r.WithContext(ctx)
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			h.Set("Cache-Control", "private, no-store")
			// Tells a page left open across an update; the same hash is in the addresses the shell names.
			h.Set("Archive-Version", s.shell.version)
			if !isSafe(r.Method) {
				pub, err := s.settings.PublicURL(ctx)
				if err != nil {
					Fail(w, err)
					return
				}
				if !csrfOK(r, pub) {
					Error(w, http.StatusForbidden, "cross-site request refused")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

const (
	// accessRefusedEvery is how often one refused email is logged.
	accessRefusedEvery = time.Hour
	// accessSeenMax bounds what is remembered of tokens and refused emails.
	accessSeenMax = 4096
)

// accessSeen remembers which Access tokens and refused emails were logged, so
// each shows once. It resets on restart, which logs a live token once more.
type accessSeen struct {
	mu      sync.Mutex
	tokens  map[string]time.Time // sub|iat -> token expiry
	refused map[string]time.Time // email -> last logged
	seen    map[string]time.Time // user id -> last noted on the account
}

// first reports whether key is new in m (or older than keep), and notes it.
func (a *accessSeen) first(m *map[string]time.Time, key string, now, until time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if *m == nil {
		*m = map[string]time.Time{}
	}
	if t, ok := (*m)[key]; ok && now.Before(t) {
		return false
	}
	if len(*m) >= accessSeenMax {
		for k, t := range *m {
			if !now.Before(t) {
				delete(*m, k)
			}
		}
		if len(*m) >= accessSeenMax {
			clear(*m)
		}
	}
	(*m)[key] = until
	return true
}

// accessSignedIn notes on the account that the person came, at most once an hour
// so that reading pages does not write, and logs their first request with an
// Access token, once per token.
func (s *Server) accessSignedIn(ctx context.Context, uid int64, c cfaccess.Claims) {
	now := s.now()
	if s.access.first(&s.access.seen, strconv.FormatInt(uid, 10), now, now.Add(time.Hour)) {
		if err := s.auth.Seen(ctx, uid, now); err != nil {
			slog.Error("web: note last seen", "err", err)
		}
	}
	if s.seclog == nil {
		return
	}
	until := c.ExpiresAt
	if !until.After(now) {
		until = now.Add(time.Hour)
	}
	if !s.access.first(&s.access.tokens, c.Subject+"|"+strconv.FormatInt(c.IssuedAt.Unix(), 10), now, until) {
		return
	}
	if err := s.seclog.Write(context.WithoutCancel(ctx), seclog.SignIn, &uid, ClientIP(ctx), map[string]any{"kind": "cloudflare"}); err != nil {
		slog.Error("web: write security log", "err", err)
	}
}

// accessRefused logs an Access email that has no enabled account, at most once an hour per email.
func (s *Server) accessRefused(ctx context.Context, email string) {
	if s.seclog == nil {
		return
	}
	now := s.now()
	if !s.access.first(&s.access.refused, strings.ToLower(email), now, now.Add(accessRefusedEvery)) {
		return
	}
	if err := s.seclog.Write(context.WithoutCancel(ctx), seclog.SignInFailed, nil, ClientIP(ctx), map[string]any{"method": "cloudflare", "email": email}); err != nil {
		slog.Error("web: write security log", "err", err)
	}
}
