package web

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

// The sign-in screen says "own" for direct mode and "sso" for Cloudflare.
func (s *settingsAPI) signinResponse(ctx context.Context) (api.SigninSettings, error) {
	cfg, err := s.Store.SignIn(ctx)
	if err != nil {
		return api.SigninSettings{}, err
	}
	pub, err := s.Store.PublicURL(ctx)
	if err != nil {
		return api.SigninSettings{}, err
	}
	out := api.SigninSettings{Mode: "own", Gateway: api.Gateway{TeamName: cfg.CFTeamDomain, Audiences: []string{}},
		Passkeys: cfg.Passkeys, PasswordCode: cfg.PasswordCode, SessionDays: cfg.SessionDays, PublicURL: pub, AllowLoopbackRedirects: cfg.AllowLoopbackRedirects}
	if cfg.Mode == settings.ModeCloudflare {
		out.Mode = "sso"
	}
	for _, a := range []string{cfg.WebAudience, cfg.MCPAudience} {
		if a != "" {
			out.Gateway.Audiences = append(out.Gateway.Audiences, a)
		}
	}
	out.Version = signinVersion(cfg, pub)
	return out, nil
}

// signinVersion stands for the sign-in settings as they are saved.
func signinVersion(cfg settings.SignIn, publicURL string) string {
	return versionOf([]any{cfg, publicURL})
}

func (s *settingsAPI) getSignin(w http.ResponseWriter, r *http.Request) {
	out, err := s.signinResponse(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// gatewayProblem says what is wrong with a gateway, or "" when it can be used.
func gatewayProblem(g api.Gateway) string {
	if !cfaccess.ValidTeam(cfaccess.NormalizeTeam(g.TeamName)) {
		return "the team domain is not valid: it looks like yourteam.cloudflareaccess.com"
	}
	if len(g.Audiences) == 0 || len(g.Audiences) > 2 || strings.TrimSpace(g.Audiences[0]) == "" {
		return "add the web application's AUD tag, then optionally the Claude connector's"
	}
	return ""
}

// signinChange is a sign-in setting that passed every check, beside the saved one.
type signinChange struct {
	cur, next settings.SignIn
	pub       string // "" keeps the saved public address
}

// judgeSignin checks a change to sign-in without saving it. checking is the
// person asking whether it would work, which takes nothing on trust.
func (s *settingsAPI) judgeSignin(r *http.Request, req api.SigninSettings, checking bool) (signinChange, error) {
	var c signinChange
	ctx := r.Context()
	if req.SessionDays < 0 || req.SessionDays > maxSessionDays {
		return c, settingsBad("session length must be between 1 and 365 days")
	}
	if req.Mode == "own" && !req.Passkeys && !req.PasswordCode {
		return c, settingsBad("keep at least one way to sign in")
	}
	if strings.TrimSpace(req.PublicURL) != "" { // left out: keep what is saved
		pub, err := settings.NormalizePublicURL(req.PublicURL)
		if err != nil {
			return c, settingsBad(err.Error())
		}
		c.pub = pub
	}
	c.next = settings.SignIn{Mode: settings.ModeDirect, Passkeys: req.Passkeys, PasswordCode: req.PasswordCode, SessionDays: req.SessionDays, AllowLoopbackRedirects: req.AllowLoopbackRedirects}
	switch req.Mode {
	case "own":
	case "sso":
		if msg := gatewayProblem(req.Gateway); msg != "" {
			return c, settingsBad(msg)
		}
		c.next.Mode, c.next.CFTeamDomain, c.next.WebAudience = settings.ModeCloudflare, cfaccess.NormalizeTeam(req.Gateway.TeamName), strings.TrimSpace(req.Gateway.Audiences[0])
		if len(req.Gateway.Audiences) > 1 {
			c.next.MCPAudience = strings.TrimSpace(req.Gateway.Audiences[1])
		}
	default:
		return c, settingsBad("mode must be own or sso")
	}
	cur, err := s.Store.SignIn(ctx)
	if err != nil {
		return c, err
	}
	curPub, err := s.Store.PublicURL(ctx)
	if err != nil {
		return c, err
	}
	// Before any question of who the change would lock out, which was not asked of what is here now.
	if req.Version != "" && req.Version != signinVersion(cur, curPub) {
		return c, errStale
	}
	c.cur = cur
	moved := c.next.Mode != cur.Mode || c.pub != "" && c.pub != curPub ||
		c.next.Mode == settings.ModeCloudflare && (c.next.CFTeamDomain != cur.CFTeamDomain || c.next.WebAudience != cur.WebAudience || c.next.MCPAudience != cur.MCPAudience)
	// The recover command's session must be able to repair sign-in whoever it is for.
	if id, _ := IdentityFrom(ctx); moved && (!id.Recovery || id.Link) && !coversEverything(&id.Principal) {
		return c, &apiErr{http.StatusForbidden, "only someone with every permission and every collection can change the sign-in mode, the gateway or the public address"}
	}
	if c.next.Mode == settings.ModeCloudflare {
		return c, s.gatewayLockout(r, cur, c.next, checking, moved)
	}
	newPub := c.pub
	if newPub == "" {
		newPub = curPub
	}
	from := settings.Origin(r.Header.Get("Origin"))
	if err := s.ownLockout(ctx, cur, c.next, curPub, newPub, from); err != nil {
		return c, err
	}
	return c, s.unprovenAddress(ctx, cur, c.next, curPub, newPub, from)
}

// passwordFirst is how to get the second way in that a change of address can need.
func passwordFirst(passwordsOn bool) string {
	if passwordsOn {
		return "set a password and 6-digit code under Your account"
	}
	return "turn on Password + 6-digit code under Settings, Sign-in, and save, then set a password and code under Your account"
}

// unprovenAddress refuses a save that takes something away and leaves passkeys as the only
// way in, while nothing shows that the address they are checked against is right: a wrong
// port or scheme keeps each passkey and has every one refused.
func (s *settingsAPI) unprovenAddress(ctx context.Context, cur, next settings.SignIn, curPub, newPub, from string) error {
	to := settings.Origin(newPub)
	// With no address saved there was none for a passkey to have been made at.
	moved := curPub != "" && settings.Origin(curPub) != to
	if !next.Passkeys || !moved && cur.Mode == next.Mode && (next.PasswordCode || !cur.PasswordCode) {
		return nil
	}
	id, _ := IdentityFrom(ctx)
	ok, err := s.canSignIn(ctx, id.Principal.UserID, next.PasswordCode, "")
	if err != nil || ok {
		return err
	}
	proven, err := s.proven(ctx, id.Principal.UserID, to, from)
	if err != nil || proven {
		return err
	}
	msg := "passkeys would be your only way in, and from here Archive can’t tell that they will work at " + to +
		": open Archive there and save from there. If nothing answers there, correct the Public address first"
	if moved {
		msg += ", or " + passwordFirst(cur.PasswordCode)
	}
	return settingsBad(msg)
}

// proven reports that passkeys are known to work at the origin: the page asking is there,
// or the person has had a passkey checked there.
func (s *settingsAPI) proven(ctx context.Context, userID int64, origin, from string) (bool, error) {
	if from == origin {
		return true, nil
	}
	var n int
	err := s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM passkeys WHERE user_id = ? AND origin = ?`, userID, origin).Scan(&n)
	return n > 0, err
}

// gatewayLockout refuses a gateway that would not let this very request back
// in. The connector's audience is on no request from a browser, so it goes unchecked.
// Saving the gateway as it already is takes nothing away, so it needs no token; one that
// is there is still held to it when the address or the connector's audience moves.
func (s *settingsAPI) gatewayLockout(r *http.Request, cur, next settings.SignIn, checking, moved bool) error {
	saved := cur.Mode == next.Mode && cur.CFTeamDomain == next.CFTeamDomain && cur.WebAudience == next.WebAudience
	tok := cfaccess.TokenFrom(r)
	if saved && !checking && (tok == "" || !moved) {
		return nil
	}
	ctx := r.Context()
	if tok == "" || s.Verifier == nil {
		return settingsBad("this request did not come through the gateway, so these values can't be checked: open Archive through the gateway and save from there")
	}
	claims, err := s.Verifier.Verify(ctx, tok, next.CFTeamDomain, next.WebAudience)
	if errors.Is(err, cfaccess.ErrUnreachable) {
		return settingsBad("Cloudflare could not be reached to check these values: try again in a moment")
	}
	if err != nil {
		msg := "the gateway's sign-in on this request does not match these values: check the team domain and the web application's audience tag"
		// Through the application in use, a request can never carry a new one's token.
		if cur.Mode == settings.ModeCloudflare {
			msg += ". To move to a new gateway application, put it in front of Archive, open Archive through it with the link " + recoverAt(r.Header.Get("Origin")) + " prints on the server, and save there"
		}
		return settingsBad(msg)
	}
	refused := settingsBad("the gateway signed you in as " + claims.Email + ", an address that cannot manage everything here: at the gateway, use the email of an account with every permission and every collection")
	u, err := s.Auth.GetUserByEmail(ctx, claims.Email)
	if errors.Is(err, auth.ErrNotFound) {
		return refused
	}
	if err != nil {
		return err
	}
	p, err := s.Auth.PrincipalFor(ctx, u.ID)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) {
		return refused
	}
	if err != nil {
		return err
	}
	if (!saved || moved) && !coversEverything(&p) {
		return refused
	}
	return nil
}

// ownLockout refuses to take away ways of signing in from the person saving,
// or from every owner. from is the origin of the page asking.
func (s *settingsAPI) ownLockout(ctx context.Context, cur, next settings.SignIn, curPub, newPub, from string) error {
	// A passkey only works at the host name it was made on.
	movedHost := curPub != "" && hostname(curPub) != hostname(newPub)
	// The recover command's session, at the new address, adds a passkey there with nothing
	// more, so it may move an Archive whose old passkeys are no use any longer.
	if id, _ := IdentityFrom(ctx); movedHost && cur.Mode == next.Mode && next.Passkeys &&
		id.Recovery && !id.Link && coversEverything(&id.Principal) && from == settings.Origin(newPub) && passkey.Works(newPub) {
		return nil
	}
	if cur.Mode == next.Mode && (next.Passkeys || !cur.Passkeys) && (next.PasswordCode || !cur.PasswordCode) && !movedHost {
		return nil
	}
	passkeyHost := ""
	if next.Passkeys {
		passkeyHost = hostname(newPub)
	}
	id, _ := IdentityFrom(ctx)
	// The saver first, then every other owner when the saver is not one.
	people := []int64{id.Principal.UserID}
	if !coversEverything(&id.Principal) {
		owners, err := s.owners(ctx)
		if err != nil {
			return err
		}
		people = append(people, owners...)
	}
	ok, err := s.canSignIn(ctx, people[0], next.PasswordCode, passkeyHost)
	if err != nil {
		return err
	}
	ownerOK := len(people) == 1
	for _, u := range people[1:] {
		if ownerOK {
			break
		}
		if ownerOK, err = s.canSignIn(ctx, u, next.PasswordCode, passkeyHost); err != nil {
			return err
		}
	}
	if ok && ownerOK {
		return nil
	}
	// A passkey whose host is not yet known can still be shown to work here.
	blocked := people[:1]
	if ok {
		blocked = people[1:]
	}
	unknown := false
	for _, u := range blocked {
		unknown = unknown || next.Passkeys && s.count(ctx, "SELECT count(*) FROM passkeys WHERE host = '' AND user_id = "+strconv.FormatInt(u, 10)) > 0
	}
	if unknown && !movedHost {
		loses := false
		if cur.Mode == next.Mode && cur.PasswordCode && !next.PasswordCode && cur.Passkeys {
			for _, u := range people {
				has, err := s.canSignIn(ctx, u, true, "")
				if err != nil {
					return err
				}
				loses = loses || has
			}
			if !loses {
				return nil
			}
		}
		return settingsBad(showPasskeyWorks(cur, next, ok))
	}
	switch {
	case ok:
		return settingsBad("nobody with every permission and every collection would be able to sign in")
	case movedHost:
		return settingsBad("passkeys only work at the address they were made on: before changing the address, " + passwordFirst(cur.PasswordCode) +
			", and leave that method on. If Archive has already moved, run " + recoverAt(newPub) + " on the server and save the address from that link")
	case next.Passkeys && s.count(ctx, "SELECT count(*) FROM passkeys WHERE user_id = "+strconv.FormatInt(id.Principal.UserID, 10)) > 0:
		return settingsBad("your passkey was made for another address: under Your account, remove it and add a new one, or add a password with a 6-digit code, then save again")
	}
	return settingsBad("you would have no way left to sign in: add a passkey, or a password with a 6-digit code, under Your account first")
}

// showPasskeyWorks says how a passkey of unknown host gets its host recorded:
// by a sign-in, or behind a gateway by the check made before adding another.
// saverOK means it is another owner's passkey that is in question.
func showPasskeyWorks(cur, next settings.SignIn, saverOK bool) string {
	who, theirs := "", "your"
	if saverOK {
		who, theirs = "someone with every permission and every collection has to ", "their"
	}
	switch {
	case cur.Mode != next.Mode:
		return who + "press Add a passkey under Your account and pass the check with " + theirs + " existing passkey, which records that it works here, then save again"
	case !cur.Passkeys:
		return "save with passkeys and passwords both on first, then " + who + "sign in with " + theirs + " passkey, then turn passwords off"
	}
	return who + "sign in once with " + theirs + " passkey, then save again"
}

// owners lists the enabled accounts with every permission and every collection.
func (s *settingsAPI) owners(ctx context.Context) ([]int64, error) {
	users, err := s.Auth.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, u := range users {
		if u.Disabled {
			continue
		}
		p, err := s.Auth.PrincipalFor(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		if coversEverything(&p) {
			out = append(out, u.ID)
		}
	}
	return out, nil
}

func hostname(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// canSignIn says whether the person holds something one of the allowed methods
// accepts. passkeyHost is where passkeys must work; "" counts none.
func (s *settingsAPI) canSignIn(ctx context.Context, userID int64, passwordCode bool, passkeyHost string) (bool, error) {
	if passwordCode {
		u, err := s.Auth.GetUser(ctx, userID)
		if err != nil {
			return false, err
		}
		if u.HasPassword {
			if ok, err := s.Auth.TOTPReadable(ctx, userID); ok || err != nil {
				return ok, err
			}
		}
	}
	if passkeyHost == "" {
		return false, nil
	}
	var n int
	err := s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM passkeys WHERE user_id = ? AND host = ?`, userID, passkeyHost).Scan(&n)
	return n > 0, err
}

func (s *settingsAPI) putSignin(w http.ResponseWriter, r *http.Request) {
	var req api.SigninSettings
	if !settingsDecode(w, r, &req) {
		return
	}
	ctx := r.Context()
	// Judged twice: first where the gateway's keys may be fetched, then again with
	// nothing else able to write, so that what allows the change still holds when it is saved.
	judge := *s
	if s.Verifier != nil {
		judge.Verifier = &askedOnce{Verifier: s.Verifier}
	}
	if _, err := judge.judgeSignin(r, req, false); err != nil {
		settingsFail(w, err)
		return
	}
	var cur, next settings.SignIn
	err := s.Store.Change(ctx, func() (map[string]any, error) {
		c, err := judge.judgeSignin(r, req, false)
		if err != nil {
			return nil, err
		}
		cur, next = c.cur, c.next
		if next.SessionDays == 0 { // left out: keep what is saved
			next.SessionDays = cur.SessionDays
		}
		values := map[string]any{settings.KeySignIn: next}
		if c.pub != "" {
			values[settings.KeyPublicURL] = c.pub
		}
		return values, nil
	})
	if err != nil {
		settingsFail(w, err)
		return
	}
	if cur.Mode != next.Mode {
		if err := s.signOutOthers(r); err != nil {
			settingsFail(w, err)
			return
		}
		if s.OAuth != nil {
			if err := s.OAuth.RevokeAll(ctx); err != nil {
				settingsFail(w, err)
				return
			}
		}
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "signin", "mode": next.Mode})
	s.getSignin(w, r)
}

// askedOnce answers a second check of the request's token from the first, which may
// have fetched keys.
type askedOnce struct {
	Verifier
	asked  bool
	claims cfaccess.Claims
	err    error
}

func (v *askedOnce) Verify(ctx context.Context, token, team, audience string) (cfaccess.Claims, error) {
	if !v.asked {
		v.claims, v.err = v.Verifier.Verify(ctx, token, team, audience)
		v.asked = true
	}
	return v.claims, v.err
}

// signOutOthers ends every other person's sessions; the caller keeps theirs.
func (s *settingsAPI) signOutOthers(r *http.Request) error {
	p, _ := PrincipalFrom(r.Context())
	users, err := s.Auth.ListUsers(r.Context())
	if err != nil {
		return err
	}
	for _, u := range users {
		if u.ID != p.UserID {
			if err := s.Auth.RevokeAllSessions(r.Context(), u.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// testSignin checks the saved gateway's shape; it makes no network call.
func (s *settingsAPI) testSignin(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 {
		var req api.SigninSettings
		if !settingsDecode(w, r, &req) {
			return
		}
		if req.Mode != "" { // the app sends {} for "what is saved"
			s.testTypedSignin(w, r, req)
			return
		}
	}
	out, err := s.signinResponse(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	res := api.TestResult{OK: true, Message: "Archive manages its own sign-in."}
	if out.Mode == "sso" {
		if msg := gatewayProblem(out.Gateway); msg != "" {
			res = api.TestResult{Message: msg}
		} else {
			res.Message = "The gateway settings look right."
		}
	}
	JSON(w, http.StatusOK, res)
}

// testTypedSignin answers what saving these values would, and saves nothing.
func (s *settingsAPI) testTypedSignin(w http.ResponseWriter, r *http.Request, req api.SigninSettings) {
	c, err := s.judgeSignin(r, req, true)
	var refused *apiErr
	switch {
	case errors.As(err, &refused) && refused.status == http.StatusBadRequest:
		JSON(w, http.StatusOK, api.TestResult{Message: refused.msg})
	case err != nil:
		settingsFail(w, err)
	case c.next.Mode == settings.ModeCloudflare:
		JSON(w, http.StatusOK, api.TestResult{OK: true, Message: "These values would let you in. The Claude connector's AUD tag can't be checked from here."})
	default:
		JSON(w, http.StatusOK, api.TestResult{OK: true, Message: "You could still sign in with these settings."})
	}
}

func (s *settingsAPI) connector(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cs, err := s.OAuth.Clients(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.ConnectorResponse{Clients: []api.ConnectorClient{}, Activity: []api.ConnectorActivity{}}
	if pub := s.publicURL(ctx); pub != "" {
		out.URL = pub + "/mcp"
	}
	if cfg, err := s.Store.SignIn(ctx); err == nil && cfg.Mode == settings.ModeCloudflare {
		out.Mode = "sso"
		if out.Recent, err = s.claudeRecent(ctx); err != nil {
			settingsFail(w, err)
			return
		}
	}
	for _, c := range cs {
		out.Clients = append(out.Clients, s.connectorClient(ctx, c))
	}
	id, _ := IdentityFrom(ctx)
	vis, args := authz.Visible(id.Principal, "d", authz.Live)
	query := "SELECT h.at, h.field, COALESCE(d.title, ''), COALESCE(u.name, '') FROM history h JOIN documents d ON d.id = h.document_id LEFT JOIN users u ON u.id = h.user_id WHERE h.via_claude = 1 AND " + vis + " ORDER BY h.at DESC, h.id DESC LIMIT 20" //nolint:gosec // vis comes from authz.Visible and binds its values
	rows, err := s.DB.R.QueryContext(ctx, query, args...)
	if err != nil {
		settingsFail(w, err)
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var at int64
		var field, title, who string
		if err := rows.Scan(&at, &field, &title, &who); err != nil {
			settingsFail(w, err)
			return
		}
		out.Activity = append(out.Activity, api.ConnectorActivity{At: settingsTime(at), What: claudeDid(field, title), For: who})
	}
	if err := rows.Err(); err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

// claudeWords is the sentence around a title for each history field that is not
// simply one of the document's details.
var claudeWords = map[string][2]string{
	"person":     {"Changed the person on ", ""},
	"trash":      {"Moved ", " to the Trash"},
	"reread":     {"Asked for ", " to be read again"},
	"reclassify": {"Asked for ", " to be filed again"},
	"confirmed":  {"Marked ", " as looking right"},
	"created":    {"Added ", ""},
}

// claudeDid says in the past tense what one of Claude's history entries did.
func claudeDid(field, title string) string {
	w, ok := claudeWords[field]
	if !ok {
		w = [2]string{"Changed the " + field + " of ", ""}
	}
	return w[0] + title + w[1]
}

func (s *settingsAPI) revokeClient(w http.ResponseWriter, r *http.Request) {
	id, err := settingsID(r, "id")
	var who []string
	if err == nil {
		var cs []oauth.Client
		cs, err = s.OAuth.Clients(r.Context()) // read before the connection is gone
		for _, c := range cs {
			if n := s.userName(r.Context(), c.UserID); c.ID == id && n != "" && !slices.Contains(who, n) {
				who = append(who, n)
			}
		}
	}
	if err == nil {
		err = s.OAuth.RevokeClient(r.Context(), id)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "claude_client_revoked", "client": id, "name": joinNames(who)})
	w.WriteHeader(http.StatusNoContent)
}

// logKind and logWhat turn a stored entry kind into the screen's group and wording.
var logKinds = map[string][2]string{
	seclog.SignIn:           {"signin", "Signed in"},
	seclog.SignInFailed:     {"signin", "A sign-in failed"},
	seclog.SettingChanged:   {"settings", "Changed a setting"},
	seclog.UserChanged:      {"users", "Changed a user or group"},
	seclog.UploadLinkIssued: {"upload_links", "Made an upload link"},
	seclog.TrashEmptied:     {"trash", "Emptied the trash"},
	seclog.HeldAccepted:     {"settings", "Accepted held mail"},
	seclog.HeldDropped:      {"settings", "Dropped held mail"},
	seclog.ClaudeConnected:  {"claude", "Connected Claude"},
	seclog.RecoveryLink:     {"signin", "Made a recovery link"},
	seclog.DeletedForever:   {"trash", "Deleted a document forever"},
	seclog.PasskeyAdded:     {"signin", "Added a passkey"},
	seclog.PasskeyRemoved:   {"signin", "Removed a passkey"},
	seclog.AuthenticatorSet: {"signin", "Set up an authenticator code"},
	seclog.PasswordChanged:  {"signin", "Changed a password"},
	seclog.SessionEnded:     {"signin", "Signed out"},
	seclog.FirstAdmin:       {"users", "Created the first admin"},
}

const logPageMax, logPagesMax = 100, 20

func (s *settingsAPI) securityLog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		limit = min(n, logPageMax)
	}
	cursor, _ := strconv.ParseInt(q.Get("cursor"), 10, 64)
	kind := q.Get("kind")
	out := api.SecurityLogResponse{Entries: []api.LogEntry{}}
	if s.Log == nil {
		JSON(w, http.StatusOK, out)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	// The log has no kind filter, so read on until the page is full.
	more := false
	for range logPagesMax {
		es, next, err := s.Log.List(r.Context(), cursor, logPageMax)
		if err != nil {
			settingsFail(w, err)
			return
		}
		for _, e := range es {
			group, what := logWords(e)
			if kind != "" && kind != group {
				continue
			}
			if len(out.Entries) == limit {
				out.NextCursor = strconv.FormatInt(cursor, 10)
				JSON(w, http.StatusOK, out)
				return
			}
			out.Entries = append(out.Entries, api.LogEntry{At: settingsTime(e.At), Who: s.logWho(r.Context(), e), What: what, Kind: group, Where: e.IP,
				Subject: logSubject(e, p), ByClaude: byClaude(e)})
			cursor = e.ID
		}
		more = next != 0
		if !more {
			break
		}
		cursor = next
	}
	if more {
		out.NextCursor = strconv.FormatInt(cursor, 10)
	}
	JSON(w, http.StatusOK, out)
}

// logWho names who did it: the account, else the email that was refused.
func (s *settingsAPI) logWho(ctx context.Context, e seclog.Entry) string {
	if e.UserID != nil {
		if n := s.userName(ctx, *e.UserID); n != "" {
			return n
		}
		return "A removed user"
	}
	if email, _ := e.Detail["email"].(string); email != "" {
		return email
	}
	switch {
	case e.Detail["actor"] == "system/CLI":
		return "The recover command"
	case e.Detail["expired"] == true:
		return "Archive"
	}
	return "Unknown"
}

// count runs a count query; a failure reads as zero so one card cannot hide the rest.
func (s *settingsAPI) count(ctx context.Context, query string) int {
	var n int
	_ = s.DB.R.QueryRowContext(ctx, query).Scan(&n)
	return n
}

// joinNames joins names as "A", "A and B" or "A, B and C".
func joinNames(list []string) string {
	if len(list) < 2 {
		return strings.Join(list, "")
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

// claudeRecent lists the people Claude acted for in the last 30 days, latest first.
func (s *settingsAPI) claudeRecent(ctx context.Context) ([]api.ConnectorRecent, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT u.id, u.name, max(h.at) AS at FROM history h JOIN users u ON u.id = h.user_id WHERE h.via_claude = 1 AND h.at > ? GROUP BY u.id ORDER BY at DESC, u.id`, s.now().Add(-30*24*time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []api.ConnectorRecent
	for rows.Next() {
		var id, at int64
		var name string
		if err := rows.Scan(&id, &name, &at); err != nil {
			return nil, err
		}
		out = append(out, api.ConnectorRecent{User: api.Ref{ID: id, Name: name}, At: settingsTime(at)})
	}
	return out, rows.Err()
}

func mayAddSenders(ctx context.Context) bool {
	p, _ := PrincipalFrom(ctx)
	return p.AllCollections && p.Has(authz.ManageUsers)
}

// health answers the settings overview: one card for each settings page.
func (s *settingsAPI) health(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	last := map[string]health.Status{}
	if s.Health != nil {
		for _, st := range s.Health.Snapshot() {
			last[st.Part] = st
		}
	}
	// failed is the fixed sentence of the first failing part, or "".
	failed := func(parts ...string) string {
		for _, p := range parts {
			if st, ok := last[p]; ok && !st.OK {
				return st.Message
			}
		}
		return ""
	}
	seen := func(part string) bool { _, ok := last[part]; return ok }
	card := func(key, title, state, summary string) api.HealthPart {
		return api.HealthPart{Key: key, Title: title, State: state, Summary: summary, Link: "#/settings/" + key}
	}
	var todo []api.Todo
	add := func(key, text, page string) {
		todo = append(todo, api.Todo{Key: key, Text: text, Link: "#/settings/" + page})
	}
	mailCfg, _ := s.Store.Mail(ctx)
	email := card("email", "Email inbox", "info", "Not set up yet")
	var mailState mail.Status
	if s.Mail != nil {
		mailState, _ = s.Mail.Status(ctx)
	}
	pw, _ := s.statusOf(ctx, secrets.MailPassword, "mail")
	switch {
	case mailCfg.Host != "" && !pw.Set:
		email = card("email", "Email inbox", "bad", "Enter the mail password again.")
	case mailCfg.Host != "" && pw.NeedsReentry:
		email = card("email", "Email inbox", "bad", "Enter the mail password again.")
	case failed(health.Mail) != "":
		email = card("email", "Email inbox", "bad", failed(health.Mail))
	case mailState.Failing > 0 && mailState.State == "error":
		email = card("email", "Email inbox", "warn", mailState.Message)
	case mailCfg.Host != "" && seen(health.Mail):
		email = card("email", "Email inbox", "ok", "Connected")
	case mailCfg.Host != "":
		email = card("email", "Email inbox", "info", "Not checked yet")
	}

	aiCfg, _ := s.Store.AI(ctx)
	var keyed, untried []string
	reenter := ""
	labels := map[string]string{"anthropic": "Anthropic", "openai": "OpenAI"}
	for _, name := range []string{"anthropic", "openai"} {
		if st, err := s.Secrets.Status(ctx, providers[name].secret); err == nil && st.Set {
			keyed = append(keyed, labels[name])
			if st.Untried {
				untried = append(untried, labels[name])
			}
			if st.NeedsReentry {
				reenter = labels[name]
			}
		}
	}
	aiCard := card("ai", "AI providers", "info", "No key saved")
	// missing names the first chosen step whose provider has no key; ready, that
	// every chosen step's provider has answered, or has a key that has been used.
	missing, ready := "", true
	for _, st := range []struct{ provider, does string }{{aiCfg.OCR.Provider, "reading"}, {aiCfg.Classify.Provider, "classifying"}, {aiCfg.Embed.Provider, "search by meaning"}} {
		p, chosen := providers[st.provider]
		if !chosen {
			continue
		}
		if label := labels[st.provider]; !slices.Contains(keyed, label) && missing == "" {
			missing = "the " + label + " key, which " + st.does + " uses"
		}
		if seen(p.part) {
			ready = ready && last[p.part].OK
		} else {
			ready = ready && !slices.Contains(untried, labels[st.provider])
		}
	}
	switch {
	case reenter != "":
		aiCard = card("ai", "AI providers", "bad", "Enter the "+reenter+" key again.")
	case failed(health.AIAnthropic, health.AIOpenAI) != "":
		aiCard = card("ai", "AI providers", "bad", failed(health.AIAnthropic, health.AIOpenAI))
	case missing != "":
		aiCard = card("ai", "AI providers", "bad", "Add "+missing)
	case len(keyed) == 0:
	case aiCfg.OCR.Provider == "" || aiCfg.Classify.Provider == "":
		aiCard = card("ai", "AI providers", "info", "Key saved; no models chosen yet")
	case ready:
		aiCard = card("ai", "AI providers", "ok", "Working")
	default:
		aiCard = card("ai", "AI providers", "info", "Key saved, not tested yet")
	}
	if aiCard.State != "bad" && len(keyed) > 0 && aiCfg.Embed.Provider != "openai" {
		aiCard.Summary += "; search by keyword only"
	}

	claudeCard := card("claude", "Claude connector", "info", "Nobody has connected yet")
	if cs, err := s.OAuth.Clients(ctx); err == nil && len(cs) > 0 {
		var who []string
		for _, c := range cs {
			if n := s.userName(ctx, c.UserID); n != "" && !slices.Contains(who, n) {
				who = append(who, n)
			}
		}
		claudeCard = card("claude", "Claude connector", "ok", "Connected for "+joinNames(who))
	} else if rec, _ := s.claudeRecent(ctx); len(rec) > 0 {
		var who []string
		for _, x := range rec {
			who = append(who, x.User.Name)
		}
		claudeCard = card("claude", "Claude connector", "ok", "Used recently by "+joinNames(who))
	}
	if msg := failed(health.Connector); msg != "" {
		claudeCard = card("claude", "Claude connector", "bad", msg)
	}

	switch {
	case len(keyed) == 0:
		add("ai_key", "Add an AI key, so that documents can be read and filed", "ai")
	case missing != "":
		add("ai_key", "Add "+missing, "ai")
	case aiCfg.OCR.Provider == "" || aiCfg.Classify.Provider == "":
		add("ai_models", "Choose which models read and file documents", "ai")
	}
	// Only someone who holds everything may change the public address.
	if id, _ := IdentityFrom(ctx); s.publicURL(ctx) == "" && coversEverything(&id.Principal) {
		add("public_url", "Set the public address, so that passkeys and Claude work from anywhere", "signin")
	}
	switch {
	case mailCfg.Host == "":
		add("mail", "Set up the email inbox, to send documents in by email", "email")
	// Adding a sender takes the list of people, and sight of every collection.
	case s.count(ctx, `SELECT count(*) FROM mail_senders`) == 0 && mayAddSenders(ctx):
		add("mail_sender", "Say whose email is let in", "email")
	}
	if claudeCard.State == "info" {
		add("claude", "Connect Claude, to find and file documents by asking", "claude")
	}

	people, invites := 0, 0
	// Behind a gateway somebody who has not come yet has no link waiting.
	signIn, _ := s.Store.SignIn(ctx)
	if users, err := s.Auth.ListUsers(ctx); err == nil {
		for _, u := range users {
			if u.Disabled {
				continue
			}
			if m, err := s.managedUser(r, u, nil); err == nil && m.Invited && signIn.Mode != settings.ModeCloudflare {
				invites++
				continue
			}
			people++
		}
	}
	if pending, err := s.Auth.Invites(ctx); err == nil {
		invites += len(pending)
	}
	usersSummary := plural(people, "person", "people")
	if invites > 0 {
		usersSummary += ", " + plural(invites, "invite", "invites") + " waiting"
	}

	signinSummary := "Archive's own: passkey, or password + code"
	if cfg, err := s.Store.SignIn(ctx); err == nil {
		switch {
		case cfg.Mode == settings.ModeCloudflare:
			signinSummary = "Single sign-on through Cloudflare Access"
		case cfg.Passkeys && !cfg.PasswordCode:
			signinSummary = "Archive's own: passkey"
		case !cfg.Passkeys:
			signinSummary = "Archive's own: password + code"
		}
		if n := s.count(ctx, `SELECT count(*) FROM passkeys`); cfg.Mode != settings.ModeCloudflare && n > 0 {
			signinSummary += " · " + plural(n, "passkey", "passkeys")
		}
	}

	// What is filed is counted as far as this person's groups see it.
	me, _ := PrincipalFrom(ctx)
	colCount, ruleCount := `SELECT count(*) FROM collections`, `SELECT count(*) FROM collection_rules`
	if !me.AllCollections {
		var mine []string
		for _, c := range me.Collections {
			mine = append(mine, strconv.FormatInt(c, 10))
		}
		in := " IN (" + strings.Join(mine, ",") + ")"
		colCount, ruleCount = colCount+" WHERE id"+in, ruleCount+" WHERE collection_id"+in
	}
	collections := plural(s.count(ctx, colCount), "collection", "collections")
	if n := s.count(ctx, ruleCount); n > 0 {
		collections += ", " + plural(n, "rule", "rules")
	}
	rules := strconv.Itoa(len(classify.Builtins())) + " built-in"
	if n := s.count(ctx, `SELECT count(*) FROM classification_rules`); n > 0 {
		rules += ", " + strconv.Itoa(n) + " of your own"
	}
	var lists []string
	for _, kind := range []string{"sender", "tag"} {
		if vs, err := s.Taxonomy.List(ctx, me, kind); err == nil && len(vs) > 0 {
			lists = append(lists, plural(len(vs), kind, kind+"s"))
		}
	}
	taxonomy := "No senders or tags yet"
	if len(lists) > 0 {
		taxonomy = strings.Join(lists, " · ")
	}

	logSummary, logAt := "Nothing yet", ""
	if s.Log != nil {
		if es, _, err := s.Log.List(ctx, 0, 1); err == nil && len(es) > 0 {
			_, what := logWords(es[0])
			logAt = settingsTime(es[0].At)
			logSummary = "Last: " + what + " by " + s.logWho(ctx, es[0])
		}
	}

	logCard := card("log", "Security log", "info", logSummary)
	logCard.At = logAt
	JSON(w, http.StatusOK, api.HealthResponse{Parts: []api.HealthPart{
		email, aiCard, claudeCard,
		card("users", "Users and groups", "info", usersSummary),
		card("collections", "Collections", "info", collections),
		card("signin", "Sign-in", "info", signinSummary),
		card("rules", "Classification rules", "info", rules),
		card("taxonomy", "Tags, types and senders", "info", taxonomy),
		logCard,
	}, Todo: todo})
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

const (
	maxProxyCIDRs  = 50
	maxSessionDays = 365
)

// proxyWarning says why the setting leaves everyone behind a proxy looking like the
// proxy, going by this request's headers; "" when it does not. It only reports:
// nothing is trusted because of it.
func proxyWarning(r *http.Request, tp settings.TrustedProxies, out api.ProxySettings) string {
	var arrived string // the header a proxy in front seems to use
	for _, h := range []string{"CF-Connecting-IP", "X-Forwarded-For", "X-Real-IP"} {
		if out.Forwarded[h] != "" {
			arrived = h
			break
		}
	}
	trusted := trusts(tp.CIDRs)(out.Peer)
	named := tp.Header != "" && len(r.Header.Values(tp.Header)) > 0
	// Only the proxy has to bring the header: someone at home who reaches Archive past it does not.
	missing := tp.Header != "" && trusted && !named
	same := out.ClientIP == out.Peer && (arrived != "" || named)
	var said []string
	if missing {
		s := "The header " + tp.Header + " did not arrive with this request."
		if arrived != "" {
			s = "The header " + tp.Header + " did not arrive with this request, but " + arrived + " did: name that one under Address header."
		}
		said = append(said, s)
	}
	switch {
	case same && !trusted:
		s := "A proxy seems to be in front, but Archive takes your address to be " + out.Peer + ", the proxy’s own, so everyone behind it looks the same. If that proxy is yours, put " + out.Peer + " under Proxy addresses"
		if !named {
			s += " and " + arrived + " under Address header"
		}
		said = append(said, s+".")
	case same && !missing:
		said = append(said, "The header "+tp.Header+" names no visitor, so Archive takes your address to be the proxy’s own, "+out.Peer+".")
	}
	return strings.Join(said, " ")
}

// proxyResponse is the setting with how the caller of r appears under it.
func proxyResponse(r *http.Request, tp settings.TrustedProxies) api.ProxySettings {
	out := api.ProxySettings{CIDRs: tp.CIDRs, Header: tp.Header, ClientIP: resolveIP(r, tp),
		Peer: resolveIP(r, settings.TrustedProxies{}), Forwarded: map[string]string{}, Version: versionOf(tp)}
	for _, h := range []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP"} {
		if v := r.Header.Values(h); len(v) > 0 {
			out.Forwarded[h] = strings.Join(v, ", ")
		}
	}
	if out.CIDRs == nil {
		out.CIDRs = []string{}
	}
	out.Warning = proxyWarning(r, tp, out)
	return out
}

func (s *settingsAPI) getProxies(w http.ResponseWriter, r *http.Request) {
	tp, err := s.Store.TrustedProxies(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, proxyResponse(r, tp))
}

func validHeaderName(h string) bool {
	if h == "" || len(h) > 64 {
		return false
	}
	for _, c := range h {
		if c != '-' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// putProxies saves the trusted peers. A bare address is stored as a prefix of
// its own so the client-address resolver, which reads prefixes, sees it.
func (s *settingsAPI) putProxies(w http.ResponseWriter, r *http.Request) {
	var req api.ProxySettings
	if !settingsDecode(w, r, &req) {
		return
	}
	if len(req.CIDRs) > maxProxyCIDRs {
		settingsFail(w, settingsBad("too many addresses"))
		return
	}
	next := settings.TrustedProxies{CIDRs: []string{}}
	for _, c := range req.CIDRs {
		c = strings.TrimSpace(c)
		p, err := netip.ParsePrefix(c)
		if err != nil {
			a, aerr := netip.ParseAddr(c)
			if aerr != nil {
				settingsFail(w, settingsBad("not an address, or a range such as 192.168.1.0/24: "+c))
				return
			}
			if a.Zone() != "" {
				settingsFail(w, settingsBad(c+" has a zone, which cannot be trusted; leave out the % and what follows it"))
				return
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		// An IPv4 address written as IPv6 is the IPv4 one: clients are compared that way.
		if p.Addr().Is4In6() {
			if p.Bits() < 96 {
				settingsFail(w, settingsBad(c+" trusts far too many addresses; write IPv4 addresses as IPv4"))
				return
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		widest := 32 // IPv6
		if p.Addr().Is4() {
			widest = 8
		}
		if p.Bits() < widest {
			settingsFail(w, settingsBad(c+" trusts far too many addresses; use /8 or narrower for IPv4, /32 or narrower for IPv6"))
			return
		}
		next.CIDRs = append(next.CIDRs, p.Masked().String())
	}
	if len(next.CIDRs) > 0 {
		if !validHeaderName(strings.TrimSpace(req.Header)) {
			settingsFail(w, settingsBad("name the header that carries the client address"))
			return
		}
		next.Header = http.CanonicalHeaderKey(strings.TrimSpace(req.Header))
	}
	var old settings.TrustedProxies
	err := s.Store.Change(r.Context(), func() (map[string]any, error) {
		var err error
		if old, err = s.Store.TrustedProxies(r.Context()); err != nil {
			return nil, err
		}
		if req.Version != "" && req.Version != versionOf(old) {
			return nil, errStale
		}
		return map[string]any{settings.KeyTrustedProxies: next}, nil
	})
	if err != nil {
		settingsFail(w, err)
		return
	}
	detail := map[string]any{"setting": "trusted_proxies", "count": len(next.CIDRs),
		"addresses_added": without(next.CIDRs, old.CIDRs), "addresses_removed": without(old.CIDRs, next.CIDRs)}
	if next.Header != old.Header {
		detail["header"] = next.Header
	}
	s.audit(r, seclog.SettingChanged, detail)
	JSON(w, http.StatusOK, proxyResponse(r, next))
}

func (s *settingsAPI) getMaintenance(w http.ResponseWriter, r *http.Request) {
	out := api.MaintenanceResponse{Steps: []api.MaintenanceStep{}}
	if s.Maintenance != nil {
		res, ran, err := s.Maintenance.Last(r.Context())
		if err != nil {
			settingsFail(w, err)
			return
		}
		if ran {
			out.Ran, out.OK, out.At = true, res.OK, res.At.UTC().Format(time.RFC3339)
			for _, st := range res.Steps {
				out.Steps = append(out.Steps, api.MaintenanceStep{Name: st.Name, Detail: st.Detail, Error: st.Error})
			}
		}
	}
	JSON(w, http.StatusOK, out)
}
