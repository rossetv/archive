package taxonomy

// The other names a value is "Also written as". A merge and a rename add them,
// and the change's journal entry keeps what its undo has to put back.

import (
	"context"
	"database/sql"
	"errors"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
)

type alias struct {
	Name  string `json:"name"`
	Value int64  `json:"value,omitempty"`
	Batch string `json:"batch,omitempty"`
}

type idShown struct {
	Norm  string `json:"norm"`
	Shown string `json:"shown"`
}

// extra is what a change keeps in value_changes beside its names, for its undo.
type extra struct {
	Name    string    `json:"name,omitempty"`    // the removed account's
	Own     string    `json:"own,omitempty"`     // the removed or renamed account's own name before
	IDs     []idShown `json:"ids,omitempty"`     // of the removed account
	Aliases []alias   `json:"aliases,omitempty"` // of the removed value
	Dropped []alias   `json:"dropped,omitempty"` // other names this change took away
	Split   bool      `json:"split,omitempty"`   // the change is an ActionSplit
}

func queryAliases(ctx context.Context, tx *sql.Tx, where string, args ...any) ([]alias, error) {
	rows, err := tx.QueryContext(ctx, "SELECT name, value_id, batch FROM attribute_aliases WHERE "+where, args...) //nolint:gosec // conditions are fixed text
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []alias
	for rows.Next() {
		var a alias
		if err := rows.Scan(&a.Name, &a.Value, &a.Batch); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// dropAlias takes the name from whatever it was another name of, and says what
// that was.
func dropAlias(ctx context.Context, tx *sql.Tx, k kindInfo, name string) ([]alias, error) {
	was, err := queryAliases(ctx, tx, "attribute_id = ? AND name = ? COLLATE "+db.SameNames, k.ID, name)
	if err != nil {
		return nil, err
	}
	return was, attributes.DropAlias(ctx, tx, k.Attribute, name)
}

// reachAlias refuses a name that is another name of a value p may not change,
// which taking it would rewrite unseen. id is the value that is to have it.
func reachAlias(ctx context.Context, tx *sql.Tx, p authz.Principal, k kindInfo, name string, id int64) error {
	var other int64
	err := tx.QueryRowContext(ctx, "SELECT value_id FROM attribute_aliases WHERE attribute_id = ? AND name = ? COLLATE "+db.SameNames+" AND value_id <> ?", //nolint:gosec // the collation is a constant
		k.ID, name, id).Scan(&other)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkReach(ctx, tx, p, k, other); !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return ErrNameUnusable
}

// takeName is dropAlias that leaves a value p may not change its other name, and
// says whether the name is free for id now.
func takeName(ctx context.Context, tx *sql.Tx, p authz.Principal, k kindInfo, name string, id int64) ([]alias, bool, error) {
	err := reachAlias(ctx, tx, p, k, name, id)
	if errors.Is(err, ErrNameUnusable) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	was, err := dropAlias(ctx, tx, k, name)
	return was, true, err
}

// restoreAliases gives back the names a change took away. One whose value is
// gone, or that is a value's name by now, is passed over.
func restoreAliases(ctx context.Context, tx *sql.Tx, k kindInfo, was []alias, oldID, id int64) error {
	for _, a := range was {
		value := a.Value
		if value == oldID {
			value = id
		}
		_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO attribute_aliases (attribute_id, name, value_id, batch) SELECT ?1, ?2, ?3, ?4"+ //nolint:gosec // tables come from fixed text
			" WHERE EXISTS (SELECT 1 FROM "+k.source.Values+" WHERE id = ?3) AND NOT EXISTS (SELECT 1 FROM "+k.source.Values+" WHERE name = ?2)",
			k.ID, a.Name, value, a.Batch)
		if err != nil {
			return err
		}
	}
	return nil
}

// also is the other names of the kind's values as p may be told them, by value.
func (s *Service) also(ctx context.Context, p authz.Principal, k kindInfo) (map[int64][]string, error) {
	rows, err := s.DB.R.QueryContext(ctx, "SELECT a.value_id, a.name FROM attribute_aliases a WHERE a.attribute_id = ?"+ //nolint:gosec // tables and the collation come from fixed text
		" AND NOT EXISTS (SELECT 1 FROM "+k.source.Values+" v WHERE v.name = a.name) ORDER BY a.name COLLATE "+db.Natural, k.ID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64][]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = append(out[id], name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if len(out) == 0 || seesEverything(p) && SeesTrash(p) {
		return out, nil
	}
	// An other name may be one that only an unseen document went by.
	seen, args := seenScope(p, "d")
	hidden, err := s.DB.R.QueryContext(ctx, "SELECT DISTINCT vid FROM ("+usage(k, "NOT ("+seen+")")+")", args...) //nolint:gosec // table names come from fixed text
	if err != nil {
		return nil, err
	}
	defer func() { _ = hidden.Close() }()
	for hidden.Next() {
		var id int64
		if err := hidden.Scan(&id); err != nil {
			return nil, err
		}
		delete(out, id)
	}
	return out, hidden.Err()
}

func hasNames(k kindInfo) bool { return !k.account() }

// AddName makes name another name of a value: from then on it is filed and
// typed as that value.
func (s *Service) AddName(ctx context.Context, p authz.Principal, kind string, id int64, name string) error {
	name, err := cleanName(name)
	if err != nil {
		return err
	}
	return s.change(ctx, p, kind, id, hasNames, func(tx *sql.Tx, k kindInfo) error {
		own, err := valueName(ctx, tx, k, id)
		if err != nil || db.SameName(own, name) {
			return err
		}
		other, err := db.Named(ctx, tx, k.source.Values, name, id)
		taken := err == nil
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, "SELECT value_id FROM attribute_aliases WHERE attribute_id = ? AND name = ? COLLATE "+db.SameNames+" AND value_id <> ?", //nolint:gosec // the collation is a constant
				k.ID, name, id).Scan(&other)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			if err := checkReach(ctx, tx, p, k, other); errors.Is(err, store.ErrNotFound) {
				return ErrNameUnusable
			} else if err != nil {
				return err
			}
			if taken {
				return &NameTakenError{name}
			}
		}
		return attributes.AddAlias(ctx, tx, k.Attribute, name, id, "")
	})
}

// RemoveName takes one of the other names off a value.
func (s *Service) RemoveName(ctx context.Context, p authz.Principal, kind string, id int64, name string) error {
	return s.change(ctx, p, kind, id, hasNames, func(tx *sql.Tx, k kindInfo) error {
		was, err := queryAliases(ctx, tx, "attribute_id = ? AND value_id = ? AND name = ? COLLATE "+db.SameNames, k.ID, id, name)
		if err != nil {
			return err
		}
		if len(was) == 0 {
			return store.ErrNotFound
		}
		return attributes.DropAlias(ctx, tx, k.Attribute, name)
	})
}
