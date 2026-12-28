package mcp

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/attributes"
)

// secretAttributes adds two that apply only in Alex's collection, which Sam does not see.
func secretAttributes(t *testing.T, f *fixture, set string) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO attributes (id, key, name, kind, position, everywhere, enabled, made_at) VALUES
			(200, 'a200', 'Secret thing', 'several', 200, 0, 1, 0), (201, 'a201', 'Secret number', 'id', 201, 0, 1, 0)`,
		`INSERT INTO attribute_collections (attribute_id, collection_id) SELECT id, (SELECT collection_id FROM documents WHERE title = '` + alexTitle + `')
			FROM attributes WHERE id IN (200, 201)`,
		`UPDATE attributes SET ` + set + ` WHERE id IN (200, 201)`,
	} {
		if _, err := f.DB.W.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnAttributeOfAHiddenCollectionIsNoAttributeToATool(t *testing.T) {
	for state, set := range map[string]string{"on": "enabled = 1", "off": "enabled = 0", "deleted": "deleted_at = 5"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			secretAttributes(t, f, set)
			cs := f.session(t, f.Sam)
			calls := map[string]func(ref string) (string, m){
				"edit": func(ref string) (string, m) {
					return "edit_document", m{"id": f.SamDoc, "attributes": m{ref: m{"clear": true}}}
				},
				"bulk": func(ref string) (string, m) {
					return "bulk_edit", m{"ids": []int64{f.SamDoc}, "op": "set_value", "attribute": ref, "value": m{}}
				},
				"filter": func(ref string) (string, m) {
					return "list_documents", m{"attributes": []m{{"attribute": ref, "value_ids": []int64{1}}}}
				},
				"accounts": func(ref string) (string, m) { return "list_accounts", m{"attribute": ref} },
				"values":   func(ref string) (string, m) { return "create_value", m{"kind": ref, "name": "Chess club"} },
			}
			for what, args := range calls {
				for hidden, unknown := range map[string]string{"a200": "a999", "Secret thing": "No such thing"} {
					answer := func(ref string) string {
						name, in := args(ref)
						text, _ := call(t, cs, name, in)
						return strings.ReplaceAll(text, ref, "X")
					}
					if got, want := answer(hidden), answer(unknown); got != want {
						t.Errorf("%s of %s: %s, want %s", what, hidden, got, want)
					}
				}
			}
			for _, tool := range []string{"list_attributes", "list_accounts"} {
				if text, failed := call(t, cs, tool, m{}); failed || strings.Contains(text, "Secret") {
					t.Errorf("%s: %s", tool, text)
				}
			}
		})
	}
}

// The document's history names it already, so a question about undoing does too.
func TestAnUndoQuestionNamesAnAttributeThatIsNoLongerHeardOf(t *testing.T) {
	f := newFixture(t)
	secretAttributes(t, f, "enabled = 1")
	tl := &tools{Deps: f.Deps, p: f.Sam}
	old := sql.NullString{String: `[{"id":900,"name":"Chess club"}]`, Valid: true}
	words, err := tl.comesBack(context.Background(), []undone{{field: attributes.HistoryField("a200"), old: old}}, false)
	if err != nil || !strings.Contains(words, "Secret thing") {
		t.Errorf("%q, %v", words, err)
	}
}

func TestAnAttributeWithAValueOnASeenDocumentIsAnAttributeToATool(t *testing.T) {
	f := newFixture(t)
	secretAttributes(t, f, "enabled = 0")
	for _, q := range []string{
		`INSERT INTO attribute_values (id, attribute_id, name) VALUES (900, 200, 'Chess club')`,
		`INSERT INTO document_values (document_id, attribute_id, value_id, one) SELECT id, 200, 900, 0 FROM documents WHERE title <> '` + alexTitle + `'`,
	} {
		if _, err := f.DB.W.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	cs := f.session(t, f.Sam)
	if text, _ := call(t, cs, "list_attributes", m{}); !strings.Contains(text, "Secret thing") || strings.Contains(text, "Secret number") {
		t.Errorf("list_attributes: %s", text)
	}
	if text, failed := call(t, cs, "list_documents", m{"attributes": []m{{"attribute": "Secret thing", "value_ids": []int64{900}}}}); !failed || !strings.Contains(text, "is off") {
		t.Errorf("filter: %s", text)
	}
}
