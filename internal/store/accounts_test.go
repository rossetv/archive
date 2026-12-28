package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
)

func typedID(id string) api.PatchRequest { return set("account", api.AttributeChange{ID: &id}) }

// file is do by somebody who sees every collection, so on any document.
func file(t *testing.T, s *Store, doc int64, r api.PatchRequest) {
	t.Helper()
	if _, err := s.Edit(context.Background(), filer, doc, r); err != nil {
		t.Fatalf("edit %+v: %v", r, err)
	}
}

// historyOf is the words of a document's history, newest first.
func historyOf(t *testing.T, s *Store, p authz.Principal, doc int64) []string {
	t.Helper()
	got, err := s.Get(context.Background(), p, doc)
	if err != nil {
		t.Fatal(err)
	}
	words := []string{}
	for _, h := range got.History {
		words = append(words, h.What)
	}
	return words
}

func TestTheHistoryOfATypedIDNamesThatIDAndNoOther(t *testing.T) {
	s := attrStore(t)
	// The account is made on a document alex cannot see, under its first ID.
	file(t, s, 6, set("account", api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}}))
	do(t, s, 1, typedID("ae20417"))
	words := strings.Join(historyOf(t, s, alex, 1), "\n")
	if !strings.Contains(words, "AE-20417") || strings.Contains(words, "5678") {
		t.Errorf("history reads:\n%s", words)
	}
	if raw := one[string](t, s, "SELECT new FROM history WHERE document_id = 1 AND field = 'account'"); strings.Contains(raw, "5678") {
		t.Errorf("history holds %s", raw)
	}
}

func TestChangingADocumentWithoutItsAccountsIDRecordsNone(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	// The account's own name is an ID of a document alex cannot see.
	file(t, s, 6, typedID("9988 7766"))
	account := accountValue(t, s, "9988 7766")
	run(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (3, ?, ?, 1, '')",
		attributeID(t, s, "account"), account)

	// The reader was shown no ID, so that is what their change says it saw.
	clearIt := set("account", api.AttributeChange{Clear: true})
	clearIt.Seen = &api.Seen{Attributes: map[string]string{"account": ""}}
	got, err := s.Edit(ctx, alex, 3, clearIt)
	if err != nil {
		t.Fatal(err)
	}
	if raw := one[string](t, s, "SELECT old FROM history WHERE document_id = 3 AND field = 'account'"); strings.Contains(raw, "9988") {
		t.Errorf("history holds %s", raw)
	}
	if words := strings.Join(historyOf(t, s, alex, 3), "\n"); strings.Contains(words, "9988") {
		t.Errorf("history reads:\n%s", words)
	}

	if _, err := s.Undo(ctx, alex, got.History[0].ID); err != nil {
		t.Fatal(err)
	}
	if back := one[string](t, s, "SELECT value_id || ':' || printed FROM document_values WHERE document_id = 3"); back != fmt.Sprintf("%d:", account) {
		t.Errorf("undo left %q, want the account with no ID", back)
	}
}

func TestWhoMayNotSeeTheTrashIsToldNothingOfAnAccountThere(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	// One account on a live and on a trashed document, another on a trashed one alone.
	file(t, s, 3, set("account", api.AttributeChange{IDs: []string{"AE-20417", "9988 7766"}}))
	file(t, s, 5, typedID("9988 7766"))
	file(t, s, 4, typedID("GX-55501"))
	run(t, s, "UPDATE attribute_values SET own_name = 'Globex flat' WHERE id = ?", accountValue(t, s, "GX-55501"))
	run(t, s, "UPDATE documents SET trashed_at = 1 WHERE id IN (4, 5)")

	a, _ := loadSet(t, s).ByKey("account")
	accounts, err := s.Accounts(ctx, filer, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].ID != accountValue(t, s, "AE-20417") || accounts[0].Count != 1 || accounts[0].Hidden {
		t.Errorf("accounts = %+v", accounts)
	}
	facets, err := s.Facets(ctx, filer, query.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal([]any{accounts, facets.Attributes})
	if err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{"9988", "GX-55501", "Globex flat"} {
		if strings.Contains(string(b), hidden) {
			t.Errorf("told of %q in %s", hidden, b)
		}
	}
}

func TestTypingAnAccountsOtherIDChangesWhatTheDocumentShows(t *testing.T) {
	s := attrStore(t)
	file(t, s, 6, set("account", api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}}))
	do(t, s, 1, typedID("1234 5678"))
	do(t, s, 1, typedID("AE-20417"))
	holds(t, s, 1, "account", "AE-20417")
	undo(t, s, entry(t, s, 1, "account"))
	holds(t, s, 1, "account", "1234 5678")
}

func TestAManagerWithoutTheTrashStillListsAccountsWithinReach(t *testing.T) {
	ctx := context.Background()
	s := attrStore(t)
	// One on a live and a trashed document of alex's collection, one on a
	// trashed document alone, one on another collection too, one on none.
	file(t, s, 1, set("account", api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}}))
	run(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (8, ?, ?, 1, 'AE-20417')",
		attributeID(t, s, "account"), accountValue(t, s, "AE-20417"))
	file(t, s, 5, typedID("GX-55501"))
	file(t, s, 2, typedID("5555 5555"))
	file(t, s, 6, typedID("5555 5555"))
	file(t, s, 3, typedID("9988 7766"))
	file(t, s, 3, set("account", api.AttributeChange{Clear: true}))
	run(t, s, "UPDATE documents SET trashed_at = 1 WHERE id = 5")
	a, _ := loadSet(t, s).ByKey("account")
	listed := func(p authz.Principal) map[int64]Account {
		t.Helper()
		all, err := s.Accounts(ctx, p, a)
		if err != nil {
			t.Fatal(err)
		}
		out := map[int64]Account{}
		for _, x := range all {
			out[x.ID] = x
		}
		return out
	}
	kept, trashed := accountValue(t, s, "1234 5678"), accountValue(t, s, "GX-55501")
	elsewhere, unused := accountValue(t, s, "5555 5555"), accountValue(t, s, "9988 7766")

	got := listed(authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Edit | authz.ManageSettings})
	want := map[int64]Account{
		kept:      {ID: kept, Of: "Acme Energy", IDs: []string{"1234 5678"}, Count: 1},
		elsewhere: {ID: elsewhere, Of: "Acme Energy", IDs: []string{"5555 5555"}, Count: 1, Hidden: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a manager of one collection lists %+v, want %+v", got, want)
	}

	all := listed(filer)
	if x := all[unused]; !reflect.DeepEqual(x.IDs, []string{"9988 7766"}) {
		t.Errorf("the account on no document = %+v", x)
	}
	if x, ok := all[trashed]; ok {
		t.Errorf("told of an account only in the Trash: %+v", x)
	}
}

// typedOver puts one account on the documents and types "Private clinic" over it.
func typedOver(t *testing.T, s *Store, docs ...int64) int64 {
	t.Helper()
	for _, doc := range docs {
		file(t, s, doc, typedID("1234 5678"))
	}
	id := accountValue(t, s, "1234 5678")
	run(t, s, "UPDATE attribute_values SET own_name = 'Private clinic' WHERE id = ?", id)
	for _, doc := range docs {
		file(t, s, doc, api.PatchRequest{Title: new("Letter")})
	}
	return id
}

func TestATypedNameIsNotToldWhereTheAccountIsAlsoOutOfReach(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		docs  []int64
		trash []int64
		p     authz.Principal
		told  bool
	}{
		{"also on another collection", []int64{1, 6}, nil, alex, false},
		{"who sees every collection", []int64{1, 6}, nil, filer, true},
		{"all within reach", []int64{1, 3}, nil, alex, true},
		{"the rest in their own Trash", []int64{1, 3}, []int64{3}, alex, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			id := typedOver(t, s, c.docs...)
			for _, doc := range c.trash {
				run(t, s, "UPDATE documents SET trashed_at = 1 WHERE id = ?", doc)
			}
			a, _ := loadSet(t, s).ByKey("account")
			accounts, err := s.Accounts(ctx, c.p, a)
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if c.told {
				want = "Private clinic"
			}
			if len(accounts) != 1 || accounts[0].ID != id || accounts[0].Own != want {
				t.Fatalf("accounts = %+v, want own name %q", accounts, want)
			}
			if !c.told && accounts[0].Name() != "Acme Energy" {
				t.Errorf("named %q, want the sender of the documents seen", accounts[0].Name())
			}
			got, err := s.Get(ctx, c.p, 1)
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "Private clinic") != c.told {
				t.Errorf("the document reads %s", b)
			}
			list, err := s.List(ctx, c.p, query.Filter{Q: "clinic"}, query.SortNewest, "", 50)
			if err != nil {
				t.Fatal(err)
			}
			if (len(list.Documents) > 0) != c.told {
				t.Errorf("a search for the name finds %d documents", len(list.Documents))
			}
			facets, err := s.Facets(ctx, c.p, query.Filter{Q: "clinic"})
			if err != nil {
				t.Fatal(err)
			}
			if b, err = json.Marshal(facets.Attributes); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "1234") != c.told {
				t.Errorf("the filters of a search for the name read %s", b)
			}
		})
	}
}
