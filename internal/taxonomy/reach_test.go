package taxonomy_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestARenameTakesNoOtherNameFromAHiddenValue(t *testing.T) {
	s, _ := setup(t)
	if err := s.AddName(ctx, admin, taxonomy.Tag, 1, "invoices"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PreviewRename(ctx, limited, taxonomy.Tag, 2, "Invoices"); !errors.Is(err, taxonomy.ErrNameUnusable) {
		t.Errorf("preview: %v", err)
	}
	if _, _, err := s.Rename(ctx, limited, taxonomy.Tag, 2, "Invoices"); !errors.Is(err, taxonomy.ErrNameUnusable) {
		t.Errorf("rename: %v", err)
	}
	wantAlso(t, s, taxonomy.Tag, map[string][]string{"bills": {"invoices"}})
}

func TestARenameOrMergeLeavesAHiddenValueItsOtherName(t *testing.T) {
	for name, change := range map[string]func(*taxonomy.Service) error{
		"rename": func(s *taxonomy.Service) error {
			_, _, err := s.Rename(ctx, limited, taxonomy.Tag, 3, "receipts")
			return err
		},
		"merge from": func(s *taxonomy.Service) error { return s.Merge(ctx, limited, taxonomy.Tag, 3, 2) },
		"merge into": func(s *taxonomy.Service) error { return s.Merge(ctx, limited, taxonomy.Tag, 2, 3) },
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			if err := s.AddName(ctx, admin, taxonomy.Tag, 1, "invoices"); err != nil {
				t.Fatal(err)
			}
			// The limited one typed it, which made a value of their own.
			run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'invoices');
				INSERT INTO document_tags VALUES (1, 3)`)
			if err := change(s); err != nil {
				t.Fatal(err)
			}
			var id int64
			if err := d.R.QueryRow(`SELECT value_id FROM attribute_aliases WHERE name = 'invoices'`).Scan(&id); err != nil || id != 1 {
				t.Errorf("invoices is another name of %d (%v), want 1", id, err)
			}
		})
	}
}

func TestADocumentWithNoPrintedIDIsGivenNoneByARemovalOrItsUndo(t *testing.T) {
	for name, gone := range map[string]func(*testing.T, *taxonomy.Service) string{
		"merge":  func(t *testing.T, s *taxonomy.Service) string { return merge(t, s, "account", 2, 1) },
		"delete": func(t *testing.T, s *taxonomy.Service) string { return remove(t, s, "account", 2) },
	} {
		t.Run(name, func(t *testing.T) {
			s, d := accountsSetup(t)
			run(t, d, `UPDATE document_values SET printed = '' WHERE document_id = 2`)
			before := held(t, d)
			batch := gone(t, s)
			var recorded string
			if err := d.R.QueryRow(`SELECT old || COALESCE(new, '') FROM history WHERE batch = ?`, batch).Scan(&recorded); err != nil ||
				strings.Contains(recorded, "8841") {
				t.Errorf("history %s %v", recorded, err)
			}
			counted(t, undo(t, s, admin, batch), 1, 0, 0)
			if got := held(t, d); got != before {
				t.Errorf("got  %s\nwant %s", got, before)
			}
		})
	}
}

// letter files a new document under the account, printing the ID, as reading one
// that arrives does. An account of 0 makes a new one for the ID.
func letter(t *testing.T, d *db.DB, account int64, printed string) {
	t.Helper()
	if account == 0 {
		account = 9
		run(t, d, fmt.Sprintf(`INSERT INTO attribute_values (id, attribute_id, name) SELECT 9, id, '%[1]s' FROM attributes WHERE key = 'account';
			INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) SELECT id, '%[2]s', 9, '%[1]s' FROM attributes WHERE key = 'account'`,
			printed, idmatch.Norm(printed)))
	}
	run(t, d, fmt.Sprintf(`INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at)
			SELECT 5, collection_id, owner_id, 'New', sha256, source, 1, 1 FROM documents WHERE id = 1;
		INSERT INTO document_values (document_id, attribute_id, value_id, one, printed)
			SELECT 5, id, %d, 1, '%s' FROM attributes WHERE key = 'account'`, account, printed))
}

func TestUndoingAnAccountDeleteKeepsItsTypedName(t *testing.T) {
	for typed, want := range map[string]string{"": "Savings", "Joint account": "Joint account"} {
		s, d := accountsSetup(t)
		rename(t, s, "account", 2, "Savings")
		gone := remove(t, s, "account", 2)
		letter(t, d, 0, "8841 2207")
		if typed != "" {
			rename(t, s, "account", 9, typed)
		}
		undo(t, s, admin, gone)
		if got := held(t, d); !strings.HasSuffix(got, "| 9:"+want) || !strings.Contains(got, "2:9:8841 2207") {
			t.Errorf("want %q: %s", want, got)
		}
	}
}

func TestUndoingAnAccountMergeTakesLaterDocumentsBackWithTheirID(t *testing.T) {
	// The kept account's own ID stays on it, and so does what prints it.
	for printed, account := range map[string]int{"9999-9999": 2, "1234 5678": 1} {
		s, d := accountsSetup(t)
		var reindexed []int64
		batch := merge(t, s, "account", 2, 1)
		letter(t, d, 1, printed)
		s.Reindex = func(_ context.Context, _ *sql.Tx, ids []int64) error { reindexed = ids; return nil }
		counted(t, undo(t, s, admin, batch), 1, 0, 0)
		if got := held(t, d); !strings.Contains(got, fmt.Sprintf("5:%d:%s", account, printed)) {
			t.Errorf("%s: %s", printed, got)
		}
		if slices.Contains(reindexed, 5) != (account == 2) {
			t.Errorf("%s: reindexed %v", printed, reindexed)
		}
	}
}

func TestAnIDADocumentPrintsStaysOnItsAccount(t *testing.T) {
	for p, told := range map[*authz.Principal]bool{&admin: false, &trashManager: true} {
		s, d := accountsSetup(t)
		// The account is also on a live document, so it is in both readers' reach.
		run(t, d, `UPDATE documents SET trashed_at = 5 WHERE id = 1;
			UPDATE document_values SET value_id = 1, printed = 'AE-20417' WHERE document_id = 4`)
		before := held(t, d)
		var used *taxonomy.IDInUseError
		if err := s.RemoveID(ctx, *p, "account", 1, "12345678"); !errors.As(err, &used) ||
			strings.Contains(used.Text(), "ocument") != told {
			t.Errorf("user %d: %v", p.UserID, err)
		}
		if got := held(t, d); got != before {
			t.Errorf("got %s", got)
		}
	}
}

// trashManager is admin who may also see the Trash.
var trashManager = authz.Principal{UserID: 2, Perms: admin.Perms | authz.Trash, AllCollections: true}

func TestChangesNameNoAccountOfOnlyTrashedDocumentsToThoseWithoutTheTrash(t *testing.T) {
	s, d := accountsSetup(t)
	run(t, d, `UPDATE documents SET trashed_at = 5 WHERE id = 4`)
	names := func(c taxonomy.Change) [2]string { return [2]string{c.OldName, c.NewName} }
	list := func(p authz.Principal, want ...[2]string) {
		t.Helper()
		for _, read := range []func() ([]taxonomy.Change, error){
			func() ([]taxonomy.Change, error) { return s.Changes(ctx, p, false, 0) },
			func() ([]taxonomy.Change, error) { return s.PeopleChanges(ctx, p, 0) },
		} {
			changes, err := read()
			got := [][2]string{}
			for _, c := range changes {
				got = append(got, names(c))
			}
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("user %d is told %q %v, want %q", p.UserID, got, err, want)
			}
		}
	}
	as := func(p authz.Principal, id int64, name string) string {
		t.Helper()
		if _, _, err := s.Rename(ctx, p, "account", id, name); err != nil {
			t.Fatal(err)
		}
		return last(t, s)
	}

	first := as(trashManager, 3, "Roof")
	as(trashManager, 3, "Shed")
	list(admin, [2]string{}, [2]string{})
	list(trashManager, [2]string{"Roof", "Shed"}, [2]string{"5555 5555", "Roof"})
	var later *taxonomy.LaterChangeError
	if _, err := s.Undo(ctx, admin, first); !errors.As(err, &later) || names(later.Later) != [2]string{} {
		t.Errorf("the later change: %v %+v", err, later)
	}
	undo(t, s, trashManager, last(t, s))

	// An account the reader knows is still named beside one that is gone.
	if err := s.Merge(ctx, trashManager, "account", 3, 1); err != nil {
		t.Fatal(err)
	}
	changes, err := s.Changes(ctx, admin, false, 1)
	if err != nil || names(changes[0]) != [2]string{"", "1234 5678"} {
		t.Errorf("the merge: %+v %v", changes, err)
	}
}

func TestValuesTellNoOtherNameOfATrashedDocumentToThoseWithoutTheTrash(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'Umbrella');
		INSERT INTO document_tags VALUES (3, 3)`)
	merge(t, s, taxonomy.Tag, 3, 1)
	for p, want := range map[*authz.Principal][]string{&trashManager: {"Umbrella"}, &admin: nil} {
		got, err := s.Values(ctx, *p, taxonomy.Tag, "bills", 0)
		if err != nil || len(got) != 1 || !slices.Equal(got[0].Also, want) {
			t.Errorf("%+v %v, want also %v", got, err, want)
		}
		list, err := s.List(ctx, *p, taxonomy.Tag)
		if err != nil || !slices.Equal(list[0].Also, want) {
			t.Errorf("listed %+v %v, want also %v", list, err, want)
		}
	}
}

// onAccounts is every way of asking about or changing account 2, which holds
// "8841 2207" and "9999 9999", on its own or with account 1.
var onAccounts = map[string]func(*taxonomy.Service, authz.Principal) error{
	"impact": func(s *taxonomy.Service, p authz.Principal) error {
		_, err := s.Impact(ctx, p, "account", 2)
		return err
	},
	"impact of several": func(s *taxonomy.Service, p authz.Principal) error {
		_, err := s.ImpactAll(ctx, p, "account", []int64{1, 2})
		return err
	},
	"preview of a delete": func(s *taxonomy.Service, p authz.Principal) error {
		_, err := s.Preview(ctx, p, "account", 2, 0)
		return err
	},
	"preview of a merge into it": func(s *taxonomy.Service, p authz.Principal) error {
		_, err := s.Preview(ctx, p, "account", 1, 2)
		return err
	},
	"preview of a rename": func(s *taxonomy.Service, p authz.Principal) error {
		_, _, err := s.PreviewRename(ctx, p, "account", 2, "Savings")
		return err
	},
	"rename": func(s *taxonomy.Service, p authz.Principal) error {
		_, _, err := s.Rename(ctx, p, "account", 2, "Savings")
		return err
	},
	"merge from it": func(s *taxonomy.Service, p authz.Principal) error { return s.Merge(ctx, p, "account", 2, 1) },
	"merge into it": func(s *taxonomy.Service, p authz.Principal) error { return s.Merge(ctx, p, "account", 1, 2) },
	"merge of several": func(s *taxonomy.Service, p authz.Principal) error {
		_, err := s.MergeAll(ctx, p, "account", []int64{3, 2}, 1)
		return err
	},
	"delete": func(s *taxonomy.Service, p authz.Principal) error { return s.Delete(ctx, p, "account", 2) },
	"delete of several": func(s *taxonomy.Service, p authz.Principal) error {
		_, err := s.DeleteAll(ctx, p, "account", []int64{1, 2})
		return err
	},
	"add an ID": func(s *taxonomy.Service, p authz.Principal) error {
		return s.AddID(ctx, p, "account", 2, "7777 7777")
	},
	"remove an ID": func(s *taxonomy.Service, p authz.Principal) error {
		return s.RemoveID(ctx, p, "account", 2, "9999 9999")
	},
}

func TestAnAccountOnlyTheTrashCarriesIsNotThereForSomebodyWhoCannotSeeIt(t *testing.T) {
	for name, call := range onAccounts {
		t.Run(name, func(t *testing.T) {
			s, d := accountsSetup(t)
			run(t, d, `UPDATE documents SET trashed_at = 5 WHERE id = 2`)
			before := held(t, d)
			if err := call(s, admin); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("got %v, want not found", err)
			}
			if got := held(t, d); got != before {
				t.Errorf("got  %s\nwant %s", got, before)
			}
		})
	}
}

func TestAnAccountInTheTrashOrOnNoDocumentIsStillInReach(t *testing.T) {
	for name, call := range onAccounts {
		t.Run(name, func(t *testing.T) {
			s, d := accountsSetup(t)
			run(t, d, `UPDATE documents SET trashed_at = 5 WHERE id = 2`)
			if err := call(s, trashManager); err != nil {
				t.Errorf("seeing the Trash: %v", err)
			}
			s, d = accountsSetup(t)
			run(t, d, `DELETE FROM document_values WHERE document_id = 2`)
			if err := call(s, admin); err != nil {
				t.Errorf("on no document: %v", err)
			}
		})
	}
}

func TestUndoingARenameOfAnAccountNowInTheTrashNeedsTheTrash(t *testing.T) {
	s, d := accountsSetup(t)
	batch := rename(t, s, "account", 2, "Savings")
	run(t, d, `UPDATE documents SET trashed_at = 5 WHERE id = 2`)
	before := held(t, d)
	if _, err := s.Undo(ctx, admin, batch); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v, want not found", err)
	}
	if got := held(t, d); got != before {
		t.Errorf("got  %s\nwant %s", got, before)
	}
	counted(t, undo(t, s, trashManager, batch), 1, 0, 0)
}
