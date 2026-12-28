package oauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
)

// request is an authorization request after its checks.
type request struct {
	ClientID, ClientName, RedirectURI, State, Challenge, Resource string
}

var errBadRequest = errors.New("invalid authorization request")

// parse checks everything that decides whether the redirect address can be
// trusted. Failures here are shown to the person, never redirected.
func (s *Server) parse(r *http.Request, q url.Values) (request, error) {
	ctx := r.Context()
	req := request{
		ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"), State: q.Get("state"),
		Challenge: q.Get("code_challenge"), Resource: q.Get("resource"),
	}
	var uris string
	err := s.DB.R.QueryRowContext(ctx, `SELECT name, redirect_uris FROM oauth_clients WHERE client_id = ?`,
		req.ClientID).Scan(&req.ClientName, &uris)
	if err != nil {
		return req, errBadRequest
	}
	var registered []string
	_ = json.Unmarshal([]byte(uris), &registered)
	allowed, err := s.allowedRedirects(ctx)
	if err != nil {
		return req, err
	}
	si, err := s.Settings.SignIn(ctx)
	if err != nil {
		return req, err
	}
	// Both lists are checked, so narrowing the setting stops old clients too.
	if !redirectOK(registered, allowed, req.RedirectURI, si.AllowLoopbackRedirects) {
		return req, errBadRequest
	}
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || !validChallenge(req.Challenge) {
		return req, errBadRequest
	}
	if req.Resource != "" {
		base, err := s.base(ctx)
		if err != nil {
			return req, err
		}
		got := canonicalResource(req.Resource)
		if got != canonicalResource(base+"/mcp") && got != canonicalResource(base) {
			return req, errBadRequest
		}
		req.Resource = got
	}
	return req, nil
}

// redirectOK accepts an exact match in both lists, or, when loopback is on, a
// loopback address whose port differs from a registered loopback address on the
// same host.
func redirectOK(registered, allowed []string, uri string, loopback bool) bool {
	if slices.Contains(registered, uri) && slices.Contains(allowed, uri) {
		return true
	}
	h := loopbackHost(uri)
	if !loopback || h == "" {
		return false
	}
	return slices.ContainsFunc(registered, func(r string) bool { return loopbackHost(r) == h })
}

// validChallenge accepts the 43 characters of an unpadded base64url SHA-256.
func validChallenge(c string) bool {
	if len(c) != 43 {
		return false
	}
	for _, r := range c {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}

func pageHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errBadRequest) {
		refuse(w, r, http.StatusBadRequest, "This connection request is not valid.")
		return
	}
	refuse(w, r, http.StatusInternalServerError, "Archive could not complete the request.")
}

// refuse shows why a consent request stops here. It takes nothing from the request.
func refuse(w http.ResponseWriter, r *http.Request, status int, why string) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = refused.Execute(w, map[string]any{"Theme": theme(r), "Why": why})
}

// theme is the app's choice, which it keeps in a cookie for these pages: they run no script.
func theme(r *http.Request) string {
	if c, err := r.Cookie("theme"); err == nil && (c.Value == "light" || c.Value == "system") {
		return c.Value
	}
	return "dark"
}

const pageTop = `<!doctype html>
<html lang="en-GB" data-theme="{{.Theme}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="dark light"><title>Connect to Archive</title>
<link rel="stylesheet" href="/css/tokens.css"><link rel="stylesheet" href="/css/app.css"><link rel="stylesheet" href="/css/consent.css">
</head>
<body><div class="bg dim" aria-hidden="true"><div class="lights"><div class="near"></div><div class="far"></div></div></div>
<main class="consent"><span class="brand"><span class="brand-mark" aria-hidden="true"></span>Archive</span><div class="card pad">
`

var refused = template.Must(template.New("refused").Parse(pageTop + `<h1>Go back to Claude and connect again</h1>
<p>{{.Why}}</p>
</div></main></body></html>`))

var consent = template.Must(template.New("consent").Parse(pageTop + `<h1>Connect {{.Client}} to Archive?</h1>
<p>{{.Client}} will act as you, with the access you have.</p>
<div class="who"><p>Signed in as {{.Who}}</p>
<button class="btn small" type="submit" form="ask" name="decision" value="switch">Sign out and use another account</button></div>
<div><h2>It can</h2><ul>{{range .Can}}
<li>{{.}}</li>{{end}}
</ul></div>
<div><h2>It cannot</h2><ul>{{range .Cannot}}
<li>{{.}}</li>{{end}}
</ul></div>
<p class="hint">You can disconnect it at any time in Settings, under Claude.</p>
<form id="ask" method="post" action="/oauth/authorize">
<input type="hidden" name="client_id" value="{{.R.ClientID}}">
<input type="hidden" name="redirect_uri" value="{{.R.RedirectURI}}">
<input type="hidden" name="state" value="{{.R.State}}">
<input type="hidden" name="code_challenge" value="{{.R.Challenge}}">
<input type="hidden" name="code_challenge_method" value="S256">
<input type="hidden" name="response_type" value="code">
<input type="hidden" name="resource" value="{{.R.Resource}}">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<div class="actions"><button class="btn ghost" type="submit" name="decision" value="deny">Don’t allow</button>
<button class="btn primary" type="submit" name="decision" value="allow">Allow</button></div>
</form></div></main></body></html>`))

// access says in plain words what the tools let Claude do for p, and what they never will.
func access(p authz.Principal) (can, cannot []string) {
	for _, a := range []struct {
		perm authz.Perm
		line string
	}{
		{authz.View, "Find and read your documents"},
		{authz.Upload, "Upload new documents"},
		{authz.Edit, "Edit and tag your documents"},
		{authz.Trash, "Move documents to the Trash"},
		{authz.Restore, "Put documents back from the Trash"},
		{authz.ManageSettings, "Add, change, fill in, merge and delete attributes and what is in them"},
	} {
		if p.Has(a.perm) {
			can = append(can, a.line)
		}
	}
	if len(can) == 0 {
		can = []string{"Nothing until your account is given access"}
	}
	never := "Delete documents for good"
	switch {
	case p.Perms&(authz.Upload|authz.Edit|authz.Trash|authz.Restore) != 0:
	case p.Admin():
		never = "Add, change or delete documents"
	default:
		never = "Add, change or delete anything"
	}
	settings := "Change settings, users or sign-in"
	if p.Admin() {
		settings = "Change other settings, users or sign-in"
	}
	return can, []string{never, settings}
}

func (s *Server) authorizeGet(w http.ResponseWriter, r *http.Request) {
	req, err := s.parse(r, r.URL.Query())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	userID, _, ok := s.session(r)
	if !ok {
		s.toSignIn(w, r, r.URL.RequestURI())
		return
	}
	name := req.ClientName
	if name == "" {
		name = "an application"
	}
	p, err := s.Auth.PrincipalFor(r.Context(), userID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.Auth.GetUser(r.Context(), userID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	who := u.Email
	if u.Name != "" {
		who = u.Name + " (" + u.Email + ")"
	}
	can, cannot := access(p)
	pageHeaders(w)
	_ = consent.Execute(w, map[string]any{"Theme": theme(r), "R": req, "Client": name, "Who": who, "CSRF": s.csrfToken(userID, req), "Can": can, "Cannot": cannot})
}

// toSignIn sends the person to sign in, and from there on to next, a path on this site.
func (s *Server) toSignIn(w http.ResponseWriter, r *http.Request, next string) {
	path := s.SignInPath
	if path == "" {
		path = "/"
	}
	http.Redirect(w, r, path+"?next="+url.QueryEscape(next), http.StatusFound)
}

// path is the address on this site that asks for r again.
func (r request) path() string {
	q := url.Values{"client_id": {r.ClientID}, "redirect_uri": {r.RedirectURI}, "state": {r.State},
		"code_challenge": {r.Challenge}, "code_challenge_method": {"S256"}, "response_type": {"code"}, "resource": {r.Resource}}
	return "/oauth/authorize?" + q.Encode()
}

// switchAccount signs the person out and brings whoever signs in next to the same request.
func (s *Server) switchAccount(w http.ResponseWriter, r *http.Request, userID, sessionID int64, req request) {
	if err := s.Auth.RevokeSession(r.Context(), sessionID, userID); err != nil && !errors.Is(err, auth.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	if s.Log != nil {
		_ = s.Log.Write(context.WithoutCancel(r.Context()), seclog.SessionEnded, &userID, s.addr(r), map[string]any{"own": true})
	}
	pageHeaders(w)
	// The sign-in page empties the browser's cache: asked for here, Chrome could hold this answer back for minutes.
	s.toSignIn(w, r, req.path())
}

func (s *Server) session(r *http.Request) (userID, sessionID int64, ok bool) {
	if s.Session == nil {
		return 0, 0, false
	}
	return s.Session(r)
}

// crossSite reports a post the browser itself marks as coming from another
// site. The site sends Referrer-Policy: no-referrer, so a genuine consent post
// carries Origin: null; the csrf token, not the origin, proves that one.
func (s *Server) crossSite(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		base, err := s.base(r.Context())
		return err != nil || o != base
	}
	return r.Header.Get("Sec-Fetch-Site") == "cross-site"
}

const csrfTTL = 30 * time.Minute

func (s *Server) csrfMAC(userID int64, ts string, req request) []byte {
	s.csrfOnce.Do(func() {
		s.csrfKey = make([]byte, 32)
		_, _ = rand.Read(s.csrfKey)
	})
	m := hmac.New(sha256.New, s.csrfKey)
	for _, f := range []string{strconv.FormatInt(userID, 10), ts, req.ClientID, req.RedirectURI, req.State, req.Challenge, req.Resource} {
		_, _ = m.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return m.Sum(nil)
}

// csrfToken binds the consent form to the person and to this exact request.
func (s *Server) csrfToken(userID int64, req request) string {
	ts := strconv.FormatInt(s.now().Unix(), 10)
	return ts + "." + hex.EncodeToString(s.csrfMAC(userID, ts, req))
}

func (s *Server) csrfValid(userID int64, req request, token string) bool {
	ts, mac, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	at, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || s.now().Unix()-at > int64(csrfTTL.Seconds()) || at > s.now().Unix()+60 {
		return false
	}
	got, err := hex.DecodeString(mac)
	return err == nil && hmac.Equal(got, s.csrfMAC(userID, ts, req))
}

func (s *Server) authorizePost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, errBadRequest)
		return
	}
	const notOurs = "This page has expired or did not come from Archive."
	if s.crossSite(r) {
		refuse(w, r, http.StatusForbidden, notOurs)
		return
	}
	const signedOut = "You are no longer signed in to Archive."
	userID, sessionID, ok := s.session(r)
	// Someone signed out already who asks for another account has only the signing in left to do.
	another := r.PostForm.Get("decision") == "switch"
	if !ok && !another {
		refuse(w, r, http.StatusUnauthorized, signedOut)
		return
	}
	req, err := s.parse(r, r.PostForm)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		s.toSignIn(w, r, req.path())
		return
	}
	if !s.csrfValid(userID, req, r.PostForm.Get("csrf")) {
		refuse(w, r, http.StatusForbidden, notOurs)
		return
	}
	if another {
		s.switchAccount(w, r, userID, sessionID, req)
		return
	}
	dest, _ := url.Parse(req.RedirectURI)
	q := dest.Query()
	if req.State != "" {
		q.Set("state", req.State)
	}
	if r.PostForm.Get("decision") != "allow" {
		q.Set("error", "access_denied")
	} else {
		code, h := auth.NewToken()
		err := s.DB.Write(r.Context(), func(tx *sql.Tx) error {
			origin, err := s.Auth.SessionOrigin(r.Context(), tx, sessionID, userID)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(r.Context(), `INSERT INTO oauth_codes
				(code_hash, client_id, user_id, challenge, redirect_uri, resource, expires_at, origin) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				h, req.ClientID, userID, req.Challenge, req.RedirectURI, req.Resource, s.now().Add(codeTTL).Unix(), origin)
			return err
		})
		if errors.Is(err, auth.ErrNoSession) {
			refuse(w, r, http.StatusUnauthorized, signedOut)
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		q.Set("code", code)
		s.logConnected(r.Context(), userID, r, strings.TrimSpace(req.ClientName))
	}
	dest.RawQuery = q.Encode()
	pageHeaders(w)
	http.Redirect(w, r, dest.String(), http.StatusFound)
}
