package auth

import (
	"context"
	"database/sql"
	"strings"

	"github.com/rossetv/archive/internal/authz"
)

// Group grants actions and a view of collections to its members.
type Group struct {
	ID             int64
	Name           string
	Perms          authz.Perm
	AllCollections bool
	Collections    []int64
}

func (s *Service) CreateGroup(ctx context.Context, g Group) (int64, error) {
	var id int64
	err := s.DB.Write(ctx, func(tx *sql.Tx) (err error) {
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
	res, err := tx.ExecContext(ctx, `INSERT INTO groups (name, perms, all_collections) VALUES (?, ?, ?)`, name, int64(g.Perms), g.AllCollections)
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
func (s *Service) UpdateGroup(ctx context.Context, g Group) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		name := strings.TrimSpace(g.Name)
		if name == "" {
			return errBad("group name is empty")
		}
		res, err := tx.ExecContext(ctx, `UPDATE groups SET name = ?, perms = ?, all_collections = ? WHERE id = ?`, name, int64(g.Perms), g.AllCollections, g.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if err := setGroupCollections(ctx, tx, g.ID, g.Collections); err != nil {
			return err
		}
		return guardAdmin(ctx, tx)
	})
}

func (s *Service) DeleteGroup(ctx context.Context, id int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM groups WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if err := dropInvitedGroup(ctx, tx, id); err != nil {
			return err
		}
		return guardAdmin(ctx, tx)
	})
}

func (s *Service) ListGroups(ctx context.Context) ([]Group, error) {
	rows, err := s.DB.R.QueryContext(ctx, `SELECT id, name, perms, all_collections FROM groups ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var out []Group
	for rows.Next() {
		var g Group
		var perms int64
		if err := rows.Scan(&g.ID, &g.Name, &perms, &g.AllCollections); err != nil {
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
		crows, err := s.DB.R.QueryContext(ctx, `SELECT collection_id FROM group_collections WHERE group_id = ? ORDER BY 1`, out[i].ID)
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
