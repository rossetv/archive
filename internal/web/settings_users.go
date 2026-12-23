package web

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
)

const inviteTTL = 7 * 24 * time.Hour

// passkeyLinkTTL is how long an admin-issued passkey link works.
const passkeyLinkTTL = 24 * time.Hour

func initials(name, email string) string {
	var out []rune
	for _, w := range strings.Fields(name) {
		out = append(out, unicode.ToUpper([]rune(w)[0]))
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 && email != "" {
		out = append(out, unicode.ToUpper([]rune(email)[0]))
	}
	return string(out)
}

var errNoName = settingsBad("a person needs a name")

func validEmail(e string) bool {
	return len(e) <= 254 && strings.Contains(e, "@") && !strings.ContainsAny(e, " \t\r\n")
}

// emailProblem says what is wrong with the address given for a new person, "" when nothing is.
func emailProblem(e string) string {
	// ParseAddress also reads "Name <address>", which is not an address.
	if a, err := mail.ParseAddress(e); err != nil || a.Address != e || !validEmail(e) {
		return "email is not valid"
	}
	// Nobody can change an email later, so one missing its ending is caught here.
	if _, domain, _ := strings.Cut(e, "@"); !strings.Contains(strings.Trim(domain, "."), ".") {
		return "check the email: after the @ there is no ending such as .com"
	}
	return ""
}

func (s *settingsAPI) groupNames(r *http.Request) (map[int64]string, error) {
	gs, err := s.Auth.ListGroups(r.Context())
	if err != nil {
		return nil, err
	}
	m := make(map[int64]string, len(gs))
	for _, g := range gs {
		m[g.ID] = g.Name
	}
	return m, nil
}

// groupsExist checks the ids name groups and returns them without repeats.
func groupsExist(names map[int64]string, ids []int64) ([]int64, error) {
	seen := map[int64]bool{}
	out := []int64{}
	for _, id := range ids {
		if _, ok := names[id]; !ok {
			return nil, settingsBad("unknown group")
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *settingsAPI) managedUser(r *http.Request, u auth.User, names map[int64]string) (api.ManagedUser, error) {
	ctx := r.Context()
	m := api.ManagedUser{ID: u.ID, Name: u.Name, Email: u.Email, Initials: initials(u.Name, u.Email), Groups: []api.Ref{}, Signin: "none"}
	for _, g := range u.GroupIDs {
		m.Groups = append(m.Groups, api.Ref{ID: g, Name: names[g]})
	}
	var passkeys int
	if err := s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM passkeys WHERE user_id = ?`, u.ID).Scan(&passkeys); err != nil {
		return m, err
	}
	switch {
	case passkeys > 0:
		m.Signin = "passkey"
	case u.HasPassword:
		m.Signin = "password"
	}
	if m.Signin == "password" && u.HasTOTP {
		ok, err := s.Auth.TOTPReadable(ctx, u.ID)
		if err != nil {
			return m, err
		}
		if !ok { // the key that sealed the code is gone: the person must set it up again
			m.Signin = "needs_setup"
		}
	}
	m.Version = personVersion(u.Name, u.GroupIDs)
	m.Invited = m.Signin == "none"
	if m.Invited {
		cfg, err := s.Store.SignIn(ctx)
		if err != nil {
			return m, err
		}
		// Behind a gateway there is nothing to set up: only having come counts.
		if cfg.Mode == settings.ModeCloudflare {
			m.Invited = u.LastSeenAt == 0
		} else if u.SignInEnded {
			m.Signin, m.Invited = "needs_link", false
		}
	}
	var session *int64
	if err := s.DB.R.QueryRowContext(ctx, `SELECT max(last_seen) FROM sessions WHERE user_id = ?`, u.ID).Scan(&session); err != nil {
		return m, err
	}
	seen := u.LastSeenAt
	if session != nil {
		seen = max(seen, *session)
	}
	if seen > 0 {
		m.LastSeenAt = settingsTime(seen)
	}
	var err error
	if p, _ := PrincipalFrom(ctx); p.Admin() {
		m.Senders, err = s.senderAddresses(ctx, u.ID)
	}
	return m, err
}

// senderAddresses lists the allowed mail senders filed as a user.
func (s *settingsAPI) senderAddresses(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT address FROM mail_senders WHERE user_id = ? ORDER BY address`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// personVersion stands for what an edit of a person replaces.
func personVersion(name string, groups []int64) string {
	ids := slices.Clone(groups)
	slices.Sort(ids)
	return versionOf([]any{name, ids})
}

// personUnchanged refuses an edit of a person who is not as the caller read
// them, and one that names no version but would take a group away.
func personUnchanged(id int64, next []int64, version string) auth.Guard {
	return func(v auth.View) error {
		name, err := v.UserName(id)
		if err != nil {
			return err
		}
		old, err := v.UserGroups(id)
		if err == nil && (version == "" && len(without(old, next)) > 0 || version != "" && version != personVersion(name, old)) {
			return errStale
		}
		return err
	}
}

func (s *settingsAPI) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Auth.ListUsers(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	names, err := s.groupNames(r)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.UsersResponse{Users: []api.ManagedUser{}}
	for _, u := range users {
		if u.Disabled { // removed people keep their documents but are not listed
			continue
		}
		m, err := s.managedUser(r, u, names)
		if err != nil {
			settingsFail(w, err)
			return
		}
		p, err := s.Auth.PrincipalFor(r.Context(), u.ID)
		if err != nil {
			settingsFail(w, err)
			return
		}
		m.MayUpload = p.Has(authz.Upload)
		out.Users = append(out.Users, m)
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) createUser(w http.ResponseWriter, r *http.Request) {
	var req api.UserRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	req.Email, req.Name = strings.TrimSpace(req.Email), strings.TrimSpace(req.Name)
	if problem := emailProblem(req.Email); problem != "" {
		Error(w, http.StatusBadRequest, problem)
		return
	}
	if req.Name == "" {
		settingsFail(w, errNoName)
		return
	}
	names, err := s.groupNames(r)
	if err != nil {
		settingsFail(w, err)
		return
	}
	gids, err := groupsExist(names, req.GroupIDs)
	if err != nil {
		settingsFail(w, err)
		return
	}
	if _, err := s.Auth.GetUserByEmail(r.Context(), req.Email); err == nil {
		Error(w, http.StatusConflict, "someone already has that email")
		return
	}
	id, err := s.Auth.AddUser(r.Context(), req.Email, req.Name, gids, mayGrant(r, theseGroups(gids...)))
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.auditUser(r, "created", auth.User{ID: id, Name: req.Name, Email: req.Email}, map[string]any{"groups_added": named(gids, names)})
	s.writeUser(w, r, id, http.StatusCreated, names, 0)
}

func (s *settingsAPI) writeUser(w http.ResponseWriter, r *http.Request, id int64, status int, names map[int64]string, ended int, deleted ...string) {
	u, err := s.Auth.GetUser(r.Context(), id)
	if err != nil {
		settingsFail(w, err)
		return
	}
	m, err := s.managedUser(r, u, names)
	if err != nil {
		settingsFail(w, err)
		return
	}
	m.InvitesEnded, m.GroupsDeleted = ended, deleted
	JSON(w, status, m)
}

func (s *settingsAPI) updateUser(w http.ResponseWriter, r *http.Request) {
	id, err := settingsID(r, "id")
	if err != nil {
		settingsFail(w, err)
		return
	}
	var req api.UserRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	u, err := s.Auth.GetUser(r.Context(), id)
	if err == nil && u.Disabled {
		err = auth.ErrNotFound
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	// Accounts are keyed by email: the auth service cannot change it.
	if e := strings.TrimSpace(req.Email); e != "" && !strings.EqualFold(e, u.Email) {
		Error(w, http.StatusBadRequest, "an email cannot be changed; invite the new address instead")
		return
	}
	names, err := s.groupNames(r)
	if err != nil {
		settingsFail(w, err)
		return
	}
	gids, err := groupsExist(names, req.GroupIDs)
	if err != nil {
		settingsFail(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		settingsFail(w, errNoName)
		return
	}
	ctx, err := s.endingSignIn(r, req.EndSignIn)
	if err != nil {
		settingsFail(w, err)
		return
	}
	ended, err := s.endingInvites(ctx, func() error {
		return s.Auth.EditUser(ctx, id, name, gids, mayGrant(r, func(v auth.View) ([]int64, error) {
			old, err := v.UserGroups(id)
			return slices.Concat(old, gids), err
		}), s.keepsAnOwnerIn(r), personUnchanged(id, gids, req.Version))
	})
	if err != nil {
		settingsFail(w, err)
		return
	}
	renamed := map[string]any{}
	if name != u.Name {
		renamed["from"] = u.Name
		u.Name = name
	}
	renamed["groups_added"] = named(without(gids, u.GroupIDs), names)
	renamed["groups_removed"] = named(without(u.GroupIDs, gids), names)
	s.auditUser(r, "updated", u, renamed)
	// Moving someone out of the group made for their invite removes it.
	var deleted []string
	if left, err := s.groupNames(r); err != nil {
		slog.Error("web: name the deleted groups", "err", err) // the change is made
	} else {
		for _, g := range u.GroupIDs {
			if _, ok := left[g]; !ok {
				deleted = append(deleted, names[g])
			}
		}
	}
	s.writeUser(w, r, id, http.StatusOK, names, ended, deleted...)
}

// errNewSignIn asks before a change that ends how somebody signs in is made.
type errNewSignIn struct{ msg string }

func (e errNewSignIn) Error() string { return e.msg }

// endingSignIn is the request's context for a change of access that may end how people
// sign in: it is refused when whoever needs a new link could not get one from the caller,
// and otherwise until asked says it may be made. Behind a gateway nobody needs a link.
func (s *settingsAPI) endingSignIn(r *http.Request, asked bool) (context.Context, error) {
	ctx := r.Context()
	cfg, err := s.Store.SignIn(ctx)
	if err != nil {
		return ctx, err
	}
	public, err := s.Store.PublicURL(ctx)
	if err != nil {
		return ctx, err
	}
	return auth.JudgingEnded(ctx, func(v auth.View, ended []auth.Ended) error {
		if cfg.Mode == settings.ModeCloudflare {
			return nil
		}
		var needLink, others, beyond []string
		for _, e := range ended {
			way, err := wayInOf(v, signInAt{cfg, public}, []int64{e.UserID}, 0, 0)
			if err != nil {
				return err
			}
			if way.reach != noWay {
				others = append(others, e.Name)
				continue
			}
			needLink = append(needLink, e.Name)
			for _, may := range mayActAs(r, e.UserID) {
				if err := may(v); errors.Is(err, errBeyondCaller) {
					beyond = append(beyond, e.Name)
					break
				} else if err != nil {
					return err
				}
			}
		}
		if len(beyond) > 0 {
			return &apiErr{http.StatusForbidden, "Nothing was changed. This would end the way " + andList(beyond) +
				" can sign in, and you could not make the new link needed afterwards. Ask someone with full access to make this change."}
		}
		if asked {
			return nil
		}
		msg := "Signing in was set up through somebody who has less access than this gives."
		if len(needLink) > 0 {
			msg += " Saving signs out " + andList(needLink) + " and disconnects their Claude. To get back in, they need a new recovery link from you."
		}
		if len(others) > 0 {
			msg += " Saving signs out " + andList(others) + " where that was used, and disconnects their Claude. They can sign in again with what they set up since."
		}
		return errNewSignIn{msg}
	}), nil
}

func andList(names []string) string {
	if n := len(names) - 1; n > 0 {
		return strings.Join(names[:n], ", ") + " and " + names[n]
	}
	return names[0]
}

func (s *settingsAPI) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := settingsID(r, "id")
	var u auth.User
	if err == nil {
		u, err = s.Auth.GetUser(r.Context(), id)
	}
	var ended int
	if err == nil { // a person who owns documents is disabled, and the documents stay
		ended, err = s.endingInvites(r.Context(), func() error {
			return s.Auth.DeleteUser(r.Context(), id, mayGrant(r, func(v auth.View) ([]int64, error) { return v.UserGroups(id) }),
				s.keepsAnOwnerIn(r))
		})
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.auditUser(r, "deleted", u, nil)
	removed(w, ended)
}

// removed answers a removal, saying how many invites it ended when it did.
func removed(w http.ResponseWriter, ended int) {
	if ended > 0 {
		JSON(w, http.StatusOK, api.InvitesEndedResponse{InvitesEnded: ended})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// endingInvites makes a change and reports how many pending invites it ended.
func (s *settingsAPI) endingInvites(ctx context.Context, change func() error) (int, error) {
	count := func() (n int, err error) {
		pending, err := s.Auth.Invites(ctx)
		for _, in := range pending {
			if in.Ended {
				n++
			}
		}
		return n, err
	}
	before, err := count()
	if err != nil {
		return 0, err
	}
	if err := change(); err != nil {
		return 0, err
	}
	after, err := count()
	if err != nil {
		slog.Error("web: count ended invites", "err", err) // the change is made
		return 0, nil
	}
	return max(after-before, 0), nil
}

func (s *settingsAPI) link(w http.ResponseWriter, r *http.Request, tok, route string, ttl time.Duration) {
	JSON(w, http.StatusCreated, api.LinkResponse{
		URL:       s.publicURL(r.Context()) + "/#/" + route + tok,
		ExpiresAt: s.now().Add(ttl).UTC().Format(time.RFC3339),
	})
}

func (s *settingsAPI) invite(w http.ResponseWriter, r *http.Request) {
	var req api.InviteRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	req.Email, req.Name = strings.TrimSpace(req.Email), strings.TrimSpace(req.Name)
	if problem := emailProblem(req.Email); problem != "" {
		Error(w, http.StatusBadRequest, problem)
		return
	}
	if req.Name == "" {
		settingsFail(w, errNoName)
		return
	}
	if _, err := s.Auth.GetUserByEmail(r.Context(), req.Email); err == nil {
		Error(w, http.StatusConflict, "someone already has that email")
		return
	}
	names, err := s.groupNames(r)
	if err != nil {
		settingsFail(w, err)
		return
	}
	gids := append([]int64{}, req.GroupIDs...)
	slices.Sort(gids)
	gids = slices.Compact(gids)
	// Judged inside the invite's own write: a group can be removed while the form is open.
	allThere := func(v auth.View) error {
		groups, err := v.Groups()
		for _, id := range gids {
			if !slices.ContainsFunc(groups, func(g auth.Group) bool { return g.ID == id }) {
				return settingsBad("Nothing was sent. Press Create invite link again.")
			}
		}
		return err
	}
	// The new invite voids any pending one for the address, which cancels it.
	involved := func(v auth.View) ([]int64, error) {
		pending, err := v.Invites()
		ids := slices.Clone(gids)
		for _, in := range pending {
			if strings.EqualFold(in.Email, req.Email) {
				ids = append(ids, in.GroupIDs...)
			}
		}
		return ids, err
	}
	tok, err := s.Auth.IssueNamedInvite(r.Context(), req.Name, req.Email, gids, inviteTTL, mayGrant(r, involved), allThere)
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.UserChanged, map[string]any{"action": "invited", "name": strings.TrimSpace(req.Name), "email": req.Email, "groups_added": named(gids, names)})
	s.link(w, r, tok, "invite/", inviteTTL)
}

func (s *settingsAPI) listInvites(w http.ResponseWriter, r *http.Request) {
	pending, err := s.Auth.Invites(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	names, err := s.groupNames(r)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.InvitesResponse{Invites: []api.Invite{}}
	for _, in := range pending {
		i := api.Invite{ID: in.ID, Name: in.Name, Email: in.Email, Groups: []api.Ref{}, ExpiresAt: settingsTime(in.ExpiresAt), Ended: in.Ended, By: in.By}
		for _, g := range in.GroupIDs {
			if n, ok := names[g]; ok {
				i.Groups = append(i.Groups, api.Ref{ID: g, Name: n})
			}
		}
		out.Invites = append(out.Invites, i)
	}
	JSON(w, http.StatusOK, out)
}

// mayManageInvite guards a change to a pending invite by the groups it carries.
func mayManageInvite(r *http.Request, id int64) auth.Guard {
	return mayGrant(r, func(v auth.View) ([]int64, error) {
		pending, err := v.Invites()
		for _, in := range pending {
			if in.ID == id {
				return in.GroupIDs, err
			}
		}
		return nil, err
	})
}

// pendingInvite is the pending invite a request names.
func (s *settingsAPI) pendingInvite(r *http.Request) (auth.Invite, error) {
	id, err := settingsID(r, "id")
	if err != nil {
		return auth.Invite{}, err
	}
	return s.Auth.PendingInvite(r.Context(), id)
}

func (s *settingsAPI) cancelInvite(w http.ResponseWriter, r *http.Request) {
	in, err := s.pendingInvite(r)
	if err == nil {
		err = s.Auth.CancelInvite(r.Context(), in.ID, mayManageInvite(r, in.ID))
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.auditInvite(r, "invite_cancelled", in)
	w.WriteHeader(http.StatusNoContent)
}

func (s *settingsAPI) renewInvite(w http.ResponseWriter, r *http.Request) {
	in, err := s.pendingInvite(r)
	var tok string
	if err == nil {
		tok, err = s.Auth.RenewInvite(r.Context(), in.ID, inviteTTL, mayManageInvite(r, in.ID))
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.auditInvite(r, "invite_renewed", in)
	s.link(w, r, tok, "invite/", inviteTTL)
}

// group is the stored group with id, or an empty one.
func (s *settingsAPI) group(r *http.Request, id int64) (auth.Group, error) {
	gs, err := s.Auth.ListGroups(r.Context())
	for _, g := range gs {
		if g.ID == id {
			return g, err
		}
	}
	return auth.Group{}, err
}

// auditGroup logs a group's creation or change with what its access gained and lost.
func (s *settingsAPI) auditGroup(r *http.Request, detail map[string]any, old, now auth.Group) {
	// A name that cannot be read leaves the entry without it rather than unwritten.
	collections, _ := s.collectionNames(r)
	groupAccess(detail, old, now, collections)
	s.audit(r, seclog.UserChanged, detail)
}

// auditUser logs a change to a person, naming them as they were then.
func (s *settingsAPI) auditUser(r *http.Request, action string, u auth.User, more map[string]any) {
	d := map[string]any{"action": action, "user": u.ID, "name": u.Name, "email": u.Email}
	maps.Copy(d, more)
	s.audit(r, seclog.UserChanged, d)
}

func (s *settingsAPI) auditInvite(r *http.Request, action string, in auth.Invite) {
	s.audit(r, seclog.UserChanged, map[string]any{"action": action, "name": in.Name, "email": in.Email})
}

func (s *settingsAPI) passkeyLink(w http.ResponseWriter, r *http.Request) {
	id, err := settingsID(r, "id")
	var u auth.User
	if err == nil {
		if u, err = s.Auth.GetUser(r.Context(), id); err == nil && u.Disabled {
			err = auth.ErrNotFound
		}
	}
	var tok string
	if err == nil {
		p, _ := PrincipalFrom(r.Context())
		tok, err = s.Auth.IssueLink(r.Context(), auth.LinkPasskey, &id, auth.PasskeyIssuer{By: p.UserID}, passkeyLinkTTL, mayActAs(r, id)...)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.auditUser(r, "passkey_link", u, nil)
	s.link(w, r, tok, "setup/link/", passkeyLinkTTL)
}

// apiGroup names the collections the caller may see, and says only that there are others.
func (s *settingsAPI) apiGroup(r *http.Request, g auth.Group, colNames map[int64]string, members map[int64]int) api.Group {
	p, _ := PrincipalFrom(r.Context())
	out := api.Group{ID: g.ID, Name: g.Name, Perms: g.Perms.Names(), AllCollections: g.AllCollections, Collections: []api.Ref{}, Members: members[g.ID], ForInvite: g.ForInvite}
	others := false
	for _, c := range g.Collections {
		if p.AllCollections || slices.Contains(p.Collections, c) {
			out.Collections = append(out.Collections, api.Ref{ID: c, Name: colNames[c]})
		} else {
			others = true
		}
	}
	if others {
		out.Collections = append(out.Collections, api.Ref{Name: "another collection"})
	}
	var seen []int64
	for _, c := range out.Collections {
		seen = append(seen, c.ID)
	}
	out.Version = versionOf([]any{out.Name, out.Perms, out.AllCollections, seen})
	return out
}

// unchanged refuses an edit of a group that is not as the caller read it, and
// one that names no version but would take a collection away.
func (s *settingsAPI) unchanged(r *http.Request, next auth.Group, version string) auth.Guard {
	return func(v auth.View) error {
		groups, err := v.Groups()
		i := slices.IndexFunc(groups, func(g auth.Group) bool { return g.ID == next.ID })
		if err != nil || i < 0 {
			return err
		}
		old := groups[i]
		takes := !next.AllCollections && (old.AllCollections || len(without(old.Collections, next.Collections)) > 0)
		if version == "" && takes || version != "" && version != s.apiGroup(r, old, nil, nil).Version {
			return errStale
		}
		return nil
	}
}

func (s *settingsAPI) collectionNames(r *http.Request) (map[int64]string, error) {
	rows, err := s.DB.R.QueryContext(r.Context(), `SELECT id, name FROM collections`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	m := map[int64]string{}
	for rows.Next() {
		var id int64
		var n string
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		m[id] = n
	}
	return m, rows.Err()
}

func (s *settingsAPI) memberCounts(r *http.Request) (map[int64]int, error) {
	rows, err := s.DB.R.QueryContext(r.Context(), `SELECT group_id, count(*) FROM group_members GROUP BY group_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	m := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		m[id] = n
	}
	return m, rows.Err()
}

func (s *settingsAPI) listGroups(w http.ResponseWriter, r *http.Request) {
	gs, err := s.Auth.ListGroups(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.writeGroups(w, r, gs)
}

func (s *settingsAPI) writeGroups(w http.ResponseWriter, r *http.Request, gs []auth.Group) {
	cn, err := s.collectionNames(r)
	var mc map[int64]int
	if err == nil {
		mc, err = s.memberCounts(r)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.GroupsResponse{Groups: []api.Group{}}
	for _, g := range gs {
		out.Groups = append(out.Groups, s.apiGroup(r, g, cn, mc))
	}
	p, _ := PrincipalFrom(r.Context())
	for _, id := range slices.Sorted(maps.Keys(cn)) {
		if p.AllCollections || slices.Contains(p.Collections, id) {
			out.Collections = append(out.Collections, api.Ref{ID: id, Name: cn[id]})
		}
	}
	JSON(w, http.StatusOK, out)
}

// groupFrom checks a group request and builds the group it describes.
func (s *settingsAPI) groupFrom(r *http.Request, req api.GroupRequest, id int64) (auth.Group, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return auth.Group{}, settingsBad("a group needs a name")
	}
	perms, err := authz.ParsePerms(req.Perms)
	if err != nil {
		return auth.Group{}, settingsBad(err.Error())
	}
	ok, err := s.collectionsExist(r.Context(), req.CollectionIDs)
	if err != nil {
		return auth.Group{}, err
	}
	p, _ := PrincipalFrom(r.Context())
	if !ok || !p.AllCollections && len(without(req.CollectionIDs, p.Collections)) > 0 {
		return auth.Group{}, settingsBad("unknown collection")
	}
	gs, err := s.Auth.ListGroups(r.Context())
	if err != nil {
		return auth.Group{}, err
	}
	for _, g := range gs {
		if g.ID != id && strings.EqualFold(g.Name, name) {
			return auth.Group{}, settingsConflict("a group with that name exists")
		}
	}
	return auth.Group{ID: id, Name: name, Perms: perms, AllCollections: req.AllCollections, Collections: req.CollectionIDs, ForInvite: req.ForInvite}, nil
}

func (s *settingsAPI) writeGroup(w http.ResponseWriter, r *http.Request, id int64, status, ended int) {
	gs, err := s.Auth.ListGroups(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	cn, err := s.collectionNames(r)
	var mc map[int64]int
	if err == nil {
		mc, err = s.memberCounts(r)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	for _, g := range gs {
		if g.ID == id {
			out := s.apiGroup(r, g, cn, mc)
			out.InvitesEnded = ended
			JSON(w, status, out)
			return
		}
	}
	settingsFail(w, auth.ErrNotFound)
}

func (s *settingsAPI) createGroup(w http.ResponseWriter, r *http.Request) {
	var req api.GroupRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	g, err := s.groupFrom(r, req, 0)
	var id int64
	if err == nil {
		id, err = s.Auth.CreateGroup(r.Context(), g, mayGrant(r, nil, g))
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	detail := map[string]any{"action": "group_created", "group": id, "name": g.Name}
	s.auditGroup(r, detail, auth.Group{}, g)
	s.writeGroup(w, r, id, http.StatusCreated, 0)
}

func (s *settingsAPI) updateGroup(w http.ResponseWriter, r *http.Request) {
	id, err := settingsID(r, "id")
	var req api.GroupRequest
	if err == nil && !settingsDecode(w, r, &req) {
		return
	}
	var g auth.Group
	if err == nil {
		g, err = s.groupFrom(r, req, id)
	}
	var old auth.Group
	if err == nil {
		old, err = s.group(r, id)
	}
	ctx := r.Context()
	if err == nil {
		ctx, err = s.endingSignIn(r, req.EndSignIn)
	}
	var ended int
	if err == nil {
		ended, err = s.endingInvites(ctx, func() error {
			return s.Auth.UpdateGroup(ctx, g, mayGrant(r, theseGroups(id), g), s.unchanged(r, g, req.Version), s.keepsAnOwnerIn(r))
		})
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	detail := map[string]any{"action": "group_updated", "group": id, "name": g.Name}
	if old.Name != g.Name {
		detail["from"] = old.Name
	}
	s.auditGroup(r, detail, old, g)
	s.writeGroup(w, r, id, http.StatusOK, ended)
}

func (s *settingsAPI) deleteGroup(w http.ResponseWriter, r *http.Request) {
	id, err := settingsID(r, "id")
	var names map[int64]string
	if err == nil {
		names, err = s.groupNames(r)
	}
	var ended int
	if err == nil {
		empty := func(auth.View) error {
			members, err := s.memberCounts(r)
			if err == nil && members[id] > 0 {
				err = settingsConflict("people are still in this group: move them to another group first")
			}
			return err
		}
		ended, err = s.endingInvites(r.Context(), func() error {
			return s.Auth.DeleteGroup(r.Context(), id, mayGrant(r, theseGroups(id)), empty)
		})
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.UserChanged, map[string]any{"action": "group_deleted", "group": id, "name": names[id]})
	removed(w, ended)
}
