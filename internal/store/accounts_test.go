package store

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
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

func TestTypingAnAccountsOtherIDChangesWhatTheDocumentShows(t *testing.T) {
	s := attrStore(t)
	file(t, s, 6, set("account", api.AttributeChange{IDs: []string{"1234 5678", "AE-20417"}}))
	do(t, s, 1, typedID("1234 5678"))
	do(t, s, 1, typedID("AE-20417"))
	holds(t, s, 1, "account", "AE-20417")
	undo(t, s, entry(t, s, 1, "account"))
	holds(t, s, 1, "account", "1234 5678")
}
