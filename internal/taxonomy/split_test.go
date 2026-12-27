package taxonomy_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// printedSetup is accountsSetup where account 1's ID 1234 5678 is printed on a
// live document, set by hand, and on one in the Trash.
func printedSetup(t *testing.T) (*taxonomy.Service, *db.DB) {
	t.Helper()
	s, d := accountsSetup(t)
	run(t, d, `INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) SELECT 3, attribute_id, 1, 1, '12345678' FROM document_values WHERE document_id = 1;
		INSERT INTO document_by_hand (document_id, attribute_id) SELECT 1, attribute_id FROM document_values WHERE document_id = 1`)
	return s, d
}

const printedAtFirst = "1=1234 5678 1=AE-20417 2=8841 2207 2=9999 9999 3=5555 5555 | 1:1:1234-5678 2:2:8841 2207 3:1:12345678 4:3:5555 5555 | "

func TestRemovingAPrintedIDAsksFirstAndCountsWhatTheReaderMayKnow(t *testing.T) {
	for _, c := range []struct {
		p                  authz.Principal
		documents, inTrash int
	}{{admin, 1, 0}, {trashManager, 1, 1}} {
		s, d := printedSetup(t)
		var asked *taxonomy.PrintedIDError
		if err := s.RemoveID(ctx, c.p, "account", 1, "1234 5678"); !errors.As(err, &asked) {
			t.Fatalf("got %v", err)
		}
		if got := asked.Impact; got.Documents != c.documents || got.InTrash != c.inTrash || !slices.Equal(got.Samples, []string{"Power"}) {
			t.Errorf("user %d told %+v", c.p.UserID, got)
		}
		if got := held(t, d); got != printedAtFirst {
			t.Errorf("changed without a yes: %s", got)
		}
	}
}

func TestSplittingAPrintedIDMovesItsDocumentsToAnAccountOfItsOwn(t *testing.T) {
	s, d := printedSetup(t)
	var reindexed []int64
	s.Reindex = func(_ context.Context, _ *sql.Tx, ids []int64) error { reindexed = ids; return nil }
	if err := s.SplitID(ctx, admin, "account", 1, "1234-5678"); err != nil {
		t.Fatal(err)
	}
	// Trashed documents move too, and each keeps the ID as it prints it.
	want := "1=AE-20417 2=8841 2207 2=9999 9999 3=5555 5555 4=1234 5678 | 1:4:1234-5678 2:2:8841 2207 3:4:12345678 4:3:5555 5555 | "
	if got := held(t, d); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	slices.Sort(reindexed)
	if !slices.Equal(reindexed, []int64{1, 3}) {
		t.Errorf("reindexed %v", reindexed)
	}
	var names string
	var marked int
	if err := d.R.QueryRow(`SELECT (SELECT group_concat(name, ',') FROM (SELECT name FROM attribute_values WHERE id IN (1, 4) ORDER BY id)),
		(SELECT COUNT(*) FROM document_by_hand WHERE document_id = 1)`).Scan(&names, &marked); err != nil {
		t.Fatal(err)
	}
	if names != "AE-20417,1234 5678" || marked != 1 {
		t.Errorf("named %q, marks %d", names, marked)
	}

	merge(t, s, "account", 4, 1)
	want = "1=1234 5678 1=AE-20417 2=8841 2207 2=9999 9999 3=5555 5555 | 1:1:1234-5678 2:2:8841 2207 3:1:12345678 4:3:5555 5555 | "
	if got := held(t, d); got != want {
		t.Errorf("merged back: %s", got)
	}
}

func TestSplittingAnIDNoOneOutOfReachIsToldOf(t *testing.T) {
	s, d := accountsSetup(t)
	// Account 2 is only on somebody else's document in a collection the limited one cannot see.
	run(t, d, `UPDATE documents SET owner_id = 2 WHERE id = 2`)
	before := held(t, d)
	for _, err := range []error{
		s.RemoveID(ctx, limited, "account", 2, "8841 2207"),
		s.SplitID(ctx, limited, "account", 2, "8841 2207"),
	} {
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("got %v", err)
		}
	}
	if err := s.SplitID(ctx, homeGuy, "account", 1, "1234 5678"); !errors.Is(err, taxonomy.ErrForbidden) {
		t.Errorf("without settings: %v", err)
	}
	if err := s.SplitID(ctx, admin, "account", 3, "5555 5555"); !errors.Is(err, taxonomy.ErrLastID) {
		t.Errorf("the last ID: %v", err)
	}
	if got := held(t, d); got != before {
		t.Errorf("got %s", got)
	}
}

func TestAnEarlierMergeIsUndoneAfterOneOfItsIDsIsSplitOff(t *testing.T) {
	for name, c := range map[string]struct {
		printed, want string
	}{
		// The ID the merged account was named by: its new account is the one given back.
		"its name": {"8841 2207", "1=1234 5678 1=AE-20417 3=5555 5555 4=8841 2207 4=9999 9999 | 1:1:1234-5678 2:4:8841 2207 4:3:5555 5555 | "},
		// Another of its IDs stays where it went, with its document.
		"another of its": {"9999 9999", "1=1234 5678 1=AE-20417 2=8841 2207 3=5555 5555 4=9999 9999 | 1:1:1234-5678 2:4:9999 9999 4:3:5555 5555 | "},
	} {
		t.Run(name, func(t *testing.T) {
			s, d := accountsSetup(t)
			run(t, d, `UPDATE document_values SET printed = '`+c.printed+`' WHERE document_id = 2`)
			batch := merge(t, s, "account", 2, 1)
			if err := s.SplitID(ctx, admin, "account", 1, c.printed); err != nil {
				t.Fatal(err)
			}
			undo(t, s, admin, batch)
			got := held(t, d)
			if got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestUndoingAMergeLeavesNoEmptyAccountBehind(t *testing.T) {
	for _, c := range []struct{ name, given, want string }{
		{"nothing left of it", "", "2,3"},
		{"a person named it", "Household", "1,2,3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, d := accountsSetup(t)
			if c.given != "" {
				rename(t, s, "account", 1, c.given)
			}
			batch := merge(t, s, "account", 2, 1)
			// The kept account's own IDs leave it, its document with them.
			for _, id := range []string{"1234 5678", "AE-20417"} {
				if err := s.SplitID(ctx, admin, "account", 1, id); err != nil {
					t.Fatal(err)
				}
			}
			undo(t, s, admin, batch)
			var left string
			if err := d.R.QueryRow(`SELECT group_concat(id, ',') FROM (SELECT id FROM attribute_values WHERE id IN (1, 2, 3) ORDER BY id)`).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if left != c.want {
				t.Errorf("accounts %s, want %s", left, c.want)
			}
		})
	}
}

func TestASplitIsRecordedWithWhoDidItAndBlocksNoUndo(t *testing.T) {
	s, d := printedSetup(t)
	rename(t, s, "account", 1, "Household")
	other := "ZZ-30303"
	edit := change(t, d, 1, api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &other}}})
	revert(t, d, edit)
	again := "1234 5678"
	edit = change(t, d, 4, api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &again}}})
	if err := s.SplitID(ctx, admin, "account", 1, "1234 5678"); err != nil {
		t.Fatal(err)
	}
	newest := func(p authz.Principal) taxonomy.Change {
		t.Helper()
		got, err := s.PeopleChanges(ctx, p, 1)
		if err != nil || len(got) != 1 {
			t.Fatal(got, err)
		}
		return got[0]
	}
	c := newest(admin)
	if c.Action != taxonomy.ActionSplit || c.OldName != "Household" || c.NewName != "1234 5678" || c.Documents != 3 || c.UserID != admin.UserID || c.Undone {
		t.Errorf("recorded %+v", c)
	}
	if _, err := s.Undo(ctx, admin, c.Batch); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("undoing it: %v", err)
	}
	// It is stored as an undo is, and is no undo.
	if listed, err := s.ListedChanges(ctx, admin, false, 1); err != nil || len(listed) != 1 || listed[0].Action != taxonomy.ActionSplit {
		t.Errorf("listed %+v %v", listed, err)
	}
	partial := limited
	partial.UserID = 2
	if got, err := s.PeopleChanges(ctx, partial, 0); err != nil || len(got) != 0 {
		t.Errorf("somebody who does not see every collection is told %v, %v", got, err)
	}
	// The edit made before it is still undone.
	revert(t, d, edit)
	if got := held(t, d); !strings.Contains(got, " 4:3:5555 5555") {
		t.Errorf("after undoing the earlier edit: %s", got)
	}

	// Once only the Trash and a hidden document have the new account, somebody
	// who cannot see those is not told its ID.
	run(t, d, `UPDATE documents SET trashed_at = 1 WHERE id = 1; DELETE FROM document_values WHERE document_id = 4`)
	reader := admin
	reader.UserID = 2
	if c := newest(reader); c.NewName != "" {
		t.Errorf("named %q to a reader who may not see it", c.NewName)
	}
}
