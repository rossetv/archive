package taxonomy_test

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// limited manages Settings but sees only Home and its own documents, so not
// document 4.
var limited = authz.Principal{UserID: 1, Perms: authz.View | authz.ManageSettings, Collections: []int64{1}}

func upsert(t *testing.T, d *db.DB, kind, name string) int64 {
	t.Helper()
	var id int64
	if err := d.Write(ctx, func(tx *sql.Tx) (err error) {
		id, err = taxonomy.Upsert(ctx, tx, kind, name)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// also lists each value of the kind with its other names.
func also(t *testing.T, s *taxonomy.Service, kind string) map[string][]string {
	t.Helper()
	list, err := s.List(ctx, admin, kind)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, v := range list {
		if len(v.Also) > 0 {
			out[v.Name] = v.Also
		}
	}
	return out
}

func wantAlso(t *testing.T, s *taxonomy.Service, kind string, want map[string][]string) {
	t.Helper()
	if got := also(t, s, kind); !reflect.DeepEqual(got, want) {
		t.Errorf("also written as %v, want %v", got, want)
	}
}

func TestAMergedOrRenamedNameLeadsToTheValueKept(t *testing.T) {
	for _, k := range slices.Concat(listKinds, addedKinds[:2]) {
		t.Run(k.kind, func(t *testing.T) {
			s, d := setupList(t, k, "Bob", "Cat", "Dan")
			give(t, d, k, 1, 1)
			give(t, d, k, 2, 2)
			toCat := merge(t, s, k.kind, 1, 2)
			toDan := merge(t, s, k.kind, 2, 3)
			wantAlso(t, s, k.kind, map[string][]string{"Dan": {"Bob", "Cat"}})
			if got := upsert(t, d, k.kind, "bob"); got != 3 {
				t.Errorf("a merged name gave value %d", got)
			}
			// Each undo takes back only what its own change added or moved.
			undo(t, s, admin, toDan)
			wantAlso(t, s, k.kind, map[string][]string{"Cat": {"Bob"}})
			undo(t, s, admin, toCat)
			wantAlso(t, s, k.kind, map[string][]string{})

			renamed := rename(t, s, k.kind, 1, "Rob")
			wantAlso(t, s, k.kind, map[string][]string{"Rob": {"Bob"}})
			if got := upsert(t, d, k.kind, "Bob"); got != 1 {
				t.Errorf("an earlier name gave value %d", got)
			}
			back := rename(t, s, k.kind, 1, "Bob")
			wantAlso(t, s, k.kind, map[string][]string{"Bob": {"Rob"}})
			undo(t, s, admin, back)
			wantAlso(t, s, k.kind, map[string][]string{"Rob": {"Bob"}})
			undo(t, s, admin, renamed)
			wantAlso(t, s, k.kind, map[string][]string{})

			// A delete forgets them, its undo gives them back.
			merge(t, s, k.kind, 2, 3)
			gone := remove(t, s, k.kind, 3)
			if got := upsert(t, d, k.kind, "Eve"); got == 3 {
				t.Fatal("a new name gave the deleted value")
			}
			undo(t, s, admin, gone)
			wantAlso(t, s, k.kind, map[string][]string{"Dan": {"Cat"}})
			forget(t, s, k.kind, 3, "cat")
			wantAlso(t, s, k.kind, map[string][]string{})
			if err := s.RemoveName(ctx, admin, k.kind, 3, "Cat"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("removing it twice: %v", err)
			}
		})
	}
}

func TestAnOtherNameOfAValueThatIsGoneIsGivenToNoOther(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'paid')`)
	merge(t, s, taxonomy.Tag, 1, 2)
	renamed := rename(t, s, taxonomy.Tag, 3, "bills")
	remove(t, s, taxonomy.Tag, 2)
	upsert(t, d, taxonomy.Tag, "new")
	undo(t, s, admin, renamed)
	var left int
	if err := d.R.QueryRow(`SELECT COUNT(*) FROM attribute_aliases`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d other names left (%v)", left, err)
	}
}

func TestOtherNamesAreAddedOnlyWhereTheyRewriteNothingUnseen(t *testing.T) {
	s, _ := setup(t)
	var takenName *taxonomy.NameTakenError
	if err := s.AddName(ctx, admin, taxonomy.Tag, 2, "BILLS"); !errors.As(err, &takenName) {
		t.Errorf("another value's name: %v", err)
	}
	// The limited one cannot see a document that bills is on.
	if err := s.AddName(ctx, limited, taxonomy.Tag, 2, "bills"); !errors.Is(err, taxonomy.ErrNameUnusable) {
		t.Errorf("a hidden value's name: %v", err)
	}
	if err := s.AddName(ctx, admin, taxonomy.Tag, 1, "invoices"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddName(ctx, limited, taxonomy.Tag, 2, "Invoices"); !errors.Is(err, taxonomy.ErrNameUnusable) {
		t.Errorf("another name of a hidden value: %v", err)
	}
	if err := s.AddName(ctx, limited, taxonomy.Tag, 1, "receipts"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a hidden value: %v", err)
	}
	if err := s.AddName(ctx, limited, taxonomy.Tag, 2, "duty"); err != nil {
		t.Fatal(err)
	}
	wantAlso(t, s, taxonomy.Tag, map[string][]string{"bills": {"invoices"}, "tax": {"duty"}})
}

func TestValuesTellNoOtherNameOfAHiddenDocument(t *testing.T) {
	s, d := setup(t)
	run(t, d, `INSERT INTO tags (id, name) VALUES (3, 'Umbrella')`)
	merge(t, s, taxonomy.Tag, 3, 1)
	for p, want := range map[*authz.Principal][]string{&admin: {"Umbrella"}, &homeGuy: nil} {
		got, err := s.Values(ctx, *p, taxonomy.Tag, "bills", 0)
		if err != nil || len(got) != 1 || !slices.Equal(got[0].Also, want) {
			t.Errorf("%+v %v, want also %v", got, err, want)
		}
	}
}

func TestAnOlderChangeToOneNameGivesTheEarlierNameBack(t *testing.T) {
	k := addedKinds[1]
	s, d := setupList(t, k, "Bob", "Cat")
	give(t, d, k, 1, 1)
	older := change(t, d, 1, k.add("Cat"))
	merge(t, s, k.kind, 1, 2)
	revert(t, d, older)
	wantNames(t, d, k, 1, "Bob")
}

func TestADeletedAttributeTakesNoChangeAndAnOffOneDoes(t *testing.T) {
	k := addedKinds[0]
	s, d := setupList(t, k, "Bob", "Cat")
	batch := merge(t, s, k.kind, 1, 2)
	run(t, d, `UPDATE attributes SET enabled = 0 WHERE id = 100`)
	undo(t, s, admin, batch)
	batch = merge(t, s, k.kind, 1, 2)
	run(t, d, `UPDATE attributes SET deleted_at = 5 WHERE id = 100`)
	if _, err := s.List(ctx, admin, k.kind); !errors.Is(err, taxonomy.ErrBadKind) {
		t.Errorf("list: %v", err)
	}
	var deleted *taxonomy.DeletedError
	if _, err := s.Undo(ctx, admin, batch); !errors.As(err, &deleted) || deleted.Text() != "“team” is deleted. Bring it back in Activity first." {
		t.Errorf("undo: %v", err)
	}
	for _, kind := range []string{"note", "due", "nothing"} {
		if _, err := s.List(ctx, admin, kind); !errors.Is(err, taxonomy.ErrBadKind) {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

func TestListedChangesOfPeopleLeaveOutClaudes(t *testing.T) {
	s, _ := setup(t)
	rename(t, s, taxonomy.Sender, 1, "Acme One")
	claude := admin
	claude.ViaClaude = true
	if _, _, err := s.Rename(ctx, claude, taxonomy.Sender, 2, "Zed Two"); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListedChanges(ctx, admin, false, 0)
	if err != nil || len(got) != 1 || got[0].NewName != "Acme One" {
		t.Errorf("%+v %v", got, err)
	}
	if other, err := s.ListedChanges(ctx, authz.Principal{UserID: 2, Perms: admin.Perms}, false, 0); err != nil || len(other) != 0 {
		t.Errorf("another's: %+v %v", other, err)
	}
}

// accountsSetup has accounts 1 (IDs 1234 5678 and AE-20417, on document 1), 2
// (8841 2207 and 9999 9999, on document 2) and 3 (5555 5555, on document 4).
func accountsSetup(t *testing.T) (*taxonomy.Service, *db.DB) {
	t.Helper()
	s, d := setup(t)
	run(t, d, `UPDATE attributes SET enabled = 1 WHERE key = 'account'`)
	for id, ids := range [][]string{{"1234 5678", "AE-20417"}, {"8841 2207", "9999 9999"}, {"5555 5555"}} {
		run(t, d, fmt.Sprintf(`INSERT INTO attribute_values (id, attribute_id, name) SELECT %d, id, '%s' FROM attributes WHERE key = 'account'`, id+1, ids[0]))
		for _, shown := range ids {
			run(t, d, fmt.Sprintf(`INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) SELECT id, '%s', %d, '%s' FROM attributes WHERE key = 'account'`,
				idmatch.Norm(shown), id+1, shown))
		}
	}
	for _, l := range []struct {
		doc, account int
		printed      string
	}{{1, 1, "1234-5678"}, {2, 2, "8841 2207"}, {4, 3, "5555 5555"}} {
		run(t, d, fmt.Sprintf(`INSERT INTO document_values (document_id, attribute_id, value_id, one, printed)
			SELECT %d, id, %d, 1, '%s' FROM attributes WHERE key = 'account'`, l.doc, l.account, l.printed))
	}
	return s, d
}

// held lists every account's IDs and every document's account and printed ID.
func held(t *testing.T, d *db.DB) string {
	t.Helper()
	var s string
	if err := d.R.QueryRow(`SELECT COALESCE((SELECT group_concat(x, ' ') FROM (SELECT value_id || '=' || shown AS x FROM attribute_ids ORDER BY value_id, norm)), '') || ' | ' ||
		COALESCE((SELECT group_concat(x, ' ') FROM (SELECT document_id || ':' || value_id || ':' || printed AS x FROM document_values ORDER BY document_id)), '') || ' | ' ||
		COALESCE((SELECT group_concat(x, ' ') FROM (SELECT id || ':' || own_name AS x FROM attribute_values WHERE own_name <> '' ORDER BY id)), '')`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

const accountsAtFirst = "1=1234 5678 1=AE-20417 2=8841 2207 2=9999 9999 3=5555 5555 | 1:1:1234-5678 2:2:8841 2207 4:3:5555 5555 | 2:Joint account"

func TestMergingAndDeletingAccountsAndTheirUndo(t *testing.T) {
	s, d := accountsSetup(t)
	rename(t, s, "account", 2, "Joint account")
	if got := held(t, d); got != accountsAtFirst {
		t.Fatalf("after the rename: %s", got)
	}
	merged := merge(t, s, "account", 2, 1)
	if got, want := held(t, d), "1=1234 5678 1=8841 2207 1=9999 9999 1=AE-20417 3=5555 5555 | 1:1:1234-5678 2:1:8841 2207 4:3:5555 5555 | "; got != want {
		t.Errorf("after the merge: %s", got)
	}
	var old, now string
	if err := d.R.QueryRow(`SELECT old, new FROM history WHERE batch = ?`, merged).Scan(&old, &now); err != nil ||
		old != `{"id":2,"name":"8841 2207","printed":"8841 2207","by_list":true}` || now != `{"id":1,"name":"8841 2207","printed":"8841 2207"}` {
		t.Errorf("history %s -> %s %v", old, now, err)
	}
	undo(t, s, admin, merged)
	if got := held(t, d); got != accountsAtFirst {
		t.Errorf("after its undo: %s", got)
	}

	gone := remove(t, s, "account", 1)
	undo(t, s, admin, gone)
	if got := held(t, d); got != accountsAtFirst {
		t.Errorf("after undoing the delete: %s", got)
	}
}

func TestUndoingAnAccountMergeSparesADocumentReadOnAnotherIDSince(t *testing.T) {
	s, d := accountsSetup(t)
	batch := merge(t, s, "account", 2, 1)
	run(t, d, `UPDATE document_values SET printed = 'AE-20417' WHERE document_id = 2`)
	counted(t, undo(t, s, admin, batch), 0, 1, 0)
	if got := held(t, d); !strings.Contains(got, "2:1:AE-20417") {
		t.Errorf("got %s", got)
	}
}

func TestUndoingAnAccountRemovalGivesNoIDToAnotherNorBringsARemovedOneBack(t *testing.T) {
	for name, gone := range map[string]func(*testing.T, *taxonomy.Service) string{
		"merge": func(t *testing.T, s *taxonomy.Service) string {
			batch := merge(t, s, "account", 2, 1)
			if err := s.RemoveID(ctx, admin, "account", 1, "9999-9999"); err != nil {
				t.Fatal(err)
			}
			return batch
		},
		"delete": func(t *testing.T, s *taxonomy.Service) string { return remove(t, s, "account", 2) },
	} {
		t.Run(name, func(t *testing.T) {
			s, d := accountsSetup(t)
			batch := gone(t, s)
			if err := s.AddID(ctx, admin, "account", 3, "9999 9999"); err != nil {
				t.Fatal(err)
			}
			undo(t, s, admin, batch)
			want := "1=1234 5678 1=AE-20417 2=8841 2207 3=5555 5555 3=9999 9999 | 1:1:1234-5678 2:2:8841 2207 4:3:5555 5555 | "
			if got := held(t, d); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}

func TestAnAccountIsSeenOnlyThroughDocumentsTheReaderSees(t *testing.T) {
	s, d := accountsSetup(t)
	list, err := s.List(ctx, limited, "account")
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	// AE-20417 is printed on no document, so it is not the limited one's to see.
	if list[0].Name != "Acme · 1234 5678" || list[0].Of != "Acme" || len(list[0].IDs) != 1 {
		t.Errorf("first account %+v", list[0])
	}
	if got := fmt.Sprintf("%+v", list); strings.Contains(got, "Zed") || strings.Contains(got, "5555") || strings.Contains(got, "AE-20417") {
		t.Errorf("hidden told: %s", got)
	}
	values, err := s.Values(ctx, limited, "account", "8841", 0)
	if err != nil || len(values) != 1 || values[0].ID != 2 {
		t.Errorf("found %+v %v", values, err)
	}

	for p, want := range map[*authz.Principal]string{&limited: "Another one already has this ID", &admin: "Zed · 5555 5555 already has this ID"} {
		var taken *taxonomy.IDTakenError
		if err := s.AddID(ctx, *p, "account", 1, "5555-5555"); !errors.As(err, &taken) || taken.Text() != want {
			t.Errorf("taken: %v, want %q", err, want)
		}
	}
	// An account on a hidden document beside a seen one is not named either.
	run(t, d, `INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at) SELECT 5, 2, 2, 'x', sha256, source, 1, 1 FROM documents WHERE id = 4;
		INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) SELECT 5, attribute_id, 2, 1, '8841 2207' FROM document_values WHERE document_id = 2`)
	var taken *taxonomy.IDTakenError
	if err := s.AddID(ctx, limited, "account", 1, "8841 2207"); !errors.As(err, &taken) || taken.Account != "" {
		t.Errorf("shared with a hidden document: %v %+v", err, taken)
	}
	if list, err = s.List(ctx, limited, "account"); err != nil || len(list) != 1 {
		t.Errorf("listed %+v %v", list, err)
	}
	if err := s.AddID(ctx, limited, "account", 3, "1111 1111"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a hidden account: %v", err)
	}
}

func TestAnAccountKeepsAnIDAndANameAmongThem(t *testing.T) {
	s, d := accountsSetup(t)
	if err := s.RemoveID(ctx, admin, "account", 3, "5555 5555"); !errors.Is(err, taxonomy.ErrLastID) {
		t.Errorf("the last ID: %v", err)
	}
	if err := s.RemoveID(ctx, admin, "account", 1, "8841 2207"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another's ID: %v", err)
	}
	if err := s.AddID(ctx, admin, "account", 1, "ae 20417"); err != nil {
		t.Errorf("one it has: %v", err)
	}
	run(t, d, `UPDATE document_values SET printed = 'AE-20417' WHERE document_id = 1`)
	if err := s.RemoveID(ctx, admin, "account", 1, "12345678"); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := d.R.QueryRow(`SELECT name FROM attribute_values WHERE id = 1`).Scan(&name); err != nil || name != "AE-20417" {
		t.Errorf("named %q %v", name, err)
	}
	if err := s.AddID(ctx, admin, taxonomy.Tag, 1, "1"); !errors.Is(err, taxonomy.ErrBadKind) {
		t.Errorf("an ID on a tag: %v", err)
	}
	if err := s.AddName(ctx, admin, "account", 1, "x"); !errors.Is(err, taxonomy.ErrBadKind) {
		t.Errorf("a name on an account: %v", err)
	}
}

func TestRenamingAnAccountSetsItsOwnNameAndLeavesTheSenderOut(t *testing.T) {
	s, d := accountsSetup(t)
	var reindexed int
	s.Reindex = store.Reindex
	doc := func() api.DocumentResponse {
		got, err := store.New(d).Get(ctx, editor, 1)
		if err != nil {
			t.Fatal(err)
		}
		reindexed++
		return got
	}
	before := len(doc().History)
	first := rename(t, s, "account", 1, "House")
	changes, err := s.Changes(ctx, admin, false, 1)
	if err != nil || changes[0].OldName != "1234 5678" || changes[0].NewName != "House" {
		t.Errorf("%+v %v", changes, err)
	}
	second := rename(t, s, "account", 1, "")
	var blocked *taxonomy.LaterChangeError
	if _, err := s.Undo(ctx, admin, first); !errors.As(err, &blocked) || blocked.Later.Batch != second {
		t.Errorf("undo of the earlier: %v", err)
	}
	undo(t, s, admin, second)
	if list, err := s.List(ctx, admin, "account"); err != nil || list[0].Own != "House" {
		t.Errorf("the name typed before: %+v %v", list, err)
	}
	undo(t, s, admin, first)
	if list, err := s.List(ctx, admin, "account"); err != nil || list[0].Own != "" {
		t.Errorf("%+v %v", list, err)
	}
	if after := len(doc().History); after != before {
		t.Errorf("history grew from %d to %d", before, after)
	}
	pv, merges, err := s.PreviewRename(ctx, admin, "account", 1, "")
	if err != nil || merges || pv.From != "Acme · 1234 5678" {
		t.Errorf("%+v %v %v", pv, merges, err)
	}
}

func TestAnAccountIsFoundByItsIDHoweverThatIsSpaced(t *testing.T) {
	s, _ := accountsSetup(t)
	got, err := s.Values(ctx, admin, "account", "1234-56", 0)
	if err != nil || len(got) != 1 {
		t.Errorf("%+v %v", got, err)
	}
}

// A number at the end of an account's IBAN files a paper on it without being
// one of its IDs, and Settings lists it from the paper.
func TestAnIDOnlyADocumentPrintsCanBeSplitOff(t *testing.T) {
	s, d := accountsSetup(t)
	run(t, d, `UPDATE document_values SET printed = '00 99 88 77' WHERE document_id = 1`)
	var printed *taxonomy.PrintedIDError
	if err := s.RemoveID(ctx, admin, "account", 1, "00998877"); !errors.As(err, &printed) {
		t.Fatalf("removing it: %v", err)
	}
	if err := s.SplitID(ctx, admin, "account", 1, "00998877"); err != nil {
		t.Fatal(err)
	}
	if got := held(t, d); !strings.HasPrefix(got, "1=1234 5678 1=AE-20417 ") || !strings.Contains(got, "=00 99 88 77 ") || !strings.Contains(got, " 1:4:00 99 88 77") {
		t.Errorf("after the split: %s", got)
	}
}
