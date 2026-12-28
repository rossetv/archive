package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
)

const (
	LinkSetup    = "setup"
	LinkInvite   = "invite"
	LinkRecovery = "recovery"
	LinkPasskey  = "passkey"

	setupLinkTTL    = 24 * time.Hour
	recoveryLinkTTL = time.Hour
)

// Link is a one-time token's record.
type Link struct {
	ID        int64
	Kind      string
	UserID    int64 // zero when the link names no user
	Payload   json.RawMessage
	ExpiresAt int64
}

// IssueLink stores a new one-time link and returns its plain token.
func (s *Service) IssueLink(ctx context.Context, kind string, userID *int64, payload any, ttl time.Duration, guards ...Guard) (string, error) {
	var plain string
	err := s.writeBy(ctx, guards, func(tx *sql.Tx, maker changeMaker) (err error) {
		if p, ok := payload.(PasskeyIssuer); ok {
			if p.Via, err = s.SessionOrigin(ctx, tx, maker.session, maker.user); err != nil {
				return err
			}
			payload = p
		}
		plain, err = s.issueTx(ctx, tx, kind, userID, payload, ttl)
		return err
	})
	return plain, err
}

func (s *Service) issueTx(ctx context.Context, tx *sql.Tx, kind string, userID *int64, payload any, ttl time.Duration) (string, error) {
	if payload == nil {
		payload = struct{}{}
	}
	pj, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	plain, hash := NewToken()
	_, err = tx.ExecContext(ctx, `INSERT INTO links (token_hash, kind, user_id, payload, expires_at) VALUES (?, ?, ?, ?, ?)`,
		hash, kind, userID, string(pj), s.now().Add(ttl).Unix())
	return plain, err
}

func scanLink(r rowQuerier, ctx context.Context, q string, args ...any) (Link, error) {
	var l Link
	var uid sql.NullInt64
	var pj string
	err := r.QueryRowContext(ctx, q, args...).Scan(&l.ID, &l.Kind, &uid, &pj, &l.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Link{}, ErrInvalidLink
	}
	l.UserID = uid.Int64
	l.Payload = json.RawMessage(pj)
	return l, err
}

const liveLink = `SELECT id, kind, user_id, payload, expires_at FROM links
	WHERE token_hash = ? AND kind = ? AND used_at IS NULL AND expires_at > ?`

// PasskeyIssuer is the payload of a passkey link made by another person.
type PasskeyIssuer struct {
	By int64 `json:"by"`
	// Via is the origin of the session it was made in.
	Via Origin `json:"via,omitempty"`
}

// PeekLink reads a live link without using it.
func (s *Service) PeekLink(ctx context.Context, kind, plain string) (Link, error) {
	return liveLinkFor(ctx, s.DB.R, kind, plain, s.now().Unix())
}

// liveLinkFor also refuses a passkey link whose maker no longer matches what its
// person holds and owns, and an invite whose maker may no longer grant it.
func liveLinkFor(ctx context.Context, q reader, kind, plain string, now int64) (Link, error) {
	l, err := scanLink(q, ctx, liveLink, hashToken(plain), kind, now)
	if err == nil && kind == LinkInvite {
		var p invitePayload
		if json.Unmarshal(l.Payload, &p) != nil {
			return Link{}, ErrInvalidLink
		}
		ok, err := makerMayGrant(ctx, q, p.By, p.GroupIDs)
		if err == nil && !ok {
			err = ErrInvalidLink
		}
		if err != nil {
			return Link{}, err
		}
	}
	if err != nil || kind != LinkPasskey {
		return l, err
	}
	var p PasskeyIssuer
	if err := json.Unmarshal(l.Payload, &p); err != nil {
		return Link{}, ErrInvalidLink
	}
	short, err := issuerFallsShort(ctx, q, p.By, l.UserID)
	if err == nil && short {
		err = ErrInvalidLink
	}
	if err != nil {
		return Link{}, err
	}
	return l, nil
}

// issuerFallsShort reports whether a person holds anything, or owns a document,
// beyond the maker of their link. Nobody falls short of themselves, nor does a
// link nobody made (by 0).
func issuerFallsShort(ctx context.Context, q reader, by, userID int64) (bool, error) {
	if by == 0 || by == userID {
		return false, nil
	}
	issuer, err := holdings(ctx, q, by)
	if err != nil {
		return false, err
	}
	person, err := holdings(ctx, q, userID)
	if err != nil || gains(issuer, person) {
		return true, err
	}
	return ownsUnseen(ctx, q, issuer, userID)
}

// endIssuedLinks ends the unused passkey links a person made for others and the
// sessions started from any they made.
func (s *Service) endIssuedLinks(ctx context.Context, tx *sql.Tx, by int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE kind = ? AND used_at IS NULL AND json_extract(payload, '$.by') = ?`,
		s.now().Unix(), LinkPasskey, by); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE link = 1 AND link_by = ?`, by)
	return err
}

// endUserLinks ends a person's unused passkey and password links and the
// sessions such links started. The recover command's link is another kind.
func (s *Service) endUserLinks(ctx context.Context, tx *sql.Tx, userID int64) error {
	if err := s.endPasskeyLinks(ctx, tx, userID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND link = 1`, userID)
	return err
}

func (s *Service) endPasskeyLinks(ctx context.Context, tx *sql.Tx, userID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE user_id = ? AND kind = ? AND used_at IS NULL`,
		s.now().Unix(), userID, LinkPasskey)
	return err
}

// ConsumeLink uses a live link; only one caller can ever succeed.
func (s *Service) ConsumeLink(ctx context.Context, kind, plain string) (Link, error) {
	var l Link
	err := s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		l, err = s.consumeTx(ctx, tx, kind, plain)
		return err
	})
	return l, err
}

func (s *Service) consumeTx(ctx context.Context, tx *sql.Tx, kind, plain string) (Link, error) {
	now := s.now().Unix()
	l, err := liveLinkFor(ctx, tx, kind, plain, now)
	if err != nil {
		return Link{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE id = ? AND used_at IS NULL`, now, l.ID)
	if err != nil {
		return Link{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Link{}, ErrInvalidLink
	}
	return l, nil
}

// EnsureSetupLink issues a fresh setup link when no user exists, voiding older
// ones (a stored link cannot be shown again). created is false once users exist.
func (s *Service) EnsureSetupLink(ctx context.Context) (plain string, created bool, err error) {
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil || n > 0 {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE kind = 'setup' AND used_at IS NULL`, s.now().Unix()); err != nil {
			return err
		}
		plain, err = s.issueTx(ctx, tx, LinkSetup, nil, nil, setupLinkTTL)
		created = err == nil
		return err
	})
	return plain, created, err
}

type invitePayload struct {
	Name     string  `json:"name,omitempty"`
	Email    string  `json:"email"`
	GroupIDs []int64 `json:"group_ids"`
	// Ended marks an invite whose link no longer works but which can be renewed.
	Ended bool `json:"ended,omitempty"`
	// By is who made the invite, zero on one that does not say.
	By int64 `json:"by,omitempty"`
	// Via is the origin of the session it was made in.
	Via Origin `json:"via,omitempty"`
}

// IssueInvite makes a one-time invite link for an email, carrying the groups
// the new user will join.
func (s *Service) IssueInvite(ctx context.Context, email string, groupIDs []int64, ttl time.Duration) (string, error) {
	return s.IssueNamedInvite(ctx, "", email, groupIDs, ttl)
}

// IssueNamedInvite is IssueInvite for a person the admin named; the name is kept for
// when they accept. Earlier invites for the same address stop working.
func (s *Service) IssueNamedInvite(ctx context.Context, name, email string, groupIDs []int64, ttl time.Duration, guards ...Guard) (string, error) {
	if email == "" {
		return "", errBad("email is empty")
	}
	var plain string
	err := s.writeBy(ctx, guards, func(tx *sql.Tx, maker changeMaker) (err error) {
		via, err := s.SessionOrigin(ctx, tx, maker.session, maker.user)
		if err != nil {
			return err
		}
		replaced, err := scanInvites(ctx, tx, pendingInvites+` AND json_extract(payload, '$.email') = ? COLLATE NOCASE`, s.now().Unix(), email)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE kind = 'invite' AND used_at IS NULL
			AND json_extract(payload, '$.email') = ? COLLATE NOCASE`, s.now().Unix(), email); err != nil {
			return err
		}
		if plain, err = s.issueTx(ctx, tx, LinkInvite, nil, invitePayload{Name: strings.TrimSpace(name), Email: email, GroupIDs: groupIDs, By: maker.user, Via: via}, ttl); err != nil {
			return err
		}
		return s.dropInviteGroups(ctx, tx, replaced)
	})
	return plain, err
}

// Invite is an invite that has not been used, cancelled or expired. An ended
// one has no working link until it is renewed.
type Invite struct {
	ID        int64
	Name      string
	Email     string
	GroupIDs  []int64
	ExpiresAt int64
	Ended     bool
	By        int64 // zero when the invite does not say who made it
	Via       Origin
}

func (i Invite) payload() invitePayload {
	return invitePayload{Name: i.Name, Email: i.Email, GroupIDs: i.GroupIDs, Ended: i.Ended, By: i.By, Via: i.Via}
}

const pendingInvites = `SELECT id, payload, expires_at FROM links WHERE kind = 'invite' AND used_at IS NULL AND expires_at > ?`

func scanInvites(ctx context.Context, q queryer, query string, args ...any) ([]Invite, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Invite
	for rows.Next() {
		var in Invite
		var pj string
		if err := rows.Scan(&in.ID, &pj, &in.ExpiresAt); err != nil {
			return nil, err
		}
		var p invitePayload
		if err := json.Unmarshal([]byte(pj), &p); err != nil {
			return nil, err
		}
		in.Name, in.Email, in.GroupIDs, in.Ended, in.By, in.Via = p.Name, p.Email, p.GroupIDs, p.Ended, p.By, p.Via
		out = append(out, in)
	}
	return out, rows.Err()
}

// Invites lists the pending invites, oldest first.
func (s *Service) Invites(ctx context.Context) ([]Invite, error) {
	return scanInvites(ctx, s.DB.R, pendingInvites+` ORDER BY id`, s.now().Unix())
}

// PendingInvite returns one pending invite, or ErrNotFound.
func (s *Service) PendingInvite(ctx context.Context, id int64) (Invite, error) {
	in, err := scanInvites(ctx, s.DB.R, pendingInvites+` AND id = ?`, s.now().Unix(), id)
	if err != nil {
		return Invite{}, err
	}
	if len(in) == 0 {
		return Invite{}, ErrNotFound
	}
	return in[0], nil
}

// CancelInvite stops a pending invite's link from working.
func (s *Service) CancelInvite(ctx context.Context, id int64, guards ...Guard) error {
	return s.write(ctx, guards, func(tx *sql.Tx) error {
		in, err := scanInvites(ctx, tx, pendingInvites+` AND id = ?`, s.now().Unix(), id)
		if err != nil {
			return err
		}
		if err := s.cancelInviteTx(ctx, tx, id); err != nil {
			return err
		}
		return s.dropInviteGroups(ctx, tx, in)
	})
}

// dropInviteGroups removes the groups made for the gone invites that have no
// member and that no waiting invite names.
func (s *Service) dropInviteGroups(ctx context.Context, tx *sql.Tx, gone []Invite) error {
	if len(gone) == 0 {
		return nil
	}
	waiting, err := scanInvites(ctx, tx, pendingInvites, s.now().Unix())
	if err != nil {
		return err
	}
	for _, in := range gone {
		for _, g := range in.GroupIDs {
			if slices.ContainsFunc(waiting, func(w Invite) bool { return slices.Contains(w.GroupIDs, g) }) {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM groups WHERE id = ? AND for_invite = 1
				AND NOT EXISTS (SELECT 1 FROM group_members WHERE group_id = groups.id)`, g); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) cancelInviteTx(ctx context.Context, tx *sql.Tx, id int64) error {
	now := s.now().Unix()
	res, err := tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE id = ? AND kind = 'invite' AND used_at IS NULL AND expires_at > ?`, now, id, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RenewInvite replaces a pending invite with a new link for the same person.
func (s *Service) RenewInvite(ctx context.Context, id int64, ttl time.Duration, guards ...Guard) (string, error) {
	var plain string
	err := s.writeBy(ctx, guards, func(tx *sql.Tx, maker changeMaker) error {
		in, err := scanInvites(ctx, tx, pendingInvites+` AND id = ?`, s.now().Unix(), id)
		if err != nil {
			return err
		}
		if len(in) == 0 {
			return ErrNotFound
		}
		if err := s.cancelInviteTx(ctx, tx, id); err != nil {
			return err
		}
		next := in[0].payload()
		next.Ended = false
		if maker.user != 0 {
			next.By = maker.user
			if next.Via, err = s.SessionOrigin(ctx, tx, maker.session, maker.user); err != nil {
				return err
			}
		}
		plain, err = s.issueTx(ctx, tx, LinkInvite, nil, next, ttl)
		return err
	})
	return plain, err
}

// dropInvitedGroup takes a deleted group out of every unused invite.
func dropInvitedGroup(ctx context.Context, tx *sql.Tx, group int64) error {
	in, err := scanInvites(ctx, tx, pendingInvites, 0)
	if err != nil {
		return err
	}
	for _, i := range in {
		n := len(i.GroupIDs)
		i.GroupIDs = slices.DeleteFunc(i.GroupIDs, func(g int64) bool { return g == group })
		if len(i.GroupIDs) == n {
			continue
		}
		pj, err := json.Marshal(i.payload())
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE links SET payload = ? WHERE id = ?`, string(pj), i.ID); err != nil {
			return err
		}
	}
	return nil
}

// endInvites stops the links of the pending invites end picks, keeping them
// listed so that they can be renewed.
func (s *Service) endInvites(ctx context.Context, tx *sql.Tx, end func(Invite) (bool, error)) error {
	in, err := scanInvites(ctx, tx, pendingInvites, s.now().Unix())
	if err != nil {
		return err
	}
	for _, i := range in {
		if i.Ended {
			continue
		}
		if picked, err := end(i); err != nil {
			return err
		} else if !picked {
			continue
		}
		i.Ended = true
		pj, err := json.Marshal(i.payload())
		if err != nil {
			return err
		}
		_, unknown := NewToken()
		if _, err := tx.ExecContext(ctx, `UPDATE links SET token_hash = ?, payload = ? WHERE id = ?`, unknown, string(pj), i.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) endOutgrownInvites(ctx context.Context, tx *sql.Tx) error {
	return s.endInvites(ctx, tx, func(i Invite) (bool, error) {
		ok, err := makerMayGrant(ctx, tx, i.By, i.GroupIDs)
		return !ok, err
	})
}

// makerMayGrant reports whether an invite's maker can still manage people and
// holds all its groups give. An invite that names no maker (by 0) passes.
func makerMayGrant(ctx context.Context, q reader, by int64, groupIDs []int64) (bool, error) {
	if by == 0 {
		return true, nil
	}
	maker, err := principalFor(ctx, q, by)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrDisabled) {
		return false, nil
	}
	if err != nil || !maker.Has(authz.ManageUsers) {
		return false, err
	}
	groups, err := listGroups(ctx, q)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(groups, func(g Group) bool {
		return slices.Contains(groupIDs, g.ID) && gains(maker, g.holds())
	}), nil
}

// InviteEmail returns the email an invite is for, without using it.
func (s *Service) InviteEmail(ctx context.Context, plain string) (string, error) {
	email, _, err := s.InviteWho(ctx, plain)
	return email, err
}

// InviteWho returns the email and the name the admin gave ("" when none) an invite is
// for, without using it.
func (s *Service) InviteWho(ctx context.Context, plain string) (email, name string, err error) {
	l, err := s.PeekLink(ctx, LinkInvite, plain)
	if err != nil {
		return "", "", err
	}
	var p invitePayload
	if err := json.Unmarshal(l.Payload, &p); err != nil {
		return "", "", ErrInvalidLink
	}
	return p.Email, p.Name, nil
}

// AcceptInvite uses the link and creates the user with the invited groups that still exist.
// It also returns the invite's origin, for their first session. Each record runs
// in the same transaction, so what it writes stands or falls with the user.
func (s *Service) AcceptInvite(ctx context.Context, plain, name string, record ...func(*sql.Tx, int64) error) (id int64, origin Origin, err error) {
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		l, err := s.consumeTx(ctx, tx, LinkInvite, plain)
		if err != nil {
			return err
		}
		var p invitePayload
		if err := json.Unmarshal(l.Payload, &p); err != nil {
			return ErrInvalidLink
		}
		origin = p.Via.with(p.By)
		if id, err = createUserTx(ctx, tx, p.Email, name, s.now().Unix()); err != nil {
			return err
		}
		var groups []int64
		for _, g := range p.GroupIDs {
			var one int
			switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM groups WHERE id = ?`, g).Scan(&one); {
			case err == nil:
				groups = append(groups, g)
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		if err := setGroupsTx(ctx, tx, id, groups); err != nil {
			return err
		}
		for _, r := range record {
			if err := r(tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	return id, origin, err
}

// CompleteSetup uses the setup link and creates the first user in a built-in
// Admins group. It refuses once any user exists.
func (s *Service) CompleteSetup(ctx context.Context, plain, email, name string) (int64, error) {
	var id int64
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrSetupDone
		}
		if _, err := s.consumeTx(ctx, tx, LinkSetup, plain); err != nil {
			return err
		}
		var err error
		if id, err = createUserTx(ctx, tx, email, name, s.now().Unix()); err != nil {
			return err
		}
		gid, err := createGroupTx(ctx, tx, Group{Name: "Admins", Perms: EveryPerm, AllCollections: true})
		if err != nil {
			return err
		}
		return setGroupsTx(ctx, tx, id, []int64{gid})
	})
	return id, err
}

// IssueRecovery makes a one-hour sign-in link for an enabled user who holds both
// ManageSettings and ManageUsers, one who holds everything when there is one.
func (s *Service) IssueRecovery(ctx context.Context) (string, error) {
	id, err := recoveryUser(ctx, s.DB.R)
	if err != nil {
		return "", err
	}
	return s.IssueLink(ctx, LinkRecovery, &id, nil, recoveryLinkTTL)
}

func recoveryUser(ctx context.Context, q reader) (int64, error) {
	ids, err := int64s(ctx, q, `SELECT u.id FROM users u WHERE `+holdsBoth+` ORDER BY u.id`,
		int64(authz.ManageSettings), int64(authz.ManageUsers))
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, ErrNotFound
	}
	for _, id := range ids {
		p, err := holdings(ctx, q, id)
		if err != nil {
			return 0, err
		}
		if p.AllCollections && p.Perms&EveryPerm == EveryPerm {
			return id, nil
		}
	}
	return ids[0], nil
}

// RestoreFullAccess gives the administrator IssueRecovery would pick every
// permission and all collections when no enabled user holds them, and reports
// whether it did. It is for whoever holds the machine Archive runs on.
func (s *Service) RestoreFullAccess(ctx context.Context) (restored bool, err error) {
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		held, err := owners(ctx, tx)
		if err != nil || len(held) > 0 {
			return err
		}
		id, err := recoveryUser(ctx, tx)
		if err != nil {
			return err
		}
		restored = true
		return s.giveEverything(ctx, tx, id)
	})
	return restored && err == nil, err
}

// giveEverything adds the user to a group holding everything, making one when
// there is none; no existing group is changed.
func (s *Service) giveEverything(ctx context.Context, tx *sql.Tx, userID int64) error {
	var gid int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM groups WHERE all_collections = 1 AND perms & ? = ? ORDER BY id LIMIT 1`,
		int64(EveryPerm), int64(EveryPerm)).Scan(&gid)
	if errors.Is(err, sql.ErrNoRows) {
		name := "Full access"
		for n := 2; ; n++ {
			var taken bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM groups WHERE name = ? COLLATE NOCASE)`, name).Scan(&taken); err != nil {
				return err
			}
			if !taken {
				break
			}
			name = fmt.Sprintf("Full access %d", n)
		}
		gid, err = createGroupTx(ctx, tx, Group{Name: name, Perms: EveryPerm, AllCollections: true})
	}
	if err != nil {
		return err
	}
	ids, err := loadGroupIDs(ctx, tx, userID)
	if err != nil {
		return err
	}
	return s.changeGroups(JudgingEnded(ctx, func(View, []Ended) error { return nil }), tx, userID, append(ids, gid))
}

// grantGrace keeps an unused step-up grant past its expiry for as long as a
// passkey ceremony begun before it can still finish and consume it, plus a
// minute of slack because times are whole seconds and finish works between
// taking the ceremony and using the grant.
const grantGrace = limits.PasskeyCeremonyTTL + time.Minute

// Prune deletes expired sessions, used or expired links and used step-up
// grants or ones expired beyond the grace, and returns how many rows went.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	now := s.now().Unix()
	var total int64
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []struct {
			sql string
			arg int64
		}{
			{`DELETE FROM sessions WHERE expires_at <= ?`, now},
			{`DELETE FROM links WHERE used_at IS NOT NULL OR expires_at <= ?`, now},
			{`DELETE FROM stepup_grants WHERE used_at IS NOT NULL OR expires_at <= ?`, now - int64(grantGrace/time.Second)},
		} {
			res, err := tx.ExecContext(ctx, q.sql, q.arg)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			total += n
		}
		// Whatever left them unused: an invite that ran out, or one never sent.
		made, err := int64s(ctx, tx, `SELECT id FROM groups WHERE for_invite = 1`)
		if err != nil {
			return err
		}
		return s.dropInviteGroups(ctx, tx, []Invite{{GroupIDs: made}})
	})
	return total, err
}
