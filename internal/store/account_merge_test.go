// An external test, since merging accounts is package taxonomy's, which imports this one.
package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

const firstID, secondID = "1234 5678", "AE-20417"

var (
	person = authz.Principal{UserID: 1, Perms: authz.View | authz.Edit | authz.ManageSettings, AllCollections: true}
	claude = authz.Principal{UserID: 1, Perms: person.Perms, AllCollections: true, ViaClaude: true}
)

type merging struct {
	t      *testing.T
	d      *db.DB
	docs   *store.Store
	values *taxonomy.Service
}

// accounts has document 1 on the account of firstID and document 2 on that of secondID.
func accounts(t *testing.T) merging {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	sha := strings.Repeat("0", 64)
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name) VALUES (1, 'Home')`,
		`UPDATE attributes SET enabled = 1 WHERE key = 'account'`,
		`INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at) VALUES
			(1, 1, 1, 'Power', '` + sha + `', 'upload', 1, 1), (2, 1, 1, 'Water', '` + sha + `', 'upload', 1, 1)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	m := merging{t, d, store.New(d), &taxonomy.Service{DB: d, Reindex: store.Reindex}}
	m.file(1, firstID)
	m.file(2, secondID)
	return m
}

func typed(id string) api.PatchRequest {
	return api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &id}}}
}

func (m merging) file(doc int64, id string) {
	m.t.Helper()
	if _, err := m.docs.Edit(context.Background(), person, doc, typed(id)); err != nil {
		m.t.Fatal(err)
	}
}

// on is the account of document 1 and the ID it was given.
func (m merging) on() (account int64, printed string) {
	m.t.Helper()
	if err := m.d.R.QueryRow(`SELECT value_id, printed FROM document_values WHERE document_id = 1`).Scan(&account, &printed); err != nil {
		m.t.Fatal(err)
	}
	return account, printed
}

func (m merging) account(id string) (value int64) {
	m.t.Helper()
	if err := m.d.R.QueryRow(`SELECT value_id FROM attribute_ids WHERE shown = ?`, id).Scan(&value); err != nil {
		m.t.Fatal(err)
	}
	return value
}

// entry is the newest history entry of document 1.
func (m merging) entry() (id int64) {
	m.t.Helper()
	if err := m.d.R.QueryRow(`SELECT MAX(id) FROM history WHERE document_id = 1`).Scan(&id); err != nil {
		m.t.Fatal(err)
	}
	return id
}

// merge merges the account of from into that of into and returns the change.
func (m merging) merge(from, into string) string {
	m.t.Helper()
	ctx := context.Background()
	if err := m.values.Merge(ctx, person, "account", m.account(from), m.account(into)); err != nil {
		m.t.Fatal(err)
	}
	changes, err := m.values.Changes(ctx, person, false, 1)
	if err != nil || len(changes) != 1 {
		m.t.Fatal(changes, err)
	}
	return changes[0].Batch
}

const why = "That ID now belongs to another account. Undo the merge in Activity instead."

func wantRefused(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, store.ErrInvalid) || !strings.Contains(err.Error(), why) {
		t.Errorf("error = %v, want one saying %q", err, why)
	}
}

func TestADocumentCannotBeUndoneOffTheAccountItsOwnWasMergedInto(t *testing.T) {
	ctx := context.Background()
	for name, edit := range map[string]bool{"the merge's entry": false, "an older change": true} {
		t.Run(name, func(t *testing.T) {
			m := accounts(t)
			was := m.account(firstID)
			if edit {
				m.file(1, secondID)
			}
			older := m.entry()
			batch := m.merge(firstID, secondID)
			hid := m.entry()
			if edit && hid != older {
				t.Fatal("the merge wrote an entry on a document it did not touch")
			}
			account, printed := m.on()

			_, err := m.docs.Undo(ctx, person, hid)
			wantRefused(t, err)
			_, _, err = m.docs.UndoAsOne(ctx, claude, hid)
			wantRefused(t, err)
			if a, p := m.on(); a != account || p != printed {
				t.Errorf("the document moved to %d %q", a, p)
			}

			// The merge itself is still undone in Activity.
			if _, err := m.values.Undo(ctx, person, batch); err != nil {
				t.Fatal(err)
			}
			if !edit {
				if a, p := m.on(); a != was || p != firstID {
					t.Errorf("after undoing the merge: %d %q", a, p)
				}
			}
		})
	}
}

func TestAnUndoThatLeadsElsewhereStillWorksAfterAMerge(t *testing.T) {
	ctx := context.Background()
	m := accounts(t)
	m.merge(firstID, secondID)
	// Taken off the account it was merged into, which needs no document printing
	// it there, the ID leads to one of its own.
	m.file(1, "ZZ-30303")
	kept := m.account(secondID)
	if err := m.values.RemoveID(ctx, person, "account", kept, firstID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.docs.Undo(ctx, person, m.entry()); err != nil {
		t.Fatal(err)
	}
	if a, p := m.on(); p != firstID || a == kept || a != m.account(firstID) {
		t.Errorf("document on %d %q", a, p)
	}
}

func TestClaudesUndoOfSeveralSaysADocumentStaysOnTheMergedAccount(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		change     func(m merging) string // returns the batch to undo
		from, into string
	}{
		"its own change": {func(m merging) string {
			_, batch, err := m.docs.EditAsOne(ctx, claude, 1, typed(secondID))
			if err != nil {
				m.t.Fatal(err)
			}
			return batch
		}, firstID, secondID},
		"a redo": {func(m merging) string {
			m.file(1, secondID)
			_, batch, err := m.docs.UndoAsOne(ctx, claude, m.entry())
			if err != nil {
				m.t.Fatal(err)
			}
			return batch
		}, secondID, firstID},
	} {
		t.Run(name, func(t *testing.T) {
			m := accounts(t)
			batch := c.change(m)
			m.merge(c.from, c.into)
			account, printed := m.on()
			got, skipped, err := m.docs.UndoBatchSkips(ctx, claude, batch)
			if err != nil {
				t.Fatal(err)
			}
			if got.Count != 0 || len(skipped) != 1 || skipped[0].Why != why {
				t.Errorf("restored %d, left %+v", got.Count, skipped)
			}
			if a, p := m.on(); a != account || p != printed {
				t.Errorf("the document moved to %d %q", a, p)
			}
		})
	}
}

func TestTheHistoryOfAnAccountMergeSaysSo(t *testing.T) {
	m := accounts(t)
	m.merge(firstID, secondID)
	d, err := m.docs.Get(context.Background(), person, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.History[0].What; !strings.Contains(got, "Account was merged with another") {
		t.Errorf("history reads %q", got)
	}
}

func TestAnEditMadeWhileTwoAccountsWereMergedIsUndoneOnceTheMergeIs(t *testing.T) {
	ctx := context.Background()
	m := accounts(t)
	was := m.account(firstID)
	batch := m.merge(firstID, secondID)
	added := api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {IDs: []string{firstID, "ZZ-30303"}}}}
	if _, err := m.docs.Edit(ctx, person, 1, added); err != nil {
		t.Fatal(err)
	}
	edit := m.entry()
	if _, err := m.values.Undo(ctx, person, batch); err != nil {
		t.Fatal(err)
	}
	if _, err := m.docs.Undo(ctx, person, edit); err != nil {
		t.Fatal(err)
	}
	if a, p := m.on(); a != was || p != firstID {
		t.Errorf("document on %d %q, want %d %q", a, p, was, firstID)
	}
}

func TestUndoingAnAnswerKeepsAnIDTypedInSettingsInPlaceOfItsOwn(t *testing.T) {
	ctx := context.Background()
	m := accounts(t)
	const typedSince = "2222 2222"
	account, made := m.account(firstID), m.entry()
	if err := m.values.AddID(ctx, person, "account", account, typedSince); err != nil {
		t.Fatal(err)
	}
	m.file(1, secondID)
	moved := m.entry()
	if err := m.values.RemoveID(ctx, person, "account", account, firstID); err != nil {
		t.Fatal(err)
	}
	for _, hid := range []int64{moved, made} {
		if _, err := m.docs.Undo(ctx, person, hid); err != nil {
			t.Fatal(err)
		}
	}
	if got := m.account(typedSince); got != account {
		t.Errorf("the ID typed in Settings is on account %d, was on %d", got, account)
	}
}
