package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
func (s *Service) IssueLink(ctx context.Context, kind string, userID *int64, payload any, ttl time.Duration) (string, error) {
	var plain string
	err := s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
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

// PeekLink reads a live link without using it.
func (s *Service) PeekLink(ctx context.Context, kind, plain string) (Link, error) {
	return scanLink(s.DB.R, ctx, liveLink, hashToken(plain), kind, s.now().Unix())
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
	l, err := scanLink(tx, ctx, liveLink, hashToken(plain), kind, now)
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
}

// IssueInvite makes a one-time invite link for an email, carrying the groups
// the new user will join.
func (s *Service) IssueInvite(ctx context.Context, email string, groupIDs []int64, ttl time.Duration) (string, error) {
	return s.IssueNamedInvite(ctx, "", email, groupIDs, ttl)
}

// IssueNamedInvite is IssueInvite for a person the admin named; the name is kept for
// when they accept. Earlier invites for the same address stop working.
func (s *Service) IssueNamedInvite(ctx context.Context, name, email string, groupIDs []int64, ttl time.Duration) (string, error) {
	if email == "" {
		return "", errBad("email is empty")
	}
	var plain string
	err := s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		if _, err = tx.ExecContext(ctx, `UPDATE links SET used_at = ? WHERE kind = 'invite' AND used_at IS NULL
			AND json_extract(payload, '$.email') = ? COLLATE NOCASE`, s.now().Unix(), email); err != nil {
			return err
		}
		plain, err = s.issueTx(ctx, tx, LinkInvite, nil, invitePayload{Name: strings.TrimSpace(name), Email: email, GroupIDs: groupIDs}, ttl)
		return err
	})
	return plain, err
}

// Invite is an invite link that has not been used, cancelled or expired.
type Invite struct {
	ID        int64
	Name      string
	Email     string
	GroupIDs  []int64
	ExpiresAt int64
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
		in.Name, in.Email, in.GroupIDs = p.Name, p.Email, p.GroupIDs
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
func (s *Service) CancelInvite(ctx context.Context, id int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error { return s.cancelInviteTx(ctx, tx, id) })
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
func (s *Service) RenewInvite(ctx context.Context, id int64, ttl time.Duration) (string, error) {
	var plain string
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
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
		plain, err = s.issueTx(ctx, tx, LinkInvite, nil, invitePayload{Name: in[0].Name, Email: in[0].Email, GroupIDs: in[0].GroupIDs}, ttl)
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
		pj, err := json.Marshal(invitePayload{Name: i.Name, Email: i.Email, GroupIDs: i.GroupIDs})
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE links SET payload = ? WHERE id = ?`, string(pj), i.ID); err != nil {
			return err
		}
	}
	return nil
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
func (s *Service) AcceptInvite(ctx context.Context, plain, name string) (int64, error) {
	var id int64
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		l, err := s.consumeTx(ctx, tx, LinkInvite, plain)
		if err != nil {
			return err
		}
		var p invitePayload
		if err := json.Unmarshal(l.Payload, &p); err != nil {
			return ErrInvalidLink
		}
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
		return setGroupsTx(ctx, tx, id, groups)
	})
	return id, err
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
		all := authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash |
			authz.Restore | authz.EmptyTrash | authz.ManageSettings | authz.ManageUsers
		gid, err := createGroupTx(ctx, tx, Group{Name: "Admins", Perms: all, AllCollections: true})
		if err != nil {
			return err
		}
		return setGroupsTx(ctx, tx, id, []int64{gid})
	})
	return id, err
}

// IssueRecovery makes a one-hour sign-in link for the first enabled user who
// holds both ManageSettings and ManageUsers.
func (s *Service) IssueRecovery(ctx context.Context) (string, error) {
	var id int64
	err := s.DB.R.QueryRowContext(ctx, `SELECT u.id FROM users u WHERE `+holdsBoth+` ORDER BY u.id LIMIT 1`,
		int64(authz.ManageSettings), int64(authz.ManageUsers)).Scan(&id)
	if err != nil {
		return "", mapNoRows(err)
	}
	return s.IssueLink(ctx, LinkRecovery, &id, nil, recoveryLinkTTL)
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
		return nil
	})
	return total, err
}
