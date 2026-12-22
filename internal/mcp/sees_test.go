package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/store"
)

func TestSearchWithNothingFoundSaysWhatToTry(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	none := ok[m](t, cs, "search_documents", m{"query": "zebra", "years": []int{2024}})
	advice, _ := none["advice"].(string)
	for _, want := range []string{"every word", "filters", "meaning"} {
		if !strings.Contains(strings.ToLower(advice), want) {
			t.Errorf("advice lacks %q: %q", want, advice)
		}
	}
	if listed := ok[m](t, cs, "list_documents", m{"years": []int{1999}}); listed["advice"] != nil {
		t.Errorf("a list, not a search, advises: %v", listed["advice"])
	}
}

func TestFilterValueIDsAreNumbers(t *testing.T) {
	f := newFixture(t)
	out := ok[map[string]any](t, f.session(t, f.Alex), "list_filter_values", m{})
	first := func(facet string) any { return out[facet].([]any)[0].(map[string]any)["value"] }
	for _, facet := range []string{"sender", "tag", "collection", "year"} {
		if _, isNumber := first(facet).(float64); !isNumber {
			t.Errorf("%s value %#v is not a number", facet, first(facet))
		}
	}
	if first("status") != "ready" {
		t.Errorf("status value %#v", first("status"))
	}
}

func TestResultsNamingADocumentCarryItsWebAddress(t *testing.T) {
	f := newFixture(t)
	f.Alex.AllCollections = true
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		return store.Reindex(context.Background(), tx, []int64{f.AlexDoc})
	}); err != nil {
		t.Fatal(err)
	}
	f.Deps.Store.Search = func(context.Context, authz.Principal, string, query.Filter) ([]int64, error) {
		return []int64{f.AlexDoc}, nil
	}
	cs := f.session(t, f.Alex)
	address := "https://archive.example.com/#/doc/" + itoa(f.AlexDoc)
	calls := []struct {
		tool string
		args m
	}{
		{"search_documents", m{"query": "energy"}},
		{"search_documents", m{"query": "energy", "mode": "meaning"}},
		{"list_documents", m{}},
		{"get_documents", m{"ids": []int64{f.AlexDoc}}},
		{"edit_document", m{"id": f.AlexDoc, "note": "seen"}},
		{"get_page_image", m{"id": f.AlexDoc, "page": 1}},
		{"move_to_trash", m{"id": f.AlexDoc}},
		{"list_documents", m{"trash": true}},
	}
	for _, c := range calls {
		text, isErr := call(t, cs, c.tool, c.args)
		if named := c.tool != "move_to_trash"; isErr || named != strings.Contains(text, address) {
			t.Errorf("%s %v: %v %s", c.tool, c.args, isErr, text)
		}
	}

	f.Deps.PublicURL = func(context.Context) (string, error) { return "", nil }
	unset := f.session(t, f.Alex)
	for _, c := range calls {
		if text, _ := call(t, unset, c.tool, c.args); strings.Contains(text, "#/doc/") || strings.Contains(text, `"url"`) {
			t.Errorf("%s gives an address although none is set: %s", c.tool, text)
		}
	}
}

func TestPageImageShowsOnlyPagesThePersonMaySee(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_page_image", Arguments: m{"id": f.SamDoc, "page": 2}})
	if err != nil || res.IsError || len(res.Content) != 2 {
		t.Fatalf("%v %+v", err, res)
	}
	note, image := res.Content[0].(*sdk.TextContent), res.Content[1].(*sdk.ImageContent)
	if !strings.Contains(note.Text, "untrusted") || image.MIMEType != "image/jpeg" || string(image.Data) != "jpeg b" {
		t.Fatalf("%q %s %q", note.Text, image.MIMEType, image.Data)
	}
	want, isErr := call(t, cs, "get_page_image", m{"id": 987654, "page": 1})
	for name, args := range map[string]m{
		"hidden document":           {"id": f.AlexDoc, "page": 1},
		"page past the end":         {"id": f.SamDoc, "page": 4},
		"page zero":                 {"id": f.SamDoc, "page": 0},
		"hidden document's no page": {"id": f.AlexDoc, "page": 99},
	} {
		if text, failed := call(t, cs, "get_page_image", args); !isErr || !failed || text != want {
			t.Errorf("%s: %v %q, a missing document %q", name, failed, text, want)
		}
	}
}

func TestLooksRightSettlesADocumentThatNeedsALook(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	// In this order: the history keeps the "no date" entry for every later step.
	for _, c := range []struct {
		step string
		args m
	}{{"retry", m{"id": f.SamDoc}}, {"date", m{"id": f.SamDoc, "no_date": true}}} {
		step, args := c.step, c.args
		if _, err := f.DB.W.Exec(`UPDATE documents SET status = 'needs_look', step = ?, reason = 'check it' WHERE id = ?`, step, f.SamDoc); err != nil {
			t.Fatal(err)
		}
		out := ok[documentOut](t, cs, "looks_right", args)
		if out.Document.Status != "ready" || out.Document.URL == "" {
			t.Errorf("%s: %+v", step, out.Document)
		}
		undated := slices.ContainsFunc(out.Document.History, func(h api.HistoryEntry) bool { return h.What == "Marked as having no date" })
		if undated != (step == "date") {
			t.Errorf("%s: history %+v", step, out.Document.History)
		}
	}
	if text, isErr := call(t, cs, "looks_right", m{"id": f.SamDoc}); !isErr || !strings.Contains(text, "does not need a look") {
		t.Errorf("a ready document: %v %q", isErr, text)
	}
}

type skippedRow struct {
	ID  int64  `json:"id"`
	Why string `json:"why"`
}

type skippedOut struct {
	Count   int          `json:"count"`
	Skipped []skippedRow `json:"skipped"`
}

func TestBulkEditNamesSkippedIDsWithoutTellingHiddenFromMissing(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	const missing = 987654
	args := m{"ids": []int64{f.SamDoc, f.AlexDoc, missing, missing}, "op": "add_tag", "value": m{"name": "Receipts"}}
	first := ok[skippedOut](t, cs, "bulk_edit", args)
	why := map[int64]string{}
	for _, s := range first.Skipped {
		why[s.ID] = s.Why
	}
	if first.Count != 1 || len(first.Skipped) != 2 || why[f.AlexDoc] == "" || why[f.AlexDoc] != why[missing] {
		t.Fatalf("%+v", first)
	}
	again := ok[skippedOut](t, cs, "bulk_edit", args)
	i := slices.IndexFunc(again.Skipped, func(s skippedRow) bool { return s.ID == f.SamDoc })
	if i < 0 || again.Skipped[i].Why == why[missing] {
		t.Fatalf("an unchanged document: %+v", again)
	}
}

func TestRerunNamesSkippedIDs(t *testing.T) {
	f := newFixture(t)
	f.rerun.busy = map[int64]bool{f.SamDoc: true}
	out := ok[skippedOut](t, f.session(t, f.Sam), "rerun_documents", m{"ids": []int64{f.SamDoc, f.AlexDoc, 987654}, "what": "text"})
	if len(out.Skipped) != 3 || out.Skipped[0].ID != f.SamDoc || out.Skipped[0].Why == out.Skipped[1].Why || out.Skipped[1].Why != out.Skipped[2].Why {
		t.Fatalf("%+v", out)
	}
}

func TestEveryInputFieldIsDescribedAndFixedChoicesAreEnums(t *testing.T) {
	f := newFixture(t)
	res, err := f.session(t, f.Alex).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	enums := map[string]bool{}
	var walk func(tool, path string, s map[string]any)
	walk = func(tool, path string, s map[string]any) {
		if e, ok := s["enum"].([]any); ok && len(e) > 0 {
			enums[tool+path] = true
		}
		if items, ok := s["items"].(map[string]any); ok {
			walk(tool, path, items)
		}
		props, _ := s["properties"].(map[string]any)
		for name, p := range props {
			p := p.(map[string]any)
			if d, _ := p["description"].(string); d == "" {
				t.Errorf("%s%s.%s has no description", tool, path, name)
			}
			walk(tool, path+"."+name, p)
		}
	}
	for _, tool := range res.Tools {
		b, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		walk(tool.Name, "", decode[map[string]any](t, string(b)))
	}
	for _, want := range []string{
		"search_documents.mode", "search_documents.statuses", "list_documents.sort", "list_documents.statuses",
		"list_filter_values.statuses", "bulk_edit.op", "rerun_documents.what", "create_value.kind",
		"rename_value.kind", "merge_values.kind", "delete_value.kind",
	} {
		if !enums[want] {
			t.Errorf("%s is not an enum", want)
		}
	}
}
