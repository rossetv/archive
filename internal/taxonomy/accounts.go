package taxonomy

// An account is a value of an attribute of the kind ID. It is found by its IDs,
// and what one is told of it comes from store.Accounts.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
)

// LastIDText is what a person is told of ErrLastID.
const LastIDText = "An account needs an ID. Delete the account instead."

// ErrLastID refuses taking an account's only ID off it.
var ErrLastID = errors.New("the last ID of an account")

// IDTakenError refuses an ID that another account has. Account is that account,
// empty where the caller may not see it.
type IDTakenError struct{ Account string }

func (e *IDTakenError) Error() string { return "another account has this ID" }

// Text is what a person is told.
func (e *IDTakenError) Text() string {
	return cmp.Or(e.Account, "Another one") + " already has this ID"
}

// IDInUseError refuses taking off an account an ID that a document on it prints.
// Seen says that the caller sees such a document.
type IDInUseError struct{ Seen bool }

func (e *IDInUseError) Error() string { return "a document of the account prints this ID" }

// Text is what a person is told.
func (e *IDInUseError) Text() string {
	if !e.Seen {
		return "This ID can't be removed."
	}
	return "Documents with this ID are on this account, so move them to another account first."
}

// printedOn is an IDInUseError where a document on the account prints the ID.
func printedOn(ctx context.Context, tx *sql.Tx, p authz.Principal, k kindInfo, account int64, id string) error {
	seen, args := seenScope(p, "d")
	query := "SELECT j.printed, " + seen + " FROM document_values j JOIN documents d ON d.id = j.document_id WHERE j.attribute_id = ? AND j.value_id = ?" //nolint:gosec // the condition is fixed text
	rows, err := tx.QueryContext(ctx, query, append(args, k.ID, account)...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var used *IDInUseError
	for rows.Next() {
		var printed string
		var visible bool
		if err := rows.Scan(&printed, &visible); err != nil {
			return err
		}
		if idmatch.Norm(printed) != idmatch.Norm(id) {
			continue
		}
		if used == nil {
			used = &IDInUseError{}
		}
		used.Seen = used.Seen || visible
	}
	if err := rows.Err(); err != nil || used == nil {
		return err
	}
	return used
}

// accounts are the accounts p knows of, by id; nil for a kind that has names.
func (s *Service) accounts(ctx context.Context, p authz.Principal, k kindInfo) (map[int64]store.Account, error) {
	if !k.account() {
		return nil, nil
	}
	all, err := store.New(s.DB).Accounts(ctx, p, k.Attribute)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]store.Account, len(all))
	for _, a := range all {
		out[a.ID] = a
	}
	return out, nil
}

func firstID(a store.Account) string {
	if len(a.IDs) == 0 {
		return ""
	}
	return a.IDs[0]
}

// shown is how the value is named to p.
func (s *Service) shown(ctx context.Context, q rowQuerier, k kindInfo, known map[int64]store.Account, id int64) (string, error) {
	name, err := valueName(ctx, q, k, id)
	if err != nil || !k.account() {
		return name, err
	}
	a := known[id]
	return a.Written(firstID(a)), nil
}

// called is how the change journal names a value: an account by what somebody
// typed, else an ID p knows of it, so that no sender and no unseen ID is kept.
func called(k kindInfo, known map[int64]store.Account, id int64, name string) string {
	if !k.account() {
		return name
	}
	a := known[id]
	return cmp.Or(a.Own, firstID(a))
}

// idOwner is the account that has the ID, 0 for none.
func idOwner(ctx context.Context, tx rowQuerier, k kindInfo, id string) (int64, error) {
	var value int64
	err := tx.QueryRowContext(ctx, `SELECT value_id FROM attribute_ids WHERE attribute_id = ? AND norm = ?`, k.ID, idmatch.Norm(id)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return value, err
}

// keepNamed gives the account another of its IDs as its name when the one it was
// named by is no longer its own.
func keepNamed(ctx context.Context, tx *sql.Tx, k kindInfo, value int64) error {
	name, err := valueName(ctx, tx, k, value)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	owner, err := idOwner(ctx, tx, k, name)
	if err != nil || owner == value {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE OR IGNORE attribute_values SET name = COALESCE(
		(SELECT shown FROM attribute_ids WHERE attribute_id = ?1 AND value_id = ?2 ORDER BY norm LIMIT 1), name) WHERE id = ?2`, k.ID, value)
	return err
}

// change runs one change to a value of the kind that needs the kind to be
// wanted, refusing a value out of p's reach.
func (s *Service) change(ctx context.Context, p authz.Principal, kind string, id int64, wanted func(kindInfo) bool, write func(*sql.Tx, kindInfo) error) error {
	k, err := lookup(ctx, s.DB.R, kind)
	if err != nil {
		return err
	}
	if !wanted(k) {
		return ErrBadKind
	}
	if !p.Admin() {
		return ErrForbidden
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := valueName(ctx, tx, k, id); err != nil {
			return err
		}
		if err := checkReach(ctx, tx, p, k, id); err != nil {
			return err
		}
		return write(tx, k)
	})
}

// AddID puts an ID on an account. One the account has changes nothing; one that
// another has is an IDTakenError.
func (s *Service) AddID(ctx context.Context, p authz.Principal, kind string, id int64, added string) error {
	added, err := cleanName(added)
	if err != nil || idmatch.Norm(added) == "" {
		return ErrBadName
	}
	var taken int64
	var of kindInfo
	err = s.change(ctx, p, kind, id, kindInfo.account, func(tx *sql.Tx, k kindInfo) error {
		owner, err := idOwner(ctx, tx, k, added)
		switch {
		case err != nil || owner == id:
			return err
		case owner != 0:
			taken, of = owner, k
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, ?, ?)`,
			k.ID, idmatch.Norm(added), id, added)
		return err
	})
	if err != nil || taken == 0 {
		return err
	}
	known, err := s.accounts(ctx, p, of)
	if err != nil {
		return err
	}
	a, ok := known[taken]
	if !ok || a.Hidden && !seesEverything(p) {
		return &IDTakenError{}
	}
	return &IDTakenError{a.Written(firstID(a))}
}

// RemoveID takes an ID off an account. The last one is ErrLastID, and one that a
// document on the account prints is an IDInUseError.
func (s *Service) RemoveID(ctx context.Context, p authz.Principal, kind string, id int64, removed string) error {
	return s.change(ctx, p, kind, id, kindInfo.account, func(tx *sql.Tx, k kindInfo) error {
		owner, err := idOwner(ctx, tx, k, removed)
		if err != nil {
			return err
		}
		if owner != id {
			return store.ErrNotFound
		}
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM attribute_ids WHERE attribute_id = ? AND value_id = ?`, k.ID, id).Scan(&held); err != nil {
			return err
		}
		if held < 2 {
			return ErrLastID
		}
		if err := printedOn(ctx, tx, p, k, id, removed); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM attribute_ids WHERE attribute_id = ? AND norm = ?`, k.ID, idmatch.Norm(removed)); err != nil {
			return err
		}
		return keepNamed(ctx, tx, k, id)
	})
}
