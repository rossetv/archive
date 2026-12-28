package auth

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/authz"
)

// EveryPerm is every permission there is.
const EveryPerm = authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash |
	authz.Restore | authz.EmptyTrash | authz.ManageSettings | authz.ManageUsers

// changeMaker is who makes a change and in which session, zero when no guard said.
type changeMaker struct{ user, session int64 }

// Guard judges a change inside the change's own transaction, before anything is
// altered, so that another change cannot slip between the two. An error abandons it.
type Guard func(View) error

// View reads the state a guarded change is about to alter.
type View struct {
	ctx   context.Context
	tx    reader
	s     *Service
	maker *changeMaker
	after *[]Guard
}

// MadeBy records who is making the change, and in which session (0 for none), for
// what goes on depending on them.
func (v View) MadeBy(userID, sessionID int64) { *v.maker = changeMaker{userID, sessionID} }

// Afterwards judges the change once it is made, still inside its transaction. An
// error abandons it.
func (v View) Afterwards(g Guard) { *v.after = append(*v.after, g) }

// Principal is what an enabled user holds.
func (v View) Principal(userID int64) (authz.Principal, error) {
	return principalFor(v.ctx, v.tx, userID)
}

// Groups lists every group.
func (v View) Groups() ([]Group, error) { return listGroups(v.ctx, v.tx) }

// UserName is the name a user has.
func (v View) UserName(userID int64) (name string, err error) {
	err = v.tx.QueryRowContext(v.ctx, `SELECT name FROM users WHERE id = ?`, userID).Scan(&name)
	return name, mapNoRows(err)
}

// UserGroups returns the ids of the groups a user is in.
func (v View) UserGroups(userID int64) ([]int64, error) { return loadGroupIDs(v.ctx, v.tx, userID) }

// Invites lists the pending invites.
func (v View) Invites() ([]Invite, error) {
	return scanInvites(v.ctx, v.tx, pendingInvites, v.s.now().Unix())
}

// OwnsUnseen reports whether a user owns a document, live or in the Trash, that
// caller cannot see.
func (v View) OwnsUnseen(caller authz.Principal, userID int64) (bool, error) {
	return ownsUnseen(v.ctx, v.tx, caller, userID)
}

func ownsUnseen(ctx context.Context, q rowQuerier, caller authz.Principal, owner int64) (bool, error) {
	if caller.UserID == owner {
		return false, nil
	}
	seen, args := "0", []any{owner}
	if caller.Has(authz.View) {
		live, liveArgs := authz.Visible(caller, "d", authz.Live)
		binned, binnedArgs := authz.Visible(caller, "d", authz.InTrash)
		seen, args = live+" OR "+binned, append(append(args, liveArgs...), binnedArgs...)
	}
	var unseen bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents d WHERE d.owner_id = ? AND NOT (`+seen+`))`, args...).Scan(&unseen) //nolint:gosec // Visible binds its values
	return unseen, err
}

// write runs fn in a transaction once every guard has passed in it.
func (s *Service) write(ctx context.Context, guards []Guard, fn func(tx *sql.Tx) error) error {
	return s.writeBy(ctx, guards, func(tx *sql.Tx, _ changeMaker) error { return fn(tx) })
}

// writeBy is write for a change that keeps who made it.
func (s *Service) writeBy(ctx context.Context, guards []Guard, fn func(tx *sql.Tx, maker changeMaker) error) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		var maker changeMaker
		var after []Guard
		v := View{ctx, tx, s, &maker, &after}
		for _, g := range guards {
			if err := g(v); err != nil {
				return err
			}
		}
		if err := fn(tx, maker); err != nil {
			return err
		}
		for _, g := range after {
			if err := g(v); err != nil {
				return err
			}
		}
		return nil
	})
}

// gains reports whether after holds anything before did not.
func gains(before, after authz.Principal) bool {
	if after.Perms&^before.Perms != 0 {
		return true
	}
	if before.AllCollections {
		return false
	}
	return after.AllCollections || slices.ContainsFunc(after.Collections, func(c int64) bool {
		return !slices.Contains(before.Collections, c)
	})
}

// Group grants actions and a view of collections to its members.
type Group struct {
	ID             int64
	Name           string
	Perms          authz.Perm
	AllCollections bool
	Collections    []int64
	// ForInvite marks a group made for an invite, which goes with it until
	// somebody gives the group another purpose.
	ForInvite bool
}

func (s *Service) CreateGroup(ctx context.Context, g Group, guards ...Guard) (int64, error) {
	var id int64
	err := s.write(ctx, guards, func(tx *sql.Tx) (err error) {
		id, err = createGroupTx(ctx, tx, g)
		return err
	})
	return id, err
}

func createGroupTx(ctx context.Context, tx *sql.Tx, g Group) (int64, error) {
	name := strings.TrimSpace(g.Name)
	if name == "" {
		return 0, errBad("group name is empty")
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO groups (id, name, perms, all_collections, for_invite)
		VALUES ((SELECT last + 1 FROM ids_used WHERE tbl = 'groups'), ?, ?, ?, ?)`, name, int64(g.Perms), g.AllCollections, g.ForInvite)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, setGroupCollections(ctx, tx, id, g.Collections)
}

func setGroupCollections(ctx context.Context, tx *sql.Tx, id int64, cols []int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_collections WHERE group_id = ?`, id); err != nil {
		return err
	}
	for _, c := range cols {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO group_collections (group_id, collection_id) VALUES (?, ?)`, id, c); err != nil {
			return err
		}
	}
	return nil
}

// UpdateGroup replaces a group's name, permissions and collections.
func (s *Service) UpdateGroup(ctx context.Context, g Group, guards ...Guard) error {
	return s.write(ctx, guards, func(tx *sql.Tx) error {
		name := strings.TrimSpace(g.Name)
		if name == "" {
			return errBad("group name is empty")
		}
		groups, err := listGroups(ctx, tx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(groups, func(o Group) bool { return o.ID == g.ID })
		if i < 0 {
			return ErrNotFound
		}
		old := groups[i]
		members, err := groupMembers(ctx, tx, g.ID)
		if err != nil {
			return err
		}
		err = s.changeAccess(ctx, tx, members, func() error {
			if _, err := tx.ExecContext(ctx, `UPDATE groups SET name = ?, perms = ?, all_collections = ?, for_invite = 0 WHERE id = ?`, name, int64(g.Perms), g.AllCollections, g.ID); err != nil {
				return err
			}
			return setGroupCollections(ctx, tx, g.ID, g.Collections)
		})
		if err != nil || !gains(old.holds(), g.holds()) {
			return err
		}
		return s.endInvites(ctx, tx, func(i Invite) (bool, error) {
			if !slices.Contains(i.GroupIDs, g.ID) {
				return false, nil
			}
			for _, id := range i.Via {
				held, err := holdings(ctx, tx, id)
				if err != nil || gains(held, g.holds()) {
					return true, err
				}
			}
			return i.By == 0, nil
		})
	})
}

func groupMembers(ctx context.Context, tx *sql.Tx, id int64) ([]int64, error) {
	return int64s(ctx, tx, `SELECT user_id FROM group_members WHERE group_id = ?`, id)
}

func (g Group) holds() authz.Principal {
	return authz.Principal{Perms: g.Perms, AllCollections: g.AllCollections, Collections: g.Collections}
}

func (s *Service) DeleteGroup(ctx context.Context, id int64, guards ...Guard) error {
	return s.write(ctx, guards, func(tx *sql.Tx) error {
		members, err := groupMembers(ctx, tx, id)
		if err != nil {
			return err
		}
		return s.changeAccess(ctx, tx, members, func() error {
			res, err := tx.ExecContext(ctx, `DELETE FROM groups WHERE id = ?`, id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return ErrNotFound
			}
			return dropInvitedGroup(ctx, tx, id)
		})
	})
}

func (s *Service) ListGroups(ctx context.Context) ([]Group, error) { return listGroups(ctx, s.DB.R) }

func listGroups(ctx context.Context, q queryer) ([]Group, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, perms, all_collections, for_invite FROM groups ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var out []Group
	for rows.Next() {
		var g Group
		var perms int64
		if err := rows.Scan(&g.ID, &g.Name, &perms, &g.AllCollections, &g.ForInvite); err != nil {
			_ = rows.Close()
			return nil, err
		}
		g.Perms = authz.Perm(perms)
		out = append(out, g)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		crows, err := q.QueryContext(ctx, `SELECT collection_id FROM group_collections WHERE group_id = ? ORDER BY 1`, out[i].ID)
		if err != nil {
			return nil, err
		}
		for crows.Next() {
			var c int64
			if err := crows.Scan(&c); err != nil {
				_ = crows.Close()
				return nil, err
			}
			out[i].Collections = append(out[i].Collections, c)
		}
		if err := crows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
