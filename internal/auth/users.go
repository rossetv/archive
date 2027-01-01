package auth

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
)

// User is an account. Secrets are never part of it.
type User struct {
	ID          int64
	Email       string
	Name        string
	Disabled    bool
	HasPassword bool
	HasTOTP     bool
	CreatedAt   int64
	LastSeenAt  int64 // last visit through the gateway; 0 is never
	// SignInEnded is set once a change of access has ended how they signed in.
	SignInEnded bool
	GroupIDs    []int64
}

const userCols = `id, email, name, disabled, password_hash IS NOT NULL, totp_secret_enc IS NOT NULL, created_at, last_seen_at, sign_in_ended`

func scanUser(sc interface{ Scan(...any) error }) (User, error) {
	var u User
	err := sc.Scan(&u.ID, &u.Email, &u.Name, &u.Disabled, &u.HasPassword, &u.HasTOTP, &u.CreatedAt, &u.LastSeenAt, &u.SignInEnded)
	return u, err
}

// queryer is what the pool and a transaction both offer for reading rows.
type queryer interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

func loadGroupIDs(ctx context.Context, q queryer, userID int64) ([]int64, error) {
	return int64s(ctx, q, `SELECT group_id FROM group_members WHERE user_id = ? ORDER BY group_id`, userID)
}

func int64s(ctx context.Context, q queryer, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func createUserTx(ctx context.Context, tx *sql.Tx, email, name string, now int64) (int64, error) {
	email = strings.TrimSpace(email)
	if email == "" || !strings.Contains(email, "@") {
		return 0, errBad("email is not valid")
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO users (id, email, name, created_at)
		VALUES ((SELECT last + 1 FROM ids_used WHERE tbl = 'users'), ?, ?, ?)`, email, strings.TrimSpace(name), now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// errBad marks a problem with what the caller supplied.
type errBad string

func (e errBad) Error() string { return string(e) }

// CreateUser adds a user with no password and no groups.
func (s *Service) CreateUser(ctx context.Context, email, name string) (int64, error) {
	var id int64
	err := s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
		id, err = createUserTx(ctx, tx, email, name, s.now().Unix())
		return err
	})
	return id, err
}

func (s *Service) GetUser(ctx context.Context, id int64) (User, error) {
	u, err := scanUser(s.DB.R.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
	if err != nil {
		return User{}, mapNoRows(err)
	}
	u.GroupIDs, err = loadGroupIDs(ctx, s.DB.R, id)
	return u, err
}

func (s *Service) GetUserByEmail(ctx context.Context, email string) (User, error) {
	u, err := scanUser(s.DB.R.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE email = ? COLLATE NOCASE`, strings.TrimSpace(email)))
	if err != nil {
		return User{}, mapNoRows(err)
	}
	u.GroupIDs, err = loadGroupIDs(ctx, s.DB.R, u.ID)
	return u, err
}

// Seen notes that the person has just come through the gateway.
func (s *Service) Seen(ctx context.Context, id int64, at time.Time) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE users SET last_seen_at = ? WHERE id = ?`, at.Unix(), id)
		return err
	})
}

func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, u)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].GroupIDs, err = loadGroupIDs(ctx, s.DB.R, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AddUser creates a user with no password, in the given groups.
func (s *Service) AddUser(ctx context.Context, email, name string, groupIDs []int64, guards ...Guard) (int64, error) {
	var id int64
	err := s.write(ctx, guards, func(tx *sql.Tx) (err error) {
		if id, err = createUserTx(ctx, tx, email, name, s.now().Unix()); err != nil {
			return err
		}
		return s.changeGroups(ctx, tx, id, groupIDs)
	})
	return id, err
}

// EditUser changes a user's name and groups together.
func (s *Service) EditUser(ctx context.Context, id int64, name string, groupIDs []int64, guards ...Guard) error {
	return s.write(ctx, guards, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET name = ? WHERE id = ?`, strings.TrimSpace(name), id); err != nil {
			return err
		}
		return s.changeGroups(ctx, tx, id, groupIDs)
	})
}

// userOwnedRows delete the rows that belong to a user and end with their access.
var userOwnedRows = []string{
	`DELETE FROM sessions WHERE user_id = ?`, `DELETE FROM links WHERE user_id = ?`,
	`DELETE FROM passkeys WHERE user_id = ?`, `DELETE FROM stepup_grants WHERE user_id = ?`,
	`DELETE FROM passkey_ceremonies WHERE user_id = ?`, `DELETE FROM upload_links WHERE user_id = ?`,
	`DELETE FROM oauth_codes WHERE user_id = ?`, `DELETE FROM oauth_tokens WHERE user_id = ?`,
	`DELETE FROM mail_senders WHERE user_id = ?`, `DELETE FROM group_members WHERE user_id = ?`,
	`DELETE FROM claude_use WHERE user_id = ?`, `DELETE FROM pdf_passwords WHERE user_id = ?`,
}

// DeleteUser removes a user, refusing to remove the last admin. A user who
// owns documents cannot be removed without them, so they are retired
// instead: disabled, their credentials, sessions, tokens and groups ended and
// their email freed, with the documents and the name kept. Retiring an
// already retired user is ErrNotFound. A removed account's collection rules go
// with it.
func (s *Service) DeleteUser(ctx context.Context, id int64, guards ...Guard) error {
	return s.write(ctx, guards, func(tx *sql.Tx) error {
		var owned int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM documents WHERE owner_id = ?`, id).Scan(&owned); err != nil {
			return err
		}
		if err := s.endIssuedLinks(ctx, tx, id); err != nil {
			return err
		}
		groups, err := loadGroupIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		err = keepAccess(ctx, tx, func() error {
			if owned > 0 {
				return retireUser(ctx, tx, id)
			}
			// Their entries lose the user with the row, and would read as Archive's own.
			if _, err := tx.ExecContext(ctx, `UPDATE history SET user_gone = 1 WHERE user_id = ?`, id); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return ErrNotFound
			}
			_, err = tx.ExecContext(ctx, `DELETE FROM collection_rules WHERE kind = ? AND value = ?`, collections.BroughtBy, strconv.FormatInt(id, 10))
			return err
		})
		if err != nil {
			return err
		}
		// The group made to invite them goes with them.
		if err := s.dropInviteGroups(ctx, tx, []Invite{{GroupIDs: groups}}); err != nil {
			return err
		}
		return s.endOutgrownInvites(ctx, tx)
	})
}

func retireUser(ctx context.Context, tx *sql.Tx, id int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE users SET disabled = 1, email = 'removed-' || id || '@removed.invalid',
		password_hash = NULL, totp_secret_enc = NULL, locked_until = NULL WHERE id = ? AND disabled = 0`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	for _, q := range userOwnedRows {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}

// SetUserGroups replaces the user's group memberships.
func (s *Service) SetUserGroups(ctx context.Context, userID int64, groupIDs []int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error { return s.changeGroups(ctx, tx, userID, groupIDs) })
}

// changeGroups moves an existing user between groups.
func (s *Service) changeGroups(ctx context.Context, tx *sql.Tx, userID int64, groupIDs []int64) error {
	had, err := loadGroupIDs(ctx, tx, userID)
	if err != nil {
		return err
	}
	// A group somebody is put into by hand is more than its invite's.
	for _, g := range groupIDs {
		if !slices.Contains(had, g) {
			if _, err := tx.ExecContext(ctx, `UPDATE groups SET for_invite = 0 WHERE id = ?`, g); err != nil {
				return err
			}
		}
	}
	if err := s.changeAccess(ctx, tx, []int64{userID}, func() error { return setGroupsTx(ctx, tx, userID, groupIDs) }); err != nil {
		return err
	}
	// The group made to invite somebody goes once they are moved out of it.
	left := slices.DeleteFunc(had, func(g int64) bool { return slices.Contains(groupIDs, g) })
	return s.dropInviteGroups(ctx, tx, []Invite{{GroupIDs: left}})
}

// changeAccess runs a change to what users hold, under keepAccess.
func (s *Service) changeAccess(ctx context.Context, tx *sql.Tx, users []int64, change func() error) error {
	before := make([]authz.Principal, len(users))
	for i, id := range users {
		var err error
		if before[i], err = holdings(ctx, tx, id); err != nil {
			return err
		}
	}
	if err := keepAccess(ctx, tx, change); err != nil {
		return err
	}
	var ended []Ended
	for i, id := range users {
		after, err := holdings(ctx, tx, id)
		if err != nil {
			return err
		}
		if gains(before[i], after) {
			if err := s.endUserLinks(ctx, tx, id); err != nil {
				return err
			}
			e, err := s.endOutgrown(ctx, tx, after)
			if err != nil {
				return err
			}
			if e != nil {
				ended = append(ended, *e)
			}
		}
		if before[i].Has(authz.ManageUsers) && !after.Has(authz.ManageUsers) {
			if err := s.endIssuedLinks(ctx, tx, id); err != nil {
				return err
			}
		}
	}
	if err := s.endOutgrownInvites(ctx, tx); err != nil {
		return err
	}
	return s.judgeEnded(ctx, tx, ended)
}

func setGroupsTx(ctx context.Context, tx *sql.Tx, userID int64, groupIDs []int64) error {
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id = ?`, userID).Scan(&one); err != nil {
		return mapNoRows(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, g := range groupIDs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO group_members (group_id, user_id) VALUES (?, ?)`, g, userID); err != nil {
			return err
		}
	}
	return nil
}

// keepAccess runs change and rolls it back when it would leave nobody to run
// Archive: no enabled admin, or nobody left holding everything where someone did.
func keepAccess(ctx context.Context, tx *sql.Tx, change func() error) error {
	had, err := owners(ctx, tx)
	if err != nil {
		return err
	}
	if err := change(); err != nil {
		return err
	}
	if len(had) > 0 {
		has, err := owners(ctx, tx)
		if err != nil {
			return err
		}
		if len(has) == 0 {
			return ErrFullAccess
		}
	}
	return guardAdmin(ctx, tx)
}

// owners lists the enabled users who hold every permission and all collections,
// possibly through different groups.
func owners(ctx context.Context, q queryer) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.user_id, g.perms, g.all_collections FROM users u
		JOIN group_members m ON m.user_id = u.id JOIN groups g ON g.id = m.group_id WHERE u.disabled = 0`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	perms, all := map[int64]authz.Perm{}, map[int64]bool{}
	for rows.Next() {
		var id, p int64
		var a bool
		if err := rows.Scan(&id, &p, &a); err != nil {
			return nil, err
		}
		perms[id] |= authz.Perm(p)
		all[id] = all[id] || a
	}
	var out []int64
	for id, p := range perms {
		if all[id] && p&EveryPerm == EveryPerm {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// guardAdmin fails with ErrLastAdmin, rolling the change back, when no enabled
// user would be left who holds both ManageSettings and ManageUsers (possibly
// through different groups).
func guardAdmin(ctx context.Context, tx *sql.Tx) error {
	var admins int
	err := tx.QueryRowContext(ctx, adminCountSQL, int64(authz.ManageSettings), int64(authz.ManageUsers)).Scan(&admins)
	if err != nil {
		return err
	}
	if admins == 0 {
		return ErrLastAdmin
	}
	return nil
}

const holdsBoth = `u.disabled = 0
	AND EXISTS (SELECT 1 FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = u.id AND g.perms & ? != 0)
	AND EXISTS (SELECT 1 FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = u.id AND g.perms & ? != 0)`

const adminCountSQL = `SELECT COUNT(*) FROM users u WHERE ` + holdsBoth

// PrincipalFor builds the acting principal from the user's groups.
func (s *Service) PrincipalFor(ctx context.Context, userID int64) (authz.Principal, error) {
	return principalFor(ctx, s.DB.R, userID)
}

// PrincipalIn is PrincipalFor read through q, so that a transaction judges by
// the access that holds inside it.
func PrincipalIn(ctx context.Context, q db.Queryer, userID int64) (authz.Principal, error) {
	return principalFor(ctx, q, userID)
}

// reader is what both the pool and a transaction offer.
type reader interface {
	queryer
	rowQuerier
}

func principalFor(ctx context.Context, q reader, userID int64) (authz.Principal, error) {
	var disabled bool
	if err := q.QueryRowContext(ctx, `SELECT disabled FROM users WHERE id = ?`, userID).Scan(&disabled); err != nil {
		return authz.Principal{}, mapNoRows(err)
	}
	if disabled {
		return authz.Principal{}, ErrDisabled
	}
	return holdings(ctx, q, userID)
}

// holdings is what a user's groups give them, whether or not they can sign in.
func holdings(ctx context.Context, q queryer, userID int64) (authz.Principal, error) {
	p := authz.Principal{UserID: userID}
	rows, err := q.QueryContext(ctx, `SELECT g.id, g.perms, g.all_collections FROM groups g
		JOIN group_members m ON m.group_id = g.id WHERE m.user_id = ?`, userID)
	if err != nil {
		return p, err
	}
	for rows.Next() {
		var perms int64
		var all bool
		if err := rows.Scan(new(int64), &perms, &all); err != nil {
			_ = rows.Close()
			return p, err
		}
		p.Perms |= authz.Perm(perms)
		p.AllCollections = p.AllCollections || all
	}
	if err := rows.Close(); err != nil {
		return p, err
	}
	crows, err := q.QueryContext(ctx, `SELECT DISTINCT gc.collection_id FROM group_collections gc
		JOIN group_members m ON m.group_id = gc.group_id WHERE m.user_id = ? ORDER BY 1`, userID)
	if err != nil {
		return p, err
	}
	defer func() { _ = crows.Close() }()
	for crows.Next() {
		var c int64
		if err := crows.Scan(&c); err != nil {
			return p, err
		}
		p.Collections = append(p.Collections, c)
	}
	return p, crows.Err()
}
