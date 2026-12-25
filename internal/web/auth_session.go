package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

// SessionDeps is what the session routes need on top of AuthDeps.
type SessionDeps struct {
	AuthDeps
	// Health supplies the warnings shown to people who manage settings; nil means none.
	Health *health.Registry
	// ActivityCount counts documents the principal can see and settle; nil
	// means zero.
	ActivityCount func(context.Context, authz.Principal) (int, error)
}

// SessionArea registers /api/me, the session list and sign-out. All of them
// work in a recovery session, which has to load the Account page.
func SessionArea(d SessionDeps) Area {
	return func(r *Registry) {
		r.HandleRecovery("GET", "/api/me", authz.Perm(0), d.me)
		r.HandleRecovery("POST", "/api/logout", authz.Perm(0), d.logout)
		r.HandlePublic("POST", "/api/logout/cache", d.clearCache)
		r.HandleRecovery("GET", "/api/sessions", authz.Perm(0), d.sessions)
		r.HandleRecovery("DELETE", "/api/sessions/{id}", authz.Perm(0), d.endSession)
		r.HandleRecovery("POST", "/api/sessions/revoke-others", authz.Perm(0), d.revokeOtherSessions)
	}
}

// healthPartInfo says how a health part is shown: its card key, title and settings link.
var healthPartInfo = map[string][3]string{
	health.Mail:        {"email", "Email inbox", "#/settings/email"},
	health.AIAnthropic: {"ai", "AI provider", "#/settings/ai"},
	health.AIOpenAI:    {"ai", "AI provider", "#/settings/ai"},
	health.Connector:   {"claude", "Claude connection", "#/settings/claude"},
	health.SignIn:      {"signin", "Sign-in", "#/settings/signin"},
	health.Attributes:  {"attributes", "Attributes", "#/settings/attributes"},
}

// WarningLink is the settings page of a health part, or Settings when it has none of its own.
func WarningLink(part string) string {
	if part == health.Attributes {
		return healthPartInfo[part][2]
	}
	return "#/settings"
}

// WarningTitle is the human title of a health part, or the part name when it has none.
func WarningTitle(part string) string {
	if info, ok := healthPartInfo[part]; ok {
		return info[1]
	}
	return part
}

func authInitials(name string) string {
	var out []rune
	for _, w := range strings.Fields(name) {
		out = append(out, []rune(strings.ToUpper(w))[0])
		if len(out) == 2 {
			break
		}
	}
	return string(out)
}

func (d *SessionDeps) me(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := IdentityFrom(ctx)
	p := id.Principal
	u, err := d.Auth.GetUser(ctx, p.UserID)
	if err != nil {
		Fail(w, err)
		return
	}
	groups, err := d.groupNames(ctx, u.GroupIDs)
	if err != nil {
		Fail(w, err)
		return
	}
	cols, err := d.collections(ctx, p)
	if err != nil {
		Fail(w, err)
		return
	}
	mode, err := d.Settings.SignIn(ctx)
	if err != nil {
		Fail(w, err)
		return
	}
	out := api.MeResponse{
		User:           api.User{ID: u.ID, Name: u.Name, Email: u.Email, Initials: authInitials(u.Name), Groups: groups},
		Perms:          p.Perms.Names(),
		AllCollections: p.AllCollections,
		Collections:    cols,
		Mode:           "own",
		Warnings:       []api.HealthPart{},
		Recovery:       id.Recovery,
		LinkSession:    id.Link,
	}
	if mode.Mode == settings.ModeCloudflare {
		out.Mode = "sso"
	} else if out.NeedsMethod, err = d.needsMethod(ctx, p.UserID, mode); err != nil {
		Fail(w, err)
		return
	}
	// The page sends them to set one up, so it hears this only while that would not be refused.
	if out.NeedsMethod && !id.Fresh && !id.Recovery {
		if out.NeedsMethod, err = d.addingFirstWay(ctx, id, mode.Passkeys); err != nil {
			Fail(w, err)
			return
		}
	}
	if out.Attributes, err = d.heardAttributes(ctx, p, cols); err != nil {
		Fail(w, err)
		return
	}
	if d.Health != nil && p.Admin() {
		for _, s := range d.Health.Warnings() {
			info, ok := healthPartInfo[s.Part]
			if !ok {
				info = [3]string{s.Part, s.Part, "#/settings"}
			}
			out.Warnings = append(out.Warnings, api.HealthPart{Key: info[0], Title: info[1], State: "bad", Summary: s.Message, Link: info[2]})
		}
	}
	if d.ActivityCount != nil && !id.Recovery {
		if out.ActivityCount, err = d.ActivityCount(ctx, p); err != nil {
			Fail(w, err)
			return
		}
		held, err := heldCount(ctx, d.Auth.DB, p)
		if err != nil {
			Fail(w, err)
			return
		}
		out.ActivityCount += held
	}
	JSON(w, http.StatusOK, out)
}

// heldCount counts the held mail Activity shows p: only an admin who can open
// that screen and sees every collection learns of any.
func heldCount(ctx context.Context, h *db.DB, p authz.Principal) (n int, err error) {
	if !p.Has(authz.View) || !p.Admin() || !p.AllCollections {
		return 0, nil
	}
	err = h.R.QueryRowContext(ctx, `SELECT count(*) FROM held_mail WHERE dropped_at IS NULL`).Scan(&n)
	return n, err
}

func (d *SessionDeps) groupNames(ctx context.Context, ids []int64) ([]string, error) {
	out := []string{}
	if len(ids) == 0 {
		return out, nil
	}
	all, err := d.Auth.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range all {
		for _, id := range ids {
			if g.ID == id {
				out = append(out, g.Name)
			}
		}
	}
	return out, nil
}

// collections lists the collections the principal's groups grant.
// heardAttributes are the attributes on that p hears of: all of them with
// Settings, else those that apply in a collection p sees or have a value on a
// document p sees. Only the collections p sees are named.
func (d *SessionDeps) heardAttributes(ctx context.Context, p authz.Principal, sees []api.Ref) ([]api.Attribute, error) {
	set, err := attributes.Load(ctx, d.Auth.DB.R)
	if err != nil {
		return nil, err
	}
	seen := func(id int64) bool { return slices.ContainsFunc(sees, func(c api.Ref) bool { return c.ID == id }) }
	var out []api.Attribute
	for _, a := range set {
		if !a.On() {
			continue
		}
		heard := p.Admin() || a.Everywhere && len(sees) > 0 || slices.ContainsFunc(a.Collections, seen)
		if !heard {
			vis, args := authz.Visible(p, "d", authz.Live)
			err := d.Auth.DB.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM documents d WHERE "+vis+ //nolint:gosec // conditions are fixed text
				" AND d.id IN ("+carriers(a)+"))", args...).Scan(&heard)
			if err != nil {
				return nil, err
			}
		}
		if heard {
			shown := apiAttribute(a)
			shown.Collections = slices.DeleteFunc(shown.Collections, func(id int64) bool { return !seen(id) })
			out = append(out, shown)
		}
	}
	return out, nil
}

// carriers selects the id of every document that holds a value of a.
func carriers(a attributes.Attribute) string {
	if links := a.Source().Links; links != "" {
		return "SELECT document_id FROM " + links
	}
	if a.Builtin == "note" {
		return "SELECT id FROM documents WHERE note <> ''"
	}
	return fmt.Sprintf("SELECT document_id FROM document_details WHERE attribute_id = %d", a.ID)
}

func (d *SessionDeps) collections(ctx context.Context, p authz.Principal) ([]api.Ref, error) {
	rows, err := d.Auth.DB.R.QueryContext(ctx, `SELECT id, name FROM collections ORDER BY name COLLATE `+db.Natural)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []api.Ref{}
	for rows.Next() {
		var c api.Ref
		if err := rows.Scan(&c.ID, &c.Name); err != nil {
			return nil, err
		}
		if p.AllCollections || inIDs(p.Collections, c.ID) {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func inIDs(ids []int64, id int64) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func (d *SessionDeps) sessions(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFrom(r.Context())
	list, err := d.Auth.ListSessions(r.Context(), id.Principal.UserID)
	if err != nil {
		Fail(w, err)
		return
	}
	out := api.SessionsResponse{Sessions: []api.SessionInfo{}}
	for _, s := range list {
		out.Sessions = append(out.Sessions, api.SessionInfo{ID: s.ID, Current: s.ID == id.SessionID, Device: deviceName(s.UserAgent),
			IP: s.IP, CreatedAt: authISO(s.CreatedAt), LastSeenAt: authISO(s.LastSeen)})
	}
	JSON(w, http.StatusOK, out)
}

func (d *SessionDeps) endSession(w http.ResponseWriter, r *http.Request) {
	sid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		Error(w, http.StatusNotFound, "not found")
		return
	}
	id, _ := IdentityFrom(r.Context())
	if err := d.Auth.RevokeSession(r.Context(), sid, id.Principal.UserID); err != nil {
		if errors.Is(err, auth.ErrNotFound) {
			Error(w, http.StatusNotFound, "not found")
			return
		}
		Fail(w, err)
		return
	}
	d.log(r.Context(), seclog.SessionEnded, id.Principal.UserID, map[string]any{"own": sid == id.SessionID})
	w.WriteHeader(http.StatusNoContent)
}

// revokeOtherSessions ends the caller's other browser sessions, and nothing else.
func (d *SessionDeps) revokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFrom(r.Context())
	ended, err := d.Auth.RevokeOtherSessions(r.Context(), id.Principal.UserID, id.SessionID)
	if err != nil {
		Fail(w, err)
		return
	}
	if ended > 0 {
		d.log(r.Context(), seclog.SessionEnded, id.Principal.UserID, map[string]any{"own": false})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *SessionDeps) logout(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFrom(r.Context())
	if id.SessionID != 0 {
		if err := d.Auth.RevokeSession(r.Context(), id.SessionID, id.Principal.UserID); err != nil && !errors.Is(err, auth.ErrNotFound) {
			Fail(w, err)
			return
		}
	}
	setAuthCookie(w, SessionCookie, "", -1)
	if id.SessionID != 0 {
		d.log(r.Context(), seclog.SessionEnded, id.Principal.UserID, map[string]any{"own": true})
	}
	w.WriteHeader(http.StatusNoContent)
}

// clearCache empties the browser's cache: page pictures stay on disk for revalidating, and a browser shared
// with others should not keep them. Apart from sign-out, because Chrome holds the answer back until its whole
// cache has been searched, which can take minutes. Public, because the session has ended by then.
func (d *SessionDeps) clearCache(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Clear-Site-Data", `"cache"`)
	w.WriteHeader(http.StatusNoContent)
}

// device names a browser and system from its User-Agent, as far as it can tell.
func deviceName(ua string) string {
	pick := func(pairs [][2]string, def string) string {
		for _, p := range pairs {
			if strings.Contains(ua, p[0]) {
				return p[1]
			}
		}
		return def
	}
	browser := pick([][2]string{{"Edg/", "Edge"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"}}, "")
	system := pick([][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Mac OS X", "macOS"}, {"Windows", "Windows"}, {"Linux", "Linux"}}, "")
	switch {
	case browser != "" && system != "":
		return browser + " on " + system
	case browser != "" || system != "":
		return browser + system
	}
	return "Unknown device"
}
