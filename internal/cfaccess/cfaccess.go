// Package cfaccess verifies the token Cloudflare Access sends with every request.
package cfaccess

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Header is where Cloudflare Access puts its token.
const Header = "Cf-Access-Jwt-Assertion"

const (
	clockSkew    = 60 * time.Second
	keysLast     = time.Hour
	fetchEvery   = 30 * time.Second
	fetchTimeout = 10 * time.Second
	maxListBytes = 1 << 20
	// Old keys keep serving this long when Cloudflare cannot be reached, so an outage there does not lock everyone out.
	keysGrace = 24 * time.Hour
)

// teamRe only admits Cloudflare's own hosts, so a setting cannot point the server at an internal address.
var teamRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?\.cloudflareaccess\.com$`)

// ErrUnreachable marks a token that could not be judged because the team's keys
// could not be fetched.
var ErrUnreachable = errors.New("cfaccess: the keys could not be fetched")

// Claims is what Archive needs from a verified token.
type Claims struct {
	Email     string
	IssuedAt  time.Time
	ExpiresAt time.Time
	Subject   string
}

// TokenFrom returns the Access token of a request, or "".
func TokenFrom(r *http.Request) string { return strings.TrimSpace(r.Header.Get(Header)) }

// Verifier is safe for concurrent use. Team and audience come with each call because settings can change while running.
type Verifier struct {
	client   *http.Client
	certsURL func(team string) string
	now      func() time.Time

	mu    sync.Mutex
	teams map[string]*teamKeys
}

type teamKeys struct {
	mu      sync.Mutex
	byID    map[string]*rsa.PublicKey
	until   time.Time
	lastTry time.Time
	lastErr error
	done    chan struct{} // open while a fetch runs
}

// NewVerifier makes a Verifier that fetches keys from Cloudflare.
func NewVerifier() *Verifier {
	return &Verifier{
		// Only the team's own host may say which keys are genuine, so redirects are not followed.
		client: &http.Client{
			Timeout:       fetchTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		certsURL: func(team string) string { return "https://" + team + "/cdn-cgi/access/certs" },
		now:      time.Now,
		teams:    map[string]*teamKeys{},
	}
}

// NewVerifierFrom is NewVerifier with the key source given, for tests that
// stand in for Cloudflare.
func NewVerifierFrom(certsURL func(team string) string) *Verifier {
	v := NewVerifier()
	v.certsURL = certsURL
	return v
}

// ValidTeam reports whether team is a Cloudflare Access team host.
func ValidTeam(team string) bool { return teamRe.MatchString(team) }

// Verify checks the token's signature, issuer, audience and times. Errors hold no token or key, so they may be logged.
func (v *Verifier) Verify(ctx context.Context, token, team, audience string) (Claims, error) {
	if !ValidTeam(team) {
		return Claims{}, errors.New("cfaccess: invalid team host")
	}
	if audience == "" {
		return Claims{}, errors.New("cfaccess: no audience")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, errors.New("cfaccess: malformed token")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &hdr); err != nil {
		return Claims{}, errors.New("cfaccess: malformed token header")
	}
	if hdr.Alg != "RS256" {
		return Claims{}, errors.New("cfaccess: unsupported algorithm")
	}
	if hdr.Kid == "" {
		return Claims{}, errors.New("cfaccess: token names no key")
	}
	key, err := v.key(ctx, team, hdr.Kid)
	if err != nil {
		return Claims{}, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, errors.New("cfaccess: malformed signature")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return Claims{}, errors.New("cfaccess: bad signature")
	}

	var body struct {
		Iss   string          `json:"iss"`
		Aud   json.RawMessage `json:"aud"`
		Sub   string          `json:"sub"`
		Email string          `json:"email"`
		Exp   *int64          `json:"exp"`
		Nbf   *int64          `json:"nbf"`
		Iat   *int64          `json:"iat"`
	}
	if err := decodePart(parts[1], &body); err != nil {
		return Claims{}, errors.New("cfaccess: malformed token body")
	}
	if body.Iss != "https://"+team {
		return Claims{}, errors.New("cfaccess: wrong issuer")
	}
	if !hasAudience(body.Aud, audience) {
		return Claims{}, errors.New("cfaccess: wrong audience")
	}
	now := v.now()
	if body.Exp == nil || !now.Before(time.Unix(*body.Exp, 0).Add(clockSkew)) {
		return Claims{}, errors.New("cfaccess: token expired")
	}
	if body.Nbf != nil && now.Add(clockSkew).Before(time.Unix(*body.Nbf, 0)) {
		return Claims{}, errors.New("cfaccess: token not yet valid")
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email == "" {
		return Claims{}, errors.New("cfaccess: token names no email address")
	}
	c := Claims{Email: email, Subject: body.Sub, ExpiresAt: time.Unix(*body.Exp, 0)}
	if body.Iat != nil {
		c.IssuedAt = time.Unix(*body.Iat, 0)
	}
	return c, nil
}

func decodePart(s string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

func hasAudience(raw json.RawMessage, want string) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == want
	}
	var many []string
	if json.Unmarshal(raw, &many) != nil {
		return false
	}
	for _, a := range many {
		if a == want {
			return true
		}
	}
	return false
}

func (v *Verifier) key(ctx context.Context, team, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	tk := v.teams[team]
	if tk == nil {
		tk = &teamKeys{}
		v.teams[team] = tk
	}
	v.mu.Unlock()

	for {
		tk.mu.Lock()
		now := v.now()
		usable := tk.byID != nil && now.Before(tk.until.Add(keysGrace))
		if usable && now.Before(tk.until) {
			if k := tk.byID[kid]; k != nil {
				tk.mu.Unlock()
				return k, nil
			}
		}
		// A fetch in flight, or one tried too recently, is not repeated: the keys held answer.
		if tk.done != nil || (!tk.lastTry.IsZero() && now.Sub(tk.lastTry) < fetchEvery) {
			if usable {
				k := tk.byID[kid]
				tk.mu.Unlock()
				if k != nil {
					return k, nil
				}
				return nil, errors.New("cfaccess: unknown key")
			}
			if done := tk.done; done != nil {
				tk.mu.Unlock()
				select {
				case <-done:
					continue
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			err := tk.lastErr
			tk.mu.Unlock()
			if err == nil {
				err = errors.New("unknown key")
			}
			return nil, fmt.Errorf("cfaccess: no keys: %w", err)
		}
		done := make(chan struct{})
		tk.done, tk.lastTry = done, now
		tk.mu.Unlock()

		// The fetch is shared, so one caller's disconnect must not fail it for everyone.
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchTimeout)
		byID, err := v.fetch(fctx, team)
		cancel()

		tk.mu.Lock()
		tk.done = nil
		tk.lastErr = err
		if err == nil {
			tk.byID, tk.until = byID, now.Add(keysLast)
		}
		k := tk.byID[kid]
		usable = tk.byID != nil && now.Before(tk.until.Add(keysGrace))
		tk.mu.Unlock()
		close(done)
		if k != nil && usable {
			return k, nil
		}
		if err != nil {
			return nil, fmt.Errorf("cfaccess: fetching keys: %w", err)
		}
		return nil, errors.New("cfaccess: unknown key")
	}
}

func (v *Verifier) fetch(ctx context.Context, team string) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.certsURL(team), nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= http.StatusInternalServerError {
		return nil, fmt.Errorf("%w: status %d", ErrUnreachable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxListBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxListBytes {
		return nil, errors.New("key list too large")
	}
	var answer struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, errors.New("not a list of keys")
	}
	byID := map[string]*rsa.PublicKey{}
	for _, j := range answer.Keys {
		n, errN := base64.RawURLEncoding.DecodeString(j.N)
		e, errE := base64.RawURLEncoding.DecodeString(j.E)
		exp := new(big.Int).SetBytes(e)
		if j.Kid == "" || j.Kty != "RSA" || errN != nil || errE != nil || len(n) == 0 || !exp.IsInt64() {
			continue
		}
		byID[j.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(exp.Int64())}
	}
	if len(byID) == 0 {
		return nil, errors.New("no usable key")
	}
	return byID, nil
}

// NormalizeTeam turns what a person types (the bare team name, its host or an
// address) into the team host. ValidTeam still says whether it is one.
func NormalizeTeam(team string) string {
	team = strings.ToLower(strings.TrimSpace(team))
	if _, after, ok := strings.Cut(team, "://"); ok {
		team = after
	}
	team, _, _ = strings.Cut(team, "/")
	team = strings.TrimSuffix(team, ".")
	if team != "" && !strings.Contains(team, ".") {
		team += ".cloudflareaccess.com"
	}
	return team
}
