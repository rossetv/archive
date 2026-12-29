package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cfaccess"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/maintenance"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/sandbox"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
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
	return c, s.ownLockout(ctx, cur, c.next, curPub, newPub, settings.Origin(r.Header.Get("Origin")))
}

// passwordFirst is how to get the second way in that a change of address can need.
func passwordFirst(passwordsOn bool) string {
	if passwordsOn {
		return "set a password and 6-digit code under Settings, You"
	}
	return "turn on “With a password and a code” under Settings, Sign-in, then set a password and code under Settings, You"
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

// ownLockout refuses to take away ways of signing in from the person saving, or from every
// owner, where Archive signs people in itself. from is the origin of the page asking.
func (s *settingsAPI) ownLockout(ctx context.Context, cur, next settings.SignIn, curPub, newPub, from string) error {
	id, _ := IdentityFrom(ctx)
	saver := id.Principal.UserID
	was, will := signInAt{cur, curPub}, signInAt{next, newPub}
	// With no address saved there was none for a passkey to have been made at.
	moved := curPub != "" && settings.Origin(curPub) != settings.Origin(newPub)
	movedHost := moved && hostname(curPub) != hostname(newPub) // a passkey only works at the host name it was made on
	switched := cur.Mode != next.Mode
	passwordsOff := !switched && cur.PasswordCode && !next.PasswordCode
	// The recover command's session, at the new address, adds a passkey there with nothing
	// more, so it may move an Archive whose old passkeys are no use any longer.
	if movedHost && !switched && !passwordsOff && next.Passkeys &&
		id.Recovery && !id.Link && coversEverything(&id.Principal) && from == settings.Origin(newPub) && passkey.Works(newPub) {
		return nil
	}
	v := s.Auth.Look(ctx)
	judge := func(people []int64, before wayIn) (lockout, error) {
		after, err := wayInOf(v, will, people, saver, 0)
		if err != nil {
			return noLockout, err
		}
		if movedHost && after.reach == untried {
			after.reach = noWay
		}
		return lockoutOf(before, after, will, moved, from), nil
	}
	wayInNow := func(people []int64) (wayIn, error) {
		if switched {
			return wayIn{works, true}, nil // the gateway lets people in
		}
		before, err := wayInOf(v, was, people, saver, 0)
		// Even with nobody able to sign in, a method or host goes only when somebody will be.
		if passwordsOff || movedHost || cur.Passkeys && !next.Passkeys {
			before.reach = max(before.reach, untried)
		}
		return before, err
	}
	before, err := wayInNow([]int64{saver})
	if err != nil {
		return err
	}
	found, err := judge([]int64{saver}, before)
	if err != nil {
		return err
	}
	saverOK := found == noLockout
	if saverOK {
		owners, err := v.Owners()
		if err != nil {
			return err
		}
		if before, err = wayInNow(owners); err != nil {
			return err
		}
		if passwordsOff && !before.anywhere {
			// Anybody's password is lost with the setting, not only an owner's.
			everyone, err := v.Everyone()
			if err != nil {
				return err
			}
			all, err := wayInOf(v, was, everyone, saver, 0)
			if err != nil {
				return err
			}
			before.anywhere = all.anywhere
		}
		if found, err = judge(owners, before); err != nil {
			return err
		}
	}
	switch {
	case found == noLockout:
		return nil
	case found == onlyUntried:
		return settingsBad(showPasskeyWorks(cur, next, saverOK))
	case found == unprovenAddress:
		msg := "passkeys would be the only way in, and from here Archive can’t tell that they will work at " + settings.Origin(newPub) +
			": open Archive there and save from there. If nothing answers there, correct the Public address first"
		if moved {
			msg += ", or " + passwordFirst(cur.PasswordCode)
		}
		return settingsBad(msg)
	case saverOK:
		return settingsBad("Give another admin a way to sign in first: nobody with every permission and every collection would be able to sign in")
	case movedHost:
		return settingsBad("passkeys only work at the address they were made on: before changing the address, " + passwordFirst(cur.PasswordCode) +
			", and leave that method on. If Archive has already moved, run " + recoverAt(newPub) + " on the server and save the address from that link")
	case next.Passkeys && s.count(ctx, "SELECT count(*) FROM passkeys WHERE user_id = "+strconv.FormatInt(saver, 10)) > 0:
		return settingsBad("your passkey was made for another address: under Settings, You, remove it and add a new one, or add a password with a 6-digit code, then save again")
	}
	return settingsBad("you would have no way left to sign in: add a passkey, or a password with a 6-digit code, under Settings, You first")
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
		return who + "press Add a passkey under Settings, You and pass the check with " + theirs + " existing passkey, which records that it works here, then save again"
	case !cur.Passkeys:
		return "turn passkeys and passwords both on first, then " + who + "sign in with " + theirs + " passkey, then turn passwords off"
	}
	return who + "sign in once with " + theirs + " passkey, then save again"
}

func hostname(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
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
		// Who had connected was through the way of signing in that has gone.
		if err := s.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM claude_use`)
			return err
		}); err != nil {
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
		if out.Recent, err = s.claudePeople(ctx); err != nil {
			settingsFail(w, err)
			return
		}
	}
	for _, c := range cs {
		out.Clients = append(out.Clients, s.connectorClient(ctx, c))
	}
	id, _ := IdentityFrom(ctx)
	vis, args := authz.Visible(id.Principal, "d", authz.Live)
	// A move to the Trash leaves its document out of the live ones.
	if me := id.Principal; me.Has(authz.Trash) || me.Has(authz.Restore) || me.Has(authz.EmptyTrash) {
		trash, trashArgs := authz.Visible(me, "d", authz.InTrash)
		vis, args = "("+vis+" OR h.field IN ('trash', 'restored') AND "+trash+")", append(args, trashArgs...)
	}
	// Each line names a document.
	if !id.Principal.Has(authz.View) {
		vis, args = "0", nil
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		settingsFail(w, err)
		return
	}
	query := "SELECT h.at, h.field, COALESCE(d.title, ''), COALESCE(u.name, ''), COALESCE(u.id, 0), h.old, h.new, h.was_set IS 1 FROM history h JOIN documents d ON d.id = h.document_id LEFT JOIN users u ON u.id = h.user_id WHERE h.via_claude = 1 AND h.field NOT IN (SELECT value FROM json_each(?)) AND " + vis + " ORDER BY h.at DESC, h.id DESC LIMIT 20" //nolint:gosec // vis comes from authz.Visible and binds its values
	rows, err := s.DB.R.QueryContext(ctx, query, append([]any{jsonList(offFields(set))}, args...)...)
	if err != nil {
		settingsFail(w, err)
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var at, whoID int64
		var field, title, who string
		var old, now sql.NullString
		var chosen bool
		if err := rows.Scan(&at, &field, &title, &who, &whoID, &old, &now, &chosen); err != nil {
			settingsFail(w, err)
			return
		}
		what := claudeDid(set, field, title)
		if chosen && store.SamePeople(field, old, now) {
			what = store.TookBackAnswer + " on " + title
		}
		out.Activity = append(out.Activity, api.ConnectorActivity{At: settingsTime(at), What: what, For: who, ForID: whoID})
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
	"person":     {"Changed the people of ", ""},
	"trash":      {"Moved ", " to the Trash"},
	"restored":   {"Took ", " out of the Trash"},
	"reread":     {"Asked for ", " to be read again"},
	"reclassify": {"Asked for ", " to be filed again"},
	"confirmed":  {"Marked ", " as looking right"},
	"created":    {"Added ", ""},
}

// claudeDid says in the past tense what one of Claude's history entries did.
func claudeDid(set attributes.Set, field, title string) string {
	w, ok := claudeWords[field]
	// People renamed reads by its new name.
	if word := set.Word(field); !ok || field == "person" && word != "people" {
		w = [2]string{"Changed the " + word + " of ", ""}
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
	seclog.UploadLinkUsed:   {"upload_links", "Used an upload link"},
	seclog.UploadRefused:    {"upload_links", "An upload was refused"},
	seclog.TrashEmptied:     {"trash", "Emptied the trash"},
	seclog.TrashAgreed:      {"trash", "Said yes to deleting what Claude moved to the trash"},
	seclog.TrashAskedAgain:  {"trash", "Took back a yes to deleting"},
	seclog.HeldAccepted:     {"settings", "Accepted held mail"},
	seclog.HeldDropped:      {"settings", "Discarded held mail"},
	seclog.HeldRestored:     {"settings", "Brought back discarded mail"},
	seclog.ClaudeConnected:  {"claude", "Connected Claude"},
	seclog.RecoveryLink:     {"signin", "Made a recovery link"},
	seclog.DeletedForever:   {"trash", "Deleted a document forever"},
	seclog.PasskeyAdded:     {"signin", "Added a passkey"},
	seclog.PasskeyRemoved:   {"signin", "Removed a passkey"},
	seclog.AuthenticatorSet: {"signin", "Set up an authenticator code"},
	seclog.PasswordChanged:  {"signin", "Changed a password"},
	seclog.SessionEnded:     {"signin", "Signed out"},
	seclog.FirstAdmin:       {"users", "Created the first admin"},
	seclog.DocumentCopied:   {"claude", "Copied a document to another app"},
}

const logPageMax = 100

// claudeQuietAfter is how long unused before the overview stops showing Claude's connection as working.
const claudeQuietAfter = 30 * 24 * time.Hour

const unknownFilesGuide = "https://github.com/rossetv/archive/blob/main/docs/backup.md#files-no-document-knows"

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
	var kinds []string
	for stored, words := range logKinds {
		if words[0] == kind {
			kinds = append(kinds, stored)
		}
	}
	// No kinds would list every entry.
	if kind != "" && len(kinds) == 0 {
		JSON(w, http.StatusOK, out)
		return
	}
	es, next, err := s.Log.List(r.Context(), cursor, limit, kinds...)
	if err != nil {
		settingsFail(w, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	for _, e := range es {
		group, what := logWords(e)
		who, whoID := s.logWho(r.Context(), e)
		line := api.LogEntry{At: settingsTime(e.At), Who: who, WhoID: whoID, What: what, Kind: group, Where: e.IP,
			Subject: logSubject(e, p), ByClaude: byClaude(e)}
		if last, ok := e.Detail["last"].(float64); ok {
			line.LastAt = settingsTime(int64(last))
		}
		// The row holds the first address only.
		if e.Detail["many_addresses"] == true {
			line.Where = ""
		}
		out.Entries = append(out.Entries, line)
	}
	if next != 0 {
		out.NextCursor = strconv.FormatInt(next, 10)
	}
	JSON(w, http.StatusOK, out)
}

// logWho names who did it: the account, else the email that was refused. id is
// the account's, 0 where there is none.
func (s *settingsAPI) logWho(ctx context.Context, e seclog.Entry) (name string, id int64) {
	if e.UserID != nil {
		if n := s.userName(ctx, *e.UserID); n != "" {
			return n, *e.UserID
		}
		return "A removed user", 0
	}
	if email, _ := e.Detail["email"].(string); email != "" {
		return email, 0
	}
	switch {
	// Whoever sends to an upload link shows no sign-in.
	case e.Kind == seclog.UploadRefused:
		return "Not signed in", 0
	case e.Detail["actor"] == "system/CLI":
		return "The recover command", 0
	case e.Detail["expired"] == true:
		return "Archive", 0
	}
	return "Unknown", 0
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
	email := card("email", "Email", "info", "Not set up yet")
	var mailState mail.Status
	if s.Mail != nil {
		mailState, _ = s.Mail.Status(ctx)
	}
	secretName, _ := mailCfg.Secret()
	pw, _ := s.statusOf(ctx, secretName, "mail")
	reenter := "Enter the mail password again."
	if mailCfg.IsSES() {
		reenter = "Enter the secret access key again."
	}
	switch {
	case mailCfg.SetUp() && (!pw.Set || pw.NeedsReentry):
		email = card("email", "Email", "bad", reenter)
	case failed(health.Mail) != "":
		email = card("email", "Email", "bad", failed(health.Mail))
	case mailState.Failing > 0 && mailState.State == "error":
		me, _ := PrincipalFrom(ctx)
		email = card("email", "Email", "warn", mailMessage(me, mailState))
	case mailCfg.SetUp() && seen(health.Mail):
		email = card("email", "Email", "ok", "Connected")
	case mailCfg.SetUp():
		email = card("email", "Email", "info", "Not checked yet")
	}

	confirmations := card("confirmations", "Email", "info", "Off")
	if conf, _ := s.Store.Confirmations(ctx); conf.On {
		confirmations.State, confirmations.Summary = "ok", "On"
		if msg := failed(health.Confirmations); msg != "" {
			confirmations.State, confirmations.Summary = "bad", msg
		}
	}

	aiCfg, _ := s.Store.AI(ctx)
	var keyed, untried []string
	reentry := ""
	labels := map[string]string{"anthropic": "Anthropic", "openai": "OpenAI"}
	for _, name := range []string{"anthropic", "openai"} {
		if st, err := s.Secrets.Status(ctx, providers[name].secret); err == nil && st.Set {
			keyed = append(keyed, labels[name])
			if st.Untried {
				untried = append(untried, labels[name])
			}
			if st.NeedsReentry {
				reentry = labels[name]
			}
		}
	}
	aiCard := card("ai", "AI", "info", "No key saved")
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
	case reentry != "":
		aiCard = card("ai", "AI", "bad", "Enter the "+reentry+" key again.")
	case failed(health.AIAnthropic, health.AIOpenAI) != "":
		aiCard = card("ai", "AI", "bad", failed(health.AIAnthropic, health.AIOpenAI))
	case missing != "":
		aiCard = card("ai", "AI", "bad", "Add "+missing)
	case len(keyed) == 0:
	case aiCfg.OCR.Provider == "" || aiCfg.Classify.Provider == "":
		aiCard = card("ai", "AI", "info", "Key saved; no models chosen yet")
	case ready:
		aiCard = card("ai", "AI", "ok", "Working")
	default:
		aiCard = card("ai", "AI", "info", "Key saved, not tested yet")
	}
	if aiCard.State != "bad" && len(keyed) > 0 && aiCfg.Embed.Provider != "openai" {
		aiCard.Summary += "; search by keyword only"
	}

	claudeCard := card("claude", "Claude", "info", "Nobody has connected yet")
	// Behind a gateway Archive holds no connections, only who Claude has come for.
	signIn, _ := s.Store.SignIn(ctx)
	var connected []string
	var lastUsed, lastSince int64 // the latest of anybody's, and of those never used
	lastBy := ""
	if signIn.Mode == settings.ModeCloudflare {
		people, err := s.claudePeople(ctx)
		if err != nil {
			settingsFail(w, err)
			return
		}
		for _, x := range people {
			connected = append(connected, x.User.Name)
		}
		if len(people) > 0 {
			t, _ := time.Parse(time.RFC3339, people[0].At)
			lastUsed, lastBy = t.Unix(), people[0].User.Name
		}
	} else if cs, err := s.OAuth.Clients(ctx); err == nil {
		for _, c := range cs {
			n := s.userName(ctx, c.UserID)
			if n == "" {
				continue
			}
			if !slices.Contains(connected, n) {
				connected = append(connected, n)
			}
			if c.LastUsed == 0 {
				lastSince = max(lastSince, c.Since)
			} else if c.LastUsed > lastUsed {
				lastUsed, lastBy = c.LastUsed, n
			}
		}
	}
	if len(connected) > 0 {
		state, summary, at := "ok", "Connected for "+joinNames(connected), ""
		if max(lastUsed, lastSince) < s.now().Add(-claudeQuietAfter).Unix() {
			state = "info"
		}
		// The page puts the time after the summary.
		if lastUsed > 0 {
			at = settingsTime(lastUsed)
			if len(connected) == 1 {
				summary = "Last used for " + lastBy
			} else {
				summary += ", last used by " + lastBy
			}
		}
		claudeCard = card("claude", "Claude", state, summary)
		claudeCard.At = at
	}
	if msg := failed(health.Connector); msg != "" {
		claudeCard = card("claude", "Claude", "bad", msg)
	}

	// The count is of the whole archive's files, so only for someone who holds all of it.
	if id, _ := IdentityFrom(ctx); s.Maintenance != nil && coversEverything(&id.Principal) {
		last, ran, err := s.Maintenance.Last(ctx)
		if err == nil && ran && last.Unknown > 0 {
			todo = append(todo, api.Todo{Key: "unknown_files", Link: unknownFilesGuide,
				Text: plural(last.Unknown, "stored file belongs", "stored files belong") + " to no document. Look at unknown-files.txt in the data folder first, then upload what you want again, or remove what was deleted with the command in the backup guide"})
		}
		if err == nil && ran && slices.ContainsFunc(last.Steps, func(st maintenance.Step) bool { return st.Name == "orphans" && st.Error != "" }) {
			todo = append(todo, api.Todo{Key: "clean_up", Link: unknownFilesGuide,
				Text: "The nightly clean-up could not go through every stored file. The log says why"})
		}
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
	case !mailCfg.SetUp():
		add("mail", "Set up the email inbox, to send documents in by email", "email")
	// Adding a sender takes the list of people, and sight of every collection.
	case s.count(ctx, `SELECT count(*) FROM mail_senders`) == 0 && mayAddSenders(ctx):
		add("mail_sender", "Say whose email is let in", "email")
	}
	if len(connected) == 0 && claudeCard.State == "info" {
		add("claude", "Connect Claude, to find and file documents by asking", "claude")
	}

	people, invites := 0, 0
	// Behind a gateway somebody who has not come yet has no link waiting.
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

	passkeys := 0
	signinSummary := "Archive's own: passkey, or password + code"
	if cfg, err := s.Store.SignIn(ctx); err == nil {
		switch {
		case cfg.Mode == settings.ModeCloudflare:
			signinSummary = "A gateway in front of Archive (Cloudflare Access)"
		case cfg.Passkeys && !cfg.PasswordCode:
			signinSummary = "Archive's own: passkey"
		case !cfg.Passkeys:
			signinSummary = "Archive's own: password + code"
		}
		if cfg.Mode != settings.ModeCloudflare {
			passkeys = s.count(ctx, `SELECT count(*) FROM passkeys`)
		}
		if passkeys > 0 {
			signinSummary += " · " + plural(passkeys, "passkey", "passkeys")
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
	rules := "No instructions"
	if n := s.count(ctx, `SELECT count(*) FROM classification_rules`); n > 0 {
		rules = plural(n, "instruction", "instructions")
	}
	attributesCard := card("attributes", "Filing", "info", "")
	if set, err := attributes.Load(ctx, s.DB.R); err == nil {
		on := 0
		for _, a := range set {
			if a.On() {
				on++
			}
		}
		attributesCard.Summary = fmt.Sprintf("%d of up to %d on", on, limits.AttributesOn)
	}
	if msg := failed(health.Attributes); msg != "" {
		attributesCard.State, attributesCard.Summary = "bad", msg
	}

	logSummary, logAt := "Nothing yet", ""
	if s.Log != nil {
		if es, _, err := s.Log.List(ctx, 0, 1); err == nil && len(es) > 0 {
			_, what := logWords(es[0])
			logAt = settingsTime(es[0].At)
			logSummary = "Last: " + what
			// Whoever is named on a refusal did not do the refusing.
			if k := es[0].Kind; k != seclog.UploadRefused && k != seclog.SignInFailed {
				joint := " by "
				// The wording already ends "by Claude".
				if byClaude(es[0]) {
					joint = " for "
				}
				who, _ := s.logWho(ctx, es[0])
				logSummary += joint + who
			}
		}
	}

	signinCard := card("signin", "Sign-in", "info", signinSummary)
	signinCard.Count = passkeys
	logCard := card("log", "Log", "info", logSummary)
	logCard.At = logAt
	// It has no settings page: there is nothing here to set.
	filesCard := api.HealthPart{Key: "files", Title: "Opening files", State: "ok", Summary: "PDFs and photos are opened closed off from the rest"}
	if missing := sandbox.Status(); len(missing) > 0 {
		filesCard.State, filesCard.Summary = "warn", strings.Join(missing, " ")
	}
	JSON(w, http.StatusOK, api.HealthResponse{Parts: []api.HealthPart{
		email, confirmations, aiCard, claudeCard,
		card("users", "People", "info", usersSummary),
		card("collections", "Collections", "info", collections),
		signinCard,
		card("rules", "Filing", "info", rules),
		attributesCard,
		logCard,
		filesCard,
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

// The headers a proxy commonly names the visitor in, the likeliest sign of one first.
var addressHeaders = []string{"CF-Connecting-IP", "X-Forwarded-For", "X-Real-IP"}

// headerName writes a known header as people do, not as Go canonicalises it.
func headerName(h string) string {
	for _, known := range addressHeaders {
		if strings.EqualFold(h, known) {
			return known
		}
	}
	return h
}

// proxyWarning says why the setting leaves everyone behind a proxy looking like the
// proxy, going by this request's headers; "" when it does not. It only reports:
// nothing is trusted because of it.
func proxyWarning(r *http.Request, tp settings.TrustedProxies, out api.ProxySettings) string {
	var arrived string // the header a proxy in front seems to use
	for _, h := range addressHeaders {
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
		s := "The header " + headerName(tp.Header) + " did not arrive with this request."
		if arrived != "" {
			s = "The header " + headerName(tp.Header) + " did not arrive with this request, but " + arrived + " did: choose that one under “The header with the visitor’s address”."
		}
		said = append(said, s)
	}
	switch {
	case same && !trusted:
		s := "A proxy seems to be in front, but Archive takes your address to be " + out.Peer + ", the proxy’s own, so everyone behind it looks the same. If that proxy is yours, put " + out.Peer + " under “Their addresses”"
		if !named {
			s += " and " + arrived + " under “The header with the visitor’s address”"
		}
		said = append(said, s+".")
	case same && !missing:
		said = append(said, "The header "+headerName(tp.Header)+" names no visitor, so Archive takes your address to be the proxy’s own, "+out.Peer+".")
	}
	return strings.Join(said, " ")
}

// proxyResponse is the setting with how the caller of r appears under it.
func proxyResponse(r *http.Request, tp settings.TrustedProxies) api.ProxySettings {
	out := api.ProxySettings{CIDRs: tp.CIDRs, Header: tp.Header, ClientIP: resolveIP(r, tp),
		Peer: resolveIP(r, settings.TrustedProxies{}), Forwarded: map[string]string{}, Version: versionOf(tp)}
	for _, h := range addressHeaders {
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
			me, _ := PrincipalFrom(r.Context())
			for _, st := range res.Steps {
				step := api.MaintenanceStep{Name: st.Name, Detail: st.Detail, Error: st.Error}
				// Details and errors are of the whole archive, so only for someone who holds all of it.
				if !coversEverything(&me) {
					step.Detail = ""
					if step.Error != "" {
						step.Error = "This step failed. The server's log says why."
					}
				}
				out.Steps = append(out.Steps, step)
			}
		}
	}
	JSON(w, http.StatusOK, out)
}
