package auth

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

type fakeSealer struct{}

func (fakeSealer) Seal(name string, p []byte) ([]byte, error) {
	return append([]byte(name+":"), p...), nil
}
func (fakeSealer) Open(name string, ct []byte) ([]byte, error) {
	return ct[len(name)+1:], nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newSvc(t *testing.T) (*Service, *clock) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	c := &clock{t: time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)}
	return &Service{DB: d, Sealer: fakeSealer{}, Now: c.now}, c
}

var ctx = context.Background()

func code(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	c, err := hotp.GenerateCodeCustom(secret, uint64(at.Unix()/30), hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// adminSetup runs first-time setup and returns the admin's id.
func adminSetup(t *testing.T, s *Service) int64 {
	t.Helper()
	link, created, err := s.EnsureSetupLink(ctx)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	id, err := s.CompleteSetup(ctx, link, "alex@example.com", "Alex")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func login(s *Service, email, password, code string) (int64, error) {
	_, id, err := s.PasswordSignIn(ctx, email, password, code, "192.0.2.1", "test")
	return id, err
}

// loginUser gives a user a password and TOTP, returning the secret.
func loginUser(t *testing.T, s *Service, c *clock, id int64) string {
	t.Helper()
	if err := s.SetPassword(ctx, id, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	secret, url, err := s.BeginTOTP(ctx, id)
	if err != nil || url == "" {
		t.Fatal(err)
	}
	if err := s.ConfirmTOTP(ctx, id, secret, code(t, secret, c.now()), 0, ""); err != nil {
		t.Fatal(err)
	}
	c.add(time.Minute) // past the confirm step
	return secret
}

func TestTokenIsRandomAndHashed(t *testing.T) {
	a, ha := NewToken()
	b, _ := NewToken()
	if a == b || len(a) != 43 || len(ha) != 32 || string(hashToken(a)) != string(ha) {
		t.Fatal("token shape wrong")
	}
}

func TestPasswordHashRoundTrip(t *testing.T) {
	h, err := HashPassword(ctx, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	okRight, _ := VerifyPassword(ctx, "correct horse battery", h)
	okWrong, _ := VerifyPassword(ctx, "wrong horse battery", h)
	okJunk, _ := VerifyPassword(ctx, "x", "garbage")
	if !okRight || okWrong || okJunk {
		t.Fatal("verify wrong")
	}
	if _, err := HashPassword(ctx, "eleven-char"); err == nil {
		t.Fatal("a password of 11 characters accepted")
	}
	if _, err := HashPassword(ctx, "twelve-chars"); err != nil {
		t.Fatal("a password of 12 characters refused:", err)
	}
}

func TestLoginErrorsAreGenericAndLockoutResets(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	secret := loginUser(t, s, c, id)

	for _, tc := range []struct{ email, pw, code string }{
		{"nobody@example.com", "correct horse battery", code(t, secret, c.now())},
		{"alex@example.com", "wrong horse battery", code(t, secret, c.now())},
		{"alex@example.com", "correct horse battery", "000000"},
	} {
		if _, err := login(s, tc.email, tc.pw, tc.code); err != ErrInvalidCredentials {
			t.Fatalf("err = %v", err)
		}
	}
	// 3 failures so far; a success resets the counter.
	if got, err := login(s, "ALEX@example.com", "correct horse battery", code(t, secret, c.now())); err != nil || got != id {
		t.Fatal(got, err)
	}
	c.add(time.Minute)
	for i := 0; i < limits.LoginFailuresBeforeLock; i++ {
		_, _ = login(s, "alex@example.com", "wrong horse battery", "000000")
	}
	// Locked: even correct credentials fail, with the same error.
	if _, err := login(s, "alex@example.com", "correct horse battery", code(t, secret, c.now())); err != ErrInvalidCredentials {
		t.Fatalf("locked login: %v", err)
	}
	c.add(limits.LockDuration + time.Second)
	if _, err := login(s, "alex@example.com", "correct horse battery", code(t, secret, c.now())); err != nil {
		t.Fatalf("after lock: %v", err)
	}
}

func TestFailuresBeforeSuccessDoNotAccumulateAcrossResets(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	secret := loginUser(t, s, c, id)
	for round := 0; round < 3; round++ {
		for i := 0; i < limits.LoginFailuresBeforeLock-1; i++ {
			_, _ = login(s, "alex@example.com", "bad bad bad bad", "000000")
		}
		c.add(time.Minute)
		if _, err := login(s, "alex@example.com", "correct horse battery", code(t, secret, c.now())); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}

func TestTOTPReplayAndSkew(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	secret := loginUser(t, s, c, id)
	login := func(at time.Time) error {
		_, err := login(s, "alex@example.com", "correct horse battery", code(t, secret, at))
		return err
	}
	if err := login(c.now().Add(-30 * time.Second)); err != nil { // one step behind
		t.Fatalf("skew -1: %v", err)
	}
	if err := login(c.now().Add(-30 * time.Second)); err != ErrInvalidCredentials { // replay
		t.Fatalf("replay: %v", err)
	}
	if err := login(c.now().Add(-90 * time.Second)); err != ErrInvalidCredentials { // older than last
		t.Fatalf("old: %v", err)
	}
	if err := login(c.now().Add(90 * time.Second)); err != ErrInvalidCredentials { // beyond skew
		t.Fatalf("far future: %v", err)
	}
	if err := login(c.now()); err != nil { // later step than the last used
		t.Fatalf("next: %v", err)
	}
}

func TestSessionSlidingVersusRecoveryFixed(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	normal, err := s.CreateSession(ctx, id, KindNormal, "1.2.3.4", "ua", true)
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := s.CreateSession(ctx, id, KindRecovery, "", "", false)
	first, _ := s.LookupSession(ctx, normal)
	if !first.Fresh(c.now()) || first.Kind != KindNormal {
		t.Fatalf("session = %+v", first)
	}
	c.add(limits.SessionTTL - time.Hour)
	if _, err := s.LookupSession(ctx, normal); err != nil { // slides
		t.Fatal(err)
	}
	c.add(limits.SessionTTL - time.Hour)
	x, err := s.LookupSession(ctx, normal)
	if err != nil {
		t.Fatalf("slid session expired: %v", err)
	}
	if x.Fresh(c.now()) == true {
		t.Fatal("still fresh long after sign-in")
	}
	if _, err := s.LookupSession(ctx, rec); err != ErrNoSession {
		t.Fatalf("recovery session outlived its ttl: %v", err)
	}
	c.add(limits.SessionTTL + time.Second)
	if _, err := s.LookupSession(ctx, normal); err != ErrNoSession {
		t.Fatal("idle session did not expire")
	}
	if _, err := s.LookupSession(ctx, "unknown"); err != ErrNoSession {
		t.Fatal("unknown token accepted")
	}
}

func TestRecoverySessionIsNotExtendedByUse(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	rec, _ := s.CreateSession(ctx, id, KindRecovery, "", "", false)
	for i := 0; i < 5; i++ {
		c.add(limits.RecoverySessionTTL / 4)
		_, _ = s.LookupSession(ctx, rec)
	}
	if _, err := s.LookupSession(ctx, rec); err != ErrNoSession {
		t.Fatalf("recovery session kept alive: %v", err)
	}
}

func TestRevokeSessions(t *testing.T) {
	s, _ := newSvc(t)
	id := adminSetup(t, s)
	other, _ := s.CreateUser(ctx, "sam@example.com", "Sam")
	tok, _ := s.CreateSession(ctx, id, KindNormal, "", "", false)
	x, _ := s.LookupSession(ctx, tok)
	if err := s.RevokeSession(ctx, x.ID, other); err != ErrNotFound {
		t.Fatalf("revoked another user's session: %v", err)
	}
	if err := s.RevokeSession(ctx, x.ID, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupSession(ctx, tok); err != ErrNoSession {
		t.Fatal("revoked session works")
	}
	t2, _ := s.CreateSession(ctx, id, KindNormal, "", "", false)
	_ = s.RevokeAllSessions(ctx, id)
	if _, err := s.LookupSession(ctx, t2); err != ErrNoSession {
		t.Fatal("revoke all left a session")
	}
}

func TestLinkSingleUseUnderConcurrentConsume(t *testing.T) {
	s, _ := newSvc(t)
	plain, err := s.IssueLink(ctx, LinkPasskey, nil, map[string]string{"a": "b"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = s.ConsumeLink(ctx, LinkPasskey, plain)
		}()
	}
	wg.Wait()
	wins := 0
	for _, e := range results {
		if e == nil {
			wins++
		} else if e != ErrInvalidLink {
			t.Fatal(e)
		}
	}
	if wins != 1 {
		t.Fatalf("%d consumers won", wins)
	}
}

func TestLinkKindAndExpiry(t *testing.T) {
	s, c := newSvc(t)
	plain, _ := s.IssueLink(ctx, LinkInvite, nil, nil, time.Hour)
	if _, err := s.ConsumeLink(ctx, LinkSetup, plain); err != ErrInvalidLink {
		t.Fatal("wrong kind accepted")
	}
	if _, err := s.PeekLink(ctx, LinkInvite, plain); err != nil {
		t.Fatal("peek consumed or failed:", err)
	}
	c.add(2 * time.Hour)
	if _, err := s.ConsumeLink(ctx, LinkInvite, plain); err != ErrInvalidLink {
		t.Fatal("expired link accepted")
	}
}

func TestSetupRefusesSecondTimeAndNewLinkVoidsOld(t *testing.T) {
	s, _ := newSvc(t)
	old, _, _ := s.EnsureSetupLink(ctx)
	fresh, created, _ := s.EnsureSetupLink(ctx)
	if !created {
		t.Fatal("no new link")
	}
	if _, err := s.CompleteSetup(ctx, old, "alex@example.com", "Alex"); err != ErrInvalidLink {
		t.Fatalf("old link: %v", err)
	}
	id, err := s.CompleteSetup(ctx, fresh, "alex@example.com", "Alex")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.PrincipalFor(ctx, id)
	if err != nil || !p.Admin() || !p.AllCollections || !p.Has(authz.ManageUsers|authz.View) {
		t.Fatalf("first user is not a full admin: %+v %v", p, err)
	}
	extra, _ := s.IssueLink(ctx, LinkSetup, nil, nil, time.Hour)
	if _, err := s.CompleteSetup(ctx, extra, "sam@example.com", "Sam"); err != ErrSetupDone {
		t.Fatalf("second setup: %v", err)
	}
	if _, created, _ := s.EnsureSetupLink(ctx); created {
		t.Fatal("setup link issued with users present")
	}
}

func TestInviteAcceptCreatesUserWithGroupsOnce(t *testing.T) {
	s, _ := newSvc(t)
	adminSetup(t, s)
	gid, _ := s.CreateGroup(ctx, Group{Name: "Family", Perms: authz.View})
	link, err := s.IssueInvite(ctx, "Sam@Example.com", []int64{gid}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if e, err := s.InviteEmail(ctx, link); err != nil || e != "Sam@Example.com" {
		t.Fatal(e, err)
	}
	id, _, err := s.AcceptInvite(ctx, link, "Sam")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := s.GetUserByEmail(ctx, "sam@example.com")
	if u.ID != id || len(u.GroupIDs) != 1 || u.GroupIDs[0] != gid {
		t.Fatalf("user = %+v", u)
	}
	if _, _, err := s.AcceptInvite(ctx, link, "Sam"); err != ErrInvalidLink {
		t.Fatalf("reused invite: %v", err)
	}
}

func TestLastAdminGuard(t *testing.T) {
	s, _ := newSvc(t)
	id := adminSetup(t, s)
	groups, _ := s.ListGroups(ctx)
	admins := groups[0]

	if err := s.DeleteUser(ctx, id); err != ErrFullAccess {
		t.Fatalf("delete: %v", err)
	}
	if err := s.EditUser(ctx, id, "Alex", nil); err != ErrFullAccess {
		t.Fatalf("edit: %v", err)
	}
	if err := s.SetUserGroups(ctx, id, nil); err != ErrFullAccess {
		t.Fatalf("groups: %v", err)
	}
	if err := s.DeleteGroup(ctx, admins.ID); err != ErrFullAccess {
		t.Fatalf("delete group: %v", err)
	}
	admins.Perms = authz.View
	if err := s.UpdateGroup(ctx, admins); err != ErrFullAccess {
		t.Fatalf("demote group: %v", err)
	}
	// Refusals roll back.
	if u, _ := s.GetUser(ctx, id); u.Disabled || len(u.GroupIDs) != 1 {
		t.Fatalf("guard left changes behind: %+v", u)
	}
	// A second admin lets the first go.
	sam, _ := s.CreateUser(ctx, "sam@example.com", "Sam")
	if err := s.SetUserGroups(ctx, sam, []int64{admins.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, sam); err != ErrFullAccess {
		t.Fatalf("delete the last: %v", err)
	}
}

func TestFullAccessCannotBeGivenUpByItsLastHolder(t *testing.T) {
	s, _ := newSvc(t)
	id := adminSetup(t, s)
	groups, _ := s.ListGroups(ctx)
	admins := groups[0]
	for name, less := range map[string]Group{
		"a permission":    {ID: admins.ID, Name: admins.Name, Perms: EveryPerm &^ authz.EmptyTrash, AllCollections: true},
		"all collections": {ID: admins.ID, Name: admins.Name, Perms: EveryPerm},
	} {
		if err := s.UpdateGroup(ctx, less); err != ErrFullAccess {
			t.Errorf("giving up %s: %v", name, err)
		}
	}
	// Holding it through two groups is enough.
	perms, _ := s.CreateGroup(ctx, Group{Name: "Perms", Perms: EveryPerm})
	cols, _ := s.CreateGroup(ctx, Group{Name: "Collections", AllCollections: true})
	if err := s.SetUserGroups(ctx, id, []int64{perms, cols}); err != nil {
		t.Fatal(err)
	}
}

func TestRestoringFullAccessAddsToAnAdminAndOnlyWhenNobodyHoldsIt(t *testing.T) {
	s, _ := newSvc(t)
	id := adminSetup(t, s)
	if restored, err := s.RestoreFullAccess(ctx); err != nil || restored {
		t.Fatalf("an owner exists: %v %v", restored, err)
	}
	if _, err := s.DB.W.Exec(`UPDATE groups SET perms = ?, all_collections = 0`, int64(authz.View|authz.ManageSettings|authz.ManageUsers)); err != nil {
		t.Fatal(err)
	}
	if restored, err := s.RestoreFullAccess(ctx); err != nil || !restored {
		t.Fatalf("restore: %v %v", restored, err)
	}
	p, err := s.PrincipalFor(ctx, id)
	if err != nil || p.Perms != EveryPerm || !p.AllCollections {
		t.Fatalf("principal = %+v %v", p, err)
	}
	if u, _ := s.GetUser(ctx, id); len(u.GroupIDs) != 2 {
		t.Errorf("groups = %v, want the old one kept and one added", u.GroupIDs)
	}
}

func TestPrincipalIsUnionOfGroups(t *testing.T) {
	s, _ := newSvc(t)
	adminSetup(t, s)
	for _, n := range []string{"Home", "Work", "Tax"} {
		if _, err := s.DB.W.Exec(`INSERT INTO collections (name) VALUES (?)`, n); err != nil {
			t.Fatal(err)
		}
	}
	g1, _ := s.CreateGroup(ctx, Group{Name: "Readers", Perms: authz.View | authz.Download, Collections: []int64{1, 2}})
	g2, _ := s.CreateGroup(ctx, Group{Name: "Editors", Perms: authz.Edit, Collections: []int64{2, 3}})
	u, _ := s.CreateUser(ctx, "sam@example.com", "Sam")
	_ = s.SetUserGroups(ctx, u, []int64{g1, g2})
	p, err := s.PrincipalFor(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if p.Perms != authz.View|authz.Download|authz.Edit || p.AllCollections || len(p.Collections) != 3 {
		t.Fatalf("principal = %+v", p)
	}
	g3, _ := s.CreateGroup(ctx, Group{Name: "Everything", AllCollections: true})
	_ = s.SetUserGroups(ctx, u, []int64{g1, g3})
	if p, _ = s.PrincipalFor(ctx, u); !p.AllCollections {
		t.Fatal("all_collections not carried")
	}
	_, _ = s.DB.W.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, u)
	if _, err := s.PrincipalFor(ctx, u); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled: %v", err)
	}
}

func TestRecoveryLinkTargetsEnabledAdmin(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.IssueRecovery(ctx); err == nil {
		t.Fatal("recovery with no admin")
	}
	id := adminSetup(t, s)
	link, err := s.IssueRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.ConsumeLink(ctx, LinkRecovery, link)
	if err != nil || l.UserID != id {
		t.Fatal(l, err)
	}
}

func TestParallelWrongGuessesStopAtTheFailureLimit(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	secret := loginUser(t, s, c, id)
	var wg sync.WaitGroup
	for i := 0; i < 3*limits.LoginFailuresBeforeLock+2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = login(s, "alex@example.com", "wrong horse battery", "000000")
		}()
	}
	wg.Wait()
	// Only the guesses reserved before the lock were verified; the counter is
	// back at zero because the lock tripped once, not several times.
	var failed int
	var locked *int64
	if err := s.DB.R.QueryRow(`SELECT failed_logins, locked_until FROM users WHERE id = ?`, id).Scan(&failed, &locked); err != nil {
		t.Fatal(err)
	}
	if failed != 0 || locked == nil {
		t.Fatalf("failed=%d locked=%v", failed, locked)
	}
	if _, err := login(s, "alex@example.com", "correct horse battery", code(t, secret, c.now())); err != ErrInvalidCredentials {
		t.Fatalf("locked login: %v", err)
	}
}

func TestLastAdminNeedsBothManagePermissions(t *testing.T) {
	s, _ := newSvc(t)
	id := adminSetup(t, s)
	groups, _ := s.ListGroups(ctx)
	admins := groups[0]
	// A second user who can manage settings only is not a replacement.
	other, _ := s.CreateGroup(ctx, Group{Name: "Settings", Perms: authz.ManageSettings})
	sam, _ := s.CreateUser(ctx, "sam@example.com", "Sam")
	if err := s.SetUserGroups(ctx, sam, []int64{other}); err != nil {
		t.Fatal(err)
	}
	// Nobody holds everything here, so only the rule about administrators applies.
	admins.Perms = authz.ManageSettings | authz.ManageUsers
	admins.AllCollections = false
	if _, err := s.DB.W.Exec(`UPDATE groups SET perms = ?, all_collections = 0 WHERE id = ?`, int64(admins.Perms), admins.ID); err != nil {
		t.Fatal(err)
	}
	admins.Perms = authz.ManageSettings
	if err := s.UpdateGroup(ctx, admins); err != ErrLastAdmin {
		t.Fatalf("drop ManageUsers: %v", err)
	}
	if err := s.DeleteUser(ctx, id); err != ErrLastAdmin {
		t.Fatalf("delete last holder: %v", err)
	}
	// Both permissions through two groups still count.
	users, _ := s.CreateGroup(ctx, Group{Name: "Users", Perms: authz.ManageUsers})
	if err := s.SetUserGroups(ctx, sam, []int64{other, users}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, id); err != nil {
		t.Fatal(err)
	}
	link, err := s.IssueRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := s.ConsumeLink(ctx, LinkRecovery, link); err != nil || l.UserID != sam {
		t.Fatal(l, err)
	}
}

func TestPruneDeletesOnlyDeadRows(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	now := c.now().Unix()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.DB.W.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for i, exp := range []int64{now - 1, now, now + 100} {
		exec(`INSERT INTO sessions (token_hash, user_id, created_at, last_seen, expires_at) VALUES (?, ?, ?, ?, ?)`, []byte{byte(i)}, id, now, now, exp)
	}
	for i, l := range []struct{ exp, used int64 }{{now - 1, 0}, {now + 100, now - 5}, {now + 100, 0}} {
		var used any
		if l.used != 0 {
			used = l.used
		}
		exec(`INSERT INTO links (token_hash, kind, expires_at, used_at) VALUES (?, 'invite', ?, ?)`, []byte{byte(i)}, l.exp, used)
	}
	exec(`INSERT INTO stepup_grants (token_hash, user_id, nonce_hash, action, expires_at, used_at) VALUES (x'01', ?, x'00', 'a', ?, NULL)`, id, now-int64((limits.PasskeyCeremonyTTL+time.Minute)/time.Second))
	// Expired no longer than a whole ceremony ago: it may still be consumed.
	exec(`INSERT INTO stepup_grants (token_hash, user_id, nonce_hash, action, expires_at, used_at) VALUES (x'04', ?, x'00', 'a', ?, NULL)`, id, now-int64(limits.PasskeyCeremonyTTL/time.Second))
	exec(`INSERT INTO stepup_grants (token_hash, user_id, nonce_hash, action, expires_at, used_at) VALUES (x'02', ?, x'00', 'a', ?, NULL)`, id, now+100)
	exec(`INSERT INTO stepup_grants (token_hash, user_id, nonce_hash, action, expires_at, used_at) VALUES (x'03', ?, x'00', 'a', ?, ?)`, id, now+100, now)

	n, err := s.Prune(ctx)
	if err != nil {
		t.Fatal(err)
	}
	count := func(table string) (k int) {
		_ = s.DB.R.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&k)
		return k
	}
	// The setup link used by adminSetup is gone too.
	if n < 7 || count("sessions") != 1 || count("stepup_grants") != 2 {
		t.Fatalf("n=%d sessions=%d grants=%d", n, count("sessions"), count("stepup_grants"))
	}
	var live int
	_ = s.DB.R.QueryRow(`SELECT COUNT(*) FROM links WHERE used_at IS NULL AND expires_at > ?`, now).Scan(&live)
	if count("links") != live || live != 1 {
		t.Fatalf("links=%d live=%d", count("links"), live)
	}
}

func TestWaitingForAHashSlotEndsWithTheContext(t *testing.T) {
	for i := 0; i < cap(argonSlots); i++ {
		argonSlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(argonSlots); i++ {
			<-argonSlots
		}
	}()
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := HashPassword(c, "correct horse battery"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func putSignIn(t *testing.T, s *Service, days int) {
	t.Helper()
	v := settings.SignIn{Mode: settings.ModeDirect, Passkeys: true, PasswordCode: true, SessionDays: days}
	if err := settings.New(s.DB).Put(ctx, settings.KeySignIn, v); err != nil {
		t.Fatal(err)
	}
}

func TestNewSessionsLastSessionDaysAndOldOnesKeepTheirOwnLength(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	old, _ := s.CreateSession(ctx, id, KindNormal, "", "", false) // default 30 days
	putSignIn(t, s, 2)
	short, _ := s.CreateSession(ctx, id, KindNormal, "", "", false)
	rec, _ := s.CreateSession(ctx, id, KindRecovery, "", "", false)
	if d, _ := s.SessionLifetime(ctx, KindRecovery); d != limits.RecoverySessionTTL {
		t.Fatalf("recovery lifetime = %v", d)
	}
	_ = rec

	c.add(3 * 24 * time.Hour)
	if _, err := s.LookupSession(ctx, short); err != ErrNoSession {
		t.Fatalf("2-day session alive after 3 days: %v", err)
	}
	if x, err := s.LookupSession(ctx, old); err != nil || x.ExpiresAt-x.LastSeen != int64(2*24*time.Hour/time.Second) {
		t.Fatalf("existing session not capped at the shortened setting: %+v %v", x, err)
	}
	putSignIn(t, s, 90) // lengthening does not revive the expired one
	if _, err := s.LookupSession(ctx, short); err != ErrNoSession {
		t.Fatal("expired session revived")
	}
}

func TestANewAuthenticatorCodeClearsTheLock(t *testing.T) {
	s, c := newSvc(t)
	id := adminSetup(t, s)
	loginUser(t, s, c, id)
	for range limits.LoginFailuresBeforeLock {
		_, _ = login(s, "alex@example.com", "wrong horse battery", "000000")
	}
	secret, _, err := s.BeginTOTP(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmTOTP(ctx, id, secret, code(t, secret, c.now()), 0, ""); err != nil {
		t.Fatal(err)
	}
	c.add(time.Minute)
	if _, err := login(s, "alex@example.com", "correct horse battery", code(t, secret, c.now())); err != nil {
		t.Fatalf("still locked: %v", err)
	}
}

func TestIdsOfPeopleAndGroupsGoUpAndAreNeverGivenTwice(t *testing.T) {
	s, _ := newSvc(t)
	adminSetup(t, s)
	add := func(name string) (int64, int64) {
		u, err := s.CreateUser(ctx, name+"@example.com", name)
		if err != nil {
			t.Fatal(err)
		}
		g, err := s.CreateGroup(ctx, Group{Name: name, Perms: authz.View})
		if err != nil {
			t.Fatal(err)
		}
		return u, g
	}
	user, group := add("sam")
	if err := errors.Join(s.DeleteUser(ctx, user), s.DeleteGroup(ctx, group)); err != nil {
		t.Fatal(err)
	}
	if u, g := add("robin"); u <= user || g <= group {
		t.Errorf("ids %d and %d follow %d and %d", u, g, user, group)
	}
}

func TestRecoveryPrefersSomeoneWhoHoldsEverything(t *testing.T) {
	s, _ := newSvc(t)
	older := adminSetup(t, s)
	admins, _ := s.GetUser(ctx, older)
	owner, err := s.AddUser(ctx, "sam@example.com", "Sam", admins.GroupIDs)
	if err != nil {
		t.Fatal(err)
	}
	limited, _ := s.CreateGroup(ctx, Group{Name: "Helpers", Perms: authz.ManageSettings | authz.ManageUsers})
	if err := s.SetUserGroups(ctx, older, []int64{limited}); err != nil {
		t.Fatal(err)
	}
	link, err := s.IssueRecovery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := s.ConsumeLink(ctx, LinkRecovery, link); err != nil || l.UserID != owner {
		t.Fatalf("recovery is for %d, want %d (%v)", l.UserID, owner, err)
	}
}

func TestAnInviteWorksWhileItsMakerMayGrantWhatItGives(t *testing.T) {
	s, _ := newSvc(t)
	admin := adminSetup(t, s)
	gid, _ := s.CreateGroup(ctx, Group{Name: "Family", Perms: authz.View})
	byAdmin := func(v View) error { v.MadeBy(admin, 0); return nil }
	link, err := s.IssueNamedInvite(ctx, "Sam", "sam@example.com", []int64{gid}, time.Hour, byAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateGroup(ctx, Group{ID: gid, Name: "Family", Perms: authz.View | authz.Edit}); err != nil {
		t.Fatal(err)
	}
	id, _, err := s.AcceptInvite(ctx, link, "Sam")
	if err != nil {
		t.Fatalf("an invite its maker may still grant: %v", err)
	}
	if u, err := s.GetUser(ctx, id); err != nil || !slices.Equal(u.GroupIDs, []int64{gid}) {
		t.Errorf("groups = %v, %v", u.GroupIDs, err)
	}
}

func TestAGroupMadeForAnInviteGoesWithItOnceNobodyIsInIt(t *testing.T) {
	s, c := newSvc(t)
	adminSetup(t, s)
	group := func(name string, forInvite bool) int64 {
		id, err := s.CreateGroup(ctx, Group{Name: name, Perms: authz.View, ForInvite: forInvite})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	invite := func(email string, groups ...int64) int64 {
		if _, err := s.IssueNamedInvite(ctx, "Sam", email, groups, time.Hour); err != nil {
			t.Fatal(err)
		}
		in, err := s.Invites(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return in[len(in)-1].ID
	}
	exists := func(id int64) bool {
		var n int
		if err := s.DB.R.QueryRow(`SELECT count(*) FROM groups WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	own, plain, joined, shared := group("Own", true), group("Plain", false), group("Joined", true), group("Shared", true)
	if _, err := s.AddUser(ctx, "kim@example.com", "Kim", []int64{joined}); err != nil {
		t.Fatal(err)
	}
	invite("robin@example.com", shared)
	if err := s.CancelInvite(ctx, invite("sam@example.com", own, plain, joined, shared)); err != nil {
		t.Fatal(err)
	}
	if exists(own) || !exists(plain) || !exists(joined) || !exists(shared) {
		t.Errorf("after cancelling: own %v, plain %v, joined %v, shared %v", exists(own), exists(plain), exists(joined), exists(shared))
	}

	replaced := group("Replaced", true)
	invite("noor@example.com", replaced)
	later := group("Later", true)
	renewed := invite("noor@example.com", later)
	if _, err := s.RenewInvite(ctx, renewed, time.Hour); err != nil {
		t.Fatal(err)
	}
	if exists(replaced) || !exists(later) {
		t.Errorf("after replacing and renewing: replaced %v, later %v", exists(replaced), exists(later))
	}

	c.t = c.t.Add(2 * time.Hour)
	if _, err := s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(later) || exists(shared) || !exists(plain) {
		t.Errorf("after expiry: later %v, shared %v, plain %v", exists(later), exists(shared), exists(plain))
	}
}
