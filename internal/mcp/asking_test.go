package mcp

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/search"
)

func exec(t *testing.T, f *fixture, q string, args ...any) int64 {
	t.Helper()
	res, err := f.DB.W.Exec(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// index makes the fixture's documents findable by keyword.
func index(t *testing.T, f *fixture, doc int64, pages ...string) {
	t.Helper()
	var in []search.PageText
	for i, text := range pages {
		exec(t, f, `UPDATE pages SET text = ? WHERE document_id = ? AND page = ?`, text, doc, i+1)
		in = append(in, search.PageText{Page: i + 1, Text: text})
	}
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		return search.IndexPages(context.Background(), tx, doc, in)
	}); err != nil {
		t.Fatal(err)
	}
}

func refused(t *testing.T, f *fixture, p authz.Principal, tool string, args m) string {
	t.Helper()
	text, isErr := call(t, f.session(t, p), tool, args)
	if !isErr {
		t.Fatalf("%s %v was not refused: %s", tool, args, text)
	}
	return text
}

func TestBulkSetWithoutAValueIsRefusedAndAnEmptyValueClears(t *testing.T) {
	f := newFixture(t)
	sender := exec(t, f, `INSERT INTO senders (name) VALUES ('Water Co')`)
	exec(t, f, `UPDATE documents SET sender_id = ? WHERE id = ?`, sender, f.SamDoc)
	for _, op := range []string{"set_sender", "set_type"} {
		if text := refused(t, f, f.Sam, "bulk_edit", m{"ids": []int64{f.SamDoc}, "op": op}); !strings.Contains(text, "value {}") {
			t.Errorf("%s does not say how to clear: %q", op, text)
		}
	}
	cs := f.session(t, f.Sam)
	read := func() getOut { return decode[getOut](t, mustText(t, cs, m{"ids": []int64{f.SamDoc}})) }
	if read().Documents[0].Document.Sender == nil {
		t.Fatal("a refused call cleared the sender")
	}
	ok[m](t, cs, "bulk_edit", m{"ids": []int64{f.SamDoc}, "op": "set_sender", "value": m{}})
	if s := read().Documents[0].Document.Sender; s != nil {
		t.Fatalf("an empty value did not clear: %+v", s)
	}
}

func TestReadingCanStartAtAPage(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	out := decode[getOut](t, mustText(t, cs, m{"ids": []int64{f.SamDoc}, "page": 3, "max_chars": 13}))
	d := out.Documents[0]
	if !strings.Contains(d.Text, "[page 3]\nthir") || d.NextOffset == nil {
		t.Fatalf("%+v", d)
	}
	rest := decode[getOut](t, mustText(t, cs, m{"ids": []int64{f.SamDoc}, "offset": *d.NextOffset}))
	if got := rest.Documents[0].Text; !strings.Contains(got, "d page text") || strings.Contains(got, "second") {
		t.Fatalf("next_offset does not continue from there: %q", got)
	}
	past := decode[getOut](t, mustText(t, cs, m{"ids": []int64{f.SamDoc}, "page": 4}))
	if e := past.Documents[0].Error; !strings.Contains(e, "3 pages") {
		t.Fatalf("a page past the end: %+v", past.Documents[0])
	}
	refused(t, f, f.Sam, "get_documents", m{"ids": []int64{f.SamDoc}, "page": 2, "offset": 5})
}

func TestKeywordSearchSortsByDate(t *testing.T) {
	f := newFixture(t)
	later := exec(t, f, `INSERT INTO documents (collection_id, owner_id, title, doc_date, status, filename, mime, sha256, pages, source, created_at, updated_at)
		VALUES (?, ?, 'Sam water bill', '2025-03-01', 'ready', 'b.pdf', 'application/pdf', ?, 1, 'upload', 1, 1)`, f.SamCol, f.Sam.UserID, strings.Repeat("c", 64))
	exec(t, f, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, '', 'layer')`, later)
	index(t, f, later, "water")
	index(t, f, f.SamDoc, "water")
	cs := f.session(t, f.Sam)
	for sort, first := range map[string]int64{"newest": later, "oldest": f.SamDoc} {
		out := ok[listOut](t, cs, "search_documents", m{"query": "water", "sort": sort})
		if len(out.Documents) != 2 || out.Documents[0].ID != first {
			t.Errorf("%s: %+v", sort, out.Documents)
		}
	}
	refused(t, f, f.Sam, "search_documents", m{"query": "water", "mode": "meaning", "sort": "newest"})
}

func TestMeaningResultsShowWhatMatchedAndWho(t *testing.T) {
	f := newFixture(t)
	page := strings.Repeat("Dear resident of the house. ", 30) + "Your boiler was serviced."
	exec(t, f, `UPDATE pages SET text = ? WHERE document_id = ? AND page = 2`, page, f.SamDoc)
	person := exec(t, f, `INSERT INTO people (name) VALUES ('Robin')`)
	exec(t, f, `INSERT INTO document_people (person_id, document_id) VALUES (?, ?)`, person, f.SamDoc)
	second := exec(t, f, `INSERT INTO people (name) VALUES ('Sam Example')`)
	exec(t, f, `INSERT INTO document_people (person_id, document_id) VALUES (?, ?)`, second, f.SamDoc)
	out := ok[meaningOut](t, f.session(t, f.Sam), "search_documents", m{"query": "when was the boiler serviced", "mode": "meaning"})
	if d := out.Documents[0]; !strings.Contains(d.Snippet, "boiler was serviced") || !fenced.MatchString(d.Snippet) || !slices.Equal(d.People, []string{"Robin", "Sam Example"}) {
		t.Fatalf("%+v", d)
	}
}

func TestALongQuestionIsTakenByMeaningAndRefusedUsefullyByKeyword(t *testing.T) {
	f := newFixture(t)
	long := strings.Repeat("é", 300)
	ok[meaningOut](t, f.session(t, f.Sam), "search_documents", m{"query": long, "mode": "meaning"})
	for mode, args := range map[string]m{"keyword": {"query": long}, "meaning": {"query": strings.Repeat("x", 2001), "mode": "meaning"}} {
		text := refused(t, f, f.Sam, "search_documents", args)
		if !strings.HasPrefix(text, "query is too long: at most ") {
			t.Errorf("%s: %q", mode, text)
		}
	}
}

func TestFilterValuesWithoutFiltersIncludeTheEmptyOnesAPersonMaySee(t *testing.T) {
	f := newFixture(t)
	exec(t, f, `INSERT INTO tags (name) VALUES ('unused-tag')`)
	other := exec(t, f, `INSERT INTO senders (name) VALUES ('Only On Sams')`)
	exec(t, f, `UPDATE documents SET sender_id = ? WHERE id = ?`, other, f.SamDoc)
	empty := exec(t, f, `INSERT INTO collections (name) VALUES ('Taxes')`)
	sam := f.Sam
	sam.Collections = append(sam.Collections, empty)
	exec(t, f, `INSERT INTO collections (name) VALUES ('Not for Sam')`)

	text, _ := call(t, f.session(t, sam), "list_filter_values", m{})
	if !strings.Contains(text, `"name":"Taxes","count":0`) {
		t.Errorf("an empty collection is missing: %s", text)
	}
	for _, no := range []string{"unused-tag", "Not for Sam", alexColNm} {
		if strings.Contains(text, no) {
			t.Errorf("a limited person is told of %q: %s", no, text)
		}
	}
	// an administrator sees no value that is on a hidden document
	if text, _ = call(t, f.session(t, f.Alex), "list_filter_values", m{}); strings.Contains(text, "Only On Sams") {
		t.Errorf("administrator: %s", text)
	}
	// and one who sees every file sees unused values
	exec(t, f, `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)
	all := f.Alex
	all.AllCollections = true
	if text, _ = call(t, f.session(t, all), "list_filter_values", m{}); !strings.Contains(text, `"name":"unused-tag","count":0`) {
		t.Errorf("administrator of everything: %s", text)
	}
	if text, _ = call(t, f.session(t, f.Alex), "list_filter_values", m{"years": []int{2024}}); strings.Contains(text, "unused-tag") {
		t.Errorf("filtered counts list unused values: %s", text)
	}
}

func TestATrashedDocumentIsSaidToBeInTheTrashToThoseWhoMaySeeIt(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	if text := refused(t, f, f.Sam, "restore_from_trash", m{"id": f.SamDoc}); text != "it is not in the Trash" {
		t.Errorf("restoring a live document: %q", text)
	}
	ok[m](t, cs, "move_to_trash", m{"id": f.SamDoc})
	title := exec(t, f, `INSERT INTO history (document_id, at, user_id, field, old, new) VALUES (?, 1, ?, 'title', '"a"', '"b"')`, f.SamDoc, f.Sam.UserID)
	viewOnly := f.Sam
	viewOnly.Perms = authz.View | authz.Edit
	for tool, args := range map[string]m{
		"edit_document": {"id": f.SamDoc, "title": "x"},
		"looks_right":   {"id": f.SamDoc},
		"move_to_trash": {"id": f.SamDoc},
		"undo":          {"history_id": title},
	} {
		if text := refused(t, f, f.Sam, tool, args); !strings.Contains(text, "in the Trash") || !strings.Contains(text, "restore_from_trash") {
			t.Errorf("%s: %q", tool, text)
		}
		if tool == "move_to_trash" {
			continue
		}
		if text := refused(t, f, viewOnly, tool, args); text != "not found" {
			t.Errorf("%s told someone who may not see the Trash: %q", tool, text)
		}
	}
}

func TestRemovingATagNobodyCanSeeSaysThereIsNone(t *testing.T) {
	f := newFixture(t)
	args := func(name string) m {
		return m{"ids": []int64{f.SamDoc}, "op": "remove_tag", "value": m{"name": name}}
	}
	misspelt := refused(t, f, f.Sam, "bulk_edit", args("alex-secrt-tag"))
	if !strings.Contains(misspelt, "has a tag called alex-secrt-tag") || !strings.Contains(misspelt, "list_filter_values") {
		t.Fatalf("%q", misspelt)
	}
	if hidden := refused(t, f, f.Sam, "bulk_edit", args(alexTag)); strings.Replace(hidden, alexTag, "alex-secrt-tag", 1) != misspelt {
		t.Errorf("a hidden tag reads %q, a missing one %q", hidden, misspelt)
	}
	// a tag the person can see, on none of the asked documents, is not an error
	ok[m](t, f.session(t, f.Alex), "bulk_edit", m{"ids": []int64{f.SamDoc}, "op": "remove_tag", "value": m{"name": alexTag}})
}

func TestAnUploadLinkCanNameACollectionThePersonSees(t *testing.T) {
	f := newFixture(t)
	out := ok[uploadOut](t, f.session(t, f.Sam), "create_upload_link", m{"filename": "a.pdf", "collection_id": f.SamCol})
	var col sql.NullInt64
	if err := f.DB.R.QueryRow(`SELECT collection_id FROM upload_links`).Scan(&col); err != nil || col.Int64 != f.SamCol {
		t.Fatalf("link's collection: %v %v", col, err)
	}
	if !strings.Contains(out.Instructions, "add archive.example.com under Settings, Capabilities") {
		t.Errorf("a blocked upload has no way on: %q", out.Instructions)
	}
	hidden := refused(t, f, f.Sam, "create_upload_link", m{"filename": "a.pdf", "collection_id": f.AlexCol})
	missing := refused(t, f, f.Sam, "create_upload_link", m{"filename": "a.pdf", "collection_id": 987654})
	all := f.Sam
	all.AllCollections = true
	if gone := refused(t, f, all, "create_upload_link", m{"filename": "a.pdf", "collection_id": 987654}); hidden != missing || gone != missing {
		t.Errorf("hidden %q, missing %q, %q", hidden, missing, gone)
	}
}

func TestUndatedDocumentsCanBeListed(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	if out := ok[listOut](t, cs, "list_documents", m{"no_date": true}); out.Total != 0 {
		t.Fatalf("dated documents listed as undated: %+v", out)
	}
	exec(t, f, `UPDATE documents SET doc_date = NULL WHERE id = ?`, f.SamDoc)
	if out := ok[listOut](t, cs, "list_documents", m{"no_date": true}); out.Total != 1 {
		t.Fatalf("%+v", out)
	}
}

func TestAChangeAnswersWithTheEntriesItWroteAndNoOthers(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	ok[documentOut](t, cs, "edit_document", m{"id": f.SamDoc, "title": "one"})
	args := m{"id": f.SamDoc, "title": "two", "note": "n", "date": "2024-04-05"}
	out := ok[documentOut](t, cs, "edit_document", args)
	if n := len(out.Document.History); n != 3 {
		t.Fatalf("%d entries for three changed fields: %+v", n, out.Document.History)
	}
	again := ok[m](t, cs, "edit_document", args)
	if h := again["document"].(map[string]any)["history"].([]any); len(h) != 0 || again["message"] != "nothing changed" {
		t.Fatalf("an edit that changed nothing: %v %v", h, again["message"])
	}
}

func TestASortedCursorKeepsItsSort(t *testing.T) {
	f := newFixture(t)
	later := exec(t, f, `INSERT INTO documents (collection_id, owner_id, title, doc_date, status, filename, mime, sha256, pages, source, created_at, updated_at)
		VALUES (?, ?, 'Sam water bill', '2025-03-01', 'ready', 'b.pdf', 'application/pdf', ?, 1, 'upload', 1, 1)`, f.SamCol, f.Sam.UserID, strings.Repeat("c", 64))
	exec(t, f, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, '', 'layer')`, later)
	index(t, f, later, "water")
	index(t, f, f.SamDoc, "water")
	cs := f.session(t, f.Sam)
	for _, c := range []struct {
		tool   string
		args   m
		second int64
	}{
		{"search_documents", m{"query": "water", "sort": "oldest"}, later},
		{"list_documents", m{"sort": "oldest"}, later},
	} {
		c.args["limit"] = 1
		c.args["cursor"] = ok[listOut](t, cs, c.tool, c.args).NextCursor
		delete(c.args, "sort")
		if out := ok[listOut](t, cs, c.tool, c.args); len(out.Documents) != 1 || out.Documents[0].ID != c.second {
			t.Errorf("%s without sort: %+v", c.tool, out.Documents)
		}
		c.args["sort"] = "newest"
		if text := refused(t, f, f.Sam, c.tool, c.args); !strings.Contains(text, "sort") {
			t.Errorf("%s with another sort: %q", c.tool, text)
		}
	}
}
