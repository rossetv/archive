package taxonomy

// An account is a value of an attribute of the kind ID. It is found by its IDs,
// and what one is told of it comes from store.Accounts.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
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

// PrintedIDError asks for a yes before an ID that documents print is taken off
// their account. Impact is those the caller may be told of, none of which may be.
type PrintedIDError struct{ Impact Impact }

func (e *PrintedIDError) Error() string {
	return "documents print this ID; confirm to move them to an account of their own"
}

// printing is the documents on the account that print the ID, trashed ones too,
// and what p may be told of them.
func printing(ctx context.Context, tx *sql.Tx, p authz.Principal, k kindInfo, account int64, id string) ([]int64, Impact, error) {
	im := Impact{Samples: []string{}}
	seen, args := seenScope(p, "d")
	query := "SELECT d.id, d.title, d.filename, d.trashed_at IS NOT NULL, j.printed, " + seen + //nolint:gosec // the condition is fixed text
		" FROM document_values j JOIN documents d ON d.id = j.document_id WHERE j.attribute_id = ? AND j.value_id = ? ORDER BY d.updated_at DESC, d.id DESC"
	rows, err := tx.QueryContext(ctx, query, append(args, k.ID, account)...)
	if err != nil {
		return nil, im, err
	}
	defer func() { _ = rows.Close() }()
	var docs []int64
	for rows.Next() {
		var doc int64
		var title, filename, printed string
		var trashed, visible bool
		if err := rows.Scan(&doc, &title, &filename, &trashed, &printed, &visible); err != nil {
			return nil, im, err
		}
		if idmatch.Norm(printed) != idmatch.Norm(id) {
			continue
		}
		docs = append(docs, doc)
		switch {
		case !visible:
		case trashed:
			im.InTrash++
		default:
			im.Documents++
			if len(im.Samples) < impactSamples {
				im.Samples = append(im.Samples, cmp.Or(title, filename))
			}
		}
	}
	return docs, im, rows.Err()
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

// AddID puts an ID on an account, or marks one it has as typed by a person, whom
// no undo of a document's change overrules. One that another has is an IDTakenError.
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
		case err != nil:
			return err
		case owner != 0 && owner != id:
			taken, of = owner, k
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO attribute_ids (attribute_id, norm, value_id, shown, by_hand) VALUES (?, ?, ?, ?, 1)
			ON CONFLICT DO UPDATE SET by_hand = 1`, k.ID, idmatch.Norm(added), id, added)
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

// RemoveID takes an ID off an account. The last one is ErrLastID, and one that
// documents on the account print is a PrintedIDError, with nothing done.
func (s *Service) RemoveID(ctx context.Context, p authz.Principal, kind string, id int64, removed string) error {
	return s.removeID(ctx, p, kind, id, removed, false)
}

// SplitID is RemoveID after the yes: the documents that print the ID move to a
// new account that has it alone. Merging the two accounts takes it back.
func (s *Service) SplitID(ctx context.Context, p authz.Principal, kind string, id int64, removed string) error {
	return s.removeID(ctx, p, kind, id, removed, true)
}

func (s *Service) removeID(ctx context.Context, p authz.Principal, kind string, id int64, removed string, split bool) error {
	known := map[int64]store.Account{}
	if split {
		k, err := lookup(ctx, s.DB.R, kind)
		if err != nil {
			return err
		}
		if known, err = s.accounts(ctx, p, k); err != nil {
			return err
		}
	}
	return s.change(ctx, p, kind, id, kindInfo.account, func(tx *sql.Tx, k kindInfo) error {
		var shown string
		err := tx.QueryRowContext(ctx, `SELECT shown FROM attribute_ids WHERE attribute_id = ? AND norm = ? AND value_id = ?`, k.ID, idmatch.Norm(removed), id).Scan(&shown)
		// A paper is filed by the number at the end of an IBAN, which the account
		// is then listed with though it is not one of its IDs.
		listed := !errors.Is(err, sql.ErrNoRows)
		if !listed {
			shown, err = printedAs(ctx, tx, k, id, removed)
		}
		if err != nil {
			return err
		}
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM attribute_ids WHERE attribute_id = ? AND value_id = ?`, k.ID, id).Scan(&held); err != nil {
			return err
		}
		if listed && held < 2 {
			return ErrLastID
		}
		docs, im, err := printing(ctx, tx, p, k, id, removed)
		if err != nil {
			return err
		}
		if len(docs) > 0 && !split {
			return &PrintedIDError{im}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM attribute_ids WHERE attribute_id = ? AND norm = ?`, k.ID, idmatch.Norm(removed)); err != nil {
			return err
		}
		if err := keepNamed(ctx, tx, k, id); err != nil || len(docs) == 0 {
			return err
		}
		account, err := s.moveToOwn(ctx, tx, k, shown, docs)
		if err != nil {
			return err
		}
		left := known[id]
		left.IDs = slices.DeleteFunc(left.IDs, func(x string) bool { return idmatch.Norm(x) == idmatch.Norm(shown) })
		c := Change{Batch: store.NewBatch(), Kind: k.Key, Action: ActionSplit, OldName: cmp.Or(left.Own, firstID(left)), NewName: shown, Documents: len(docs)}
		if err := store.LogSplit(ctx, tx, p, k.Key, c.Batch, s.now().Unix(), docs); err != nil {
			return err
		}
		return s.record(ctx, tx, p, c, id, account, extra{Split: true})
	})
}

// printedAs is the ID as a document of the account prints it.
func printedAs(ctx context.Context, tx *sql.Tx, k kindInfo, account int64, id string) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT printed FROM document_values WHERE attribute_id = ? AND value_id = ?`, k.ID, account)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var printed string
		if err := rows.Scan(&printed); err != nil {
			return "", err
		}
		if idmatch.Norm(printed) == idmatch.Norm(id) {
			return printed, rows.Close()
		}
	}
	return "", cmp.Or(rows.Err(), store.ErrNotFound)
}

// moveToOwn makes the account of an ID that has just come off another, and moves
// the documents to it. It returns that account.
func (s *Service) moveToOwn(ctx context.Context, tx *sql.Tx, k kindInfo, id string, docs []int64) (int64, error) {
	// Upsert finds by name, and would give back the account the ID has just left.
	if err := freeName(ctx, tx, k, id, []idShown{}); err != nil {
		return 0, err
	}
	account, err := attributes.Upsert(ctx, tx, k.Attribute, id)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, ?, ?)`, k.ID, idmatch.Norm(id), account, id); err != nil {
		return 0, err
	}
	list, err := json.Marshal(docs)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE document_values SET value_id = ? WHERE attribute_id = ? AND document_id IN (SELECT value FROM json_each(?))`, account, k.ID, string(list)); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET updated_at = ? WHERE id IN (SELECT value FROM json_each(?))`, s.now().Unix(), string(list)); err != nil {
		return 0, err
	}
	return account, s.reindex(ctx, tx, docs)
}

// freeName renames the account that goes by name, so that another may: to the
// first of its IDs that is not leaving it, else to the name and its number.
func freeName(ctx context.Context, tx *sql.Tx, k kindInfo, name string, leaving []idShown) error {
	_, err := tx.ExecContext(ctx, `UPDATE attribute_values SET name = COALESCE(
		(SELECT shown FROM attribute_ids i WHERE i.attribute_id = attribute_values.attribute_id AND i.value_id = attribute_values.id
			AND i.norm NOT IN (SELECT value ->> 'norm' FROM json_each(?)) ORDER BY norm LIMIT 1), name || ' ' || id)
		WHERE attribute_id = ? AND name = ?`, jsonOf(leaving), k.ID, name)
	return err
}
