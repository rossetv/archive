package test

import (
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/limits"
)

func TestPhotoSentFromClaudesSandboxIsReadByAIFiledAsTheirsAndTitleReported(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.person("Alex", "alex@example.com", admin, true)
	sam := r.person("Sam", "sam@example.com", everyday, false)
	samWeb := r.signedIn(sam)
	cl := r.connectClaude(samWeb)
	r.ai.set(func() {
		r.ai.filing = func(string) map[string]any {
			f := defaultFiling()
			f["title"], f["sender"], f["person"] = "Boiler service letter", "Acme Energy", "Sam"
			return f
		}
	})

	var link struct {
		URL          string `json:"url"`
		Instructions string `json:"instructions"`
	}
	cl.ok("create_upload_link", map[string]any{"filename": "letter.jpg"}, &link)
	address, code, _ := strings.Cut(link.URL, "#")
	if address != publicURL+"/drop" || code == "" {
		t.Fatalf("link = %q", link.URL)
	}

	// The sandbox has no session: the link alone is the credential.
	sandbox := r.browser()
	path, headers := strings.TrimPrefix(address, publicURL), map[string]string{"Content-Type": "image/jpeg", "X-Upload-Token": code}
	var sent struct {
		ID int64 `json:"document_id"`
	}
	sandbox.do("POST", path, photo(), headers).want(t, 200).into(t, &sent)
	sandbox.do("POST", path, photo(), headers).want(t, 404)

	d := samWeb.settled(t, sent.ID)
	if d.Status != "ready" || d.Title != "Boiler service letter" || !d.Photo {
		t.Fatalf("document = status %q title %q photo %v reason %q", d.Status, d.Title, d.Photo, d.Reason)
	}
	if d.Via.How != "claude" || d.Via.For != "Sam" {
		t.Errorf("via = %+v, want Claude for Sam", d.Via)
	}
	if ocr, _ := r.ai.counts(); ocr == 0 {
		t.Error("a photo with no text layer was never read by the AI")
	}

	var got struct {
		Documents []struct {
			ID       int64 `json:"id"`
			Document struct {
				Title string `json:"title"`
			} `json:"document"`
			Text string `json:"text"`
		} `json:"documents"`
	}
	cl.ok("get_documents", map[string]any{"ids": []int64{sent.ID}}, &got)
	if len(got.Documents) != 1 || got.Documents[0].Document.Title != "Boiler service letter" || !strings.Contains(got.Documents[0].Text, "boiler service") {
		t.Errorf("Claude reads %+v", got)
	}
}

func TestSearchHighlightsAWrongSenderIsFixedAndATagChangeIsUndoneFromHistory(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	r.ai.set(func() {
		r.ai.filing = func(input string) map[string]any {
			f := defaultFiling()
			if contains(input, "boiler") {
				f["title"], f["sender"] = "Engineer invoice", "Globex Water" // the AI picks the wrong sender
			}
			return f
		}
	})
	ids := web.upload(t, map[string][]byte{
		"a-service.pdf": pdfOf("Invoice number 7731 from your heating engineer.", "Annual boiler service and safety check, parts and labour."),
		"b-water.pdf":   pdfOf("Water bill for the quarter, nothing else of note."),
	})
	for _, id := range ids {
		web.settled(t, id)
	}

	hits := web.documents(t, "?q=boiler&sort=best")
	if hits.Total != 1 {
		t.Fatalf("search found %d documents, want 1", hits.Total)
	}
	row := hits.Documents[0]
	if row.Match == nil || row.Match.Page != 2 || len(row.Match.Ranges) == 0 {
		t.Fatalf("match = %+v, want a snippet on page 2", row.Match)
	}
	rg := row.Match.Ranges[0]
	if !strings.EqualFold(row.Match.Text[rg[0]:rg[1]], "boiler") {
		t.Errorf("highlighted %q, want the word boiler", row.Match.Text[rg[0]:rg[1]])
	}
	var page api.TextResponse
	web.get("/api/documents/"+itoa(row.ID)+"/text?page="+itoa(int64(row.Match.Page))).want(t, 200).into(t, &page)
	if page.Page != 2 || !strings.Contains(page.Text, "boiler") {
		t.Errorf("opening at the match shows page %d: %q", page.Page, page.Text)
	}

	d := web.document(t, row.ID)
	if d.Sender == nil || d.Sender.Name != "Globex Water" {
		t.Fatalf("the AI chose sender %v", d.Sender)
	}
	d2 := patch(t, web, row.ID, api.PatchRequest{Sender: &api.SetRef{Name: "Acme Heating"}})
	if d2.Sender == nil || d2.Sender.Name != "Acme Heating" {
		t.Fatalf("after the fix the sender is %v", d2.Sender)
	}
	if got := web.documents(t, "?q=Acme+Heating"); got.Total != 1 {
		t.Errorf("the corrected sender is not searchable: %d hits", got.Total)
	}

	d3 := patch(t, web, row.ID, api.PatchRequest{AddTags: []api.SetRef{{Name: "urgent"}}})
	if !hasTag(d3, "urgent") {
		t.Fatalf("tags after adding = %v", d3.Tags)
	}
	var tagEntry *api.HistoryEntry
	for i, h := range d3.History {
		if h.Field == "tags" && h.CanUndo {
			tagEntry = &d3.History[i]
			break
		}
	}
	if tagEntry == nil {
		t.Fatalf("no undoable tag change in history: %+v", d3.History)
	}
	var undone api.DocumentResponse
	web.send("POST", "/api/history/"+itoa(tagEntry.ID)+"/undo", nil).want(t, 200).into(t, &undone)
	if hasTag(undone, "urgent") {
		t.Errorf("tags after undo = %v", undone.Tags)
	}
	if undone.Sender == nil || undone.Sender.Name != "Acme Heating" {
		t.Errorf("undoing the tag also undid the sender: %v", undone.Sender)
	}
}

func patch(t *testing.T, c *client, id int64, p api.PatchRequest) api.DocumentResponse {
	t.Helper()
	var out api.DocumentResponse
	c.send("PATCH", "/api/documents/"+itoa(id), p).want(t, 200).into(t, &out)
	return out
}

func hasTag(d api.DocumentResponse, name string) bool {
	for _, tg := range d.Tags {
		if tg.Name == name {
			return true
		}
	}
	return false
}

// seed adds a ready document straight to the database, for tests that need many.
func (r *rig) seed(owner person, collection int64, title, date, sha string) int64 {
	r.t.Helper()
	res, err := r.app.DB.W.Exec(`INSERT INTO documents (collection_id, owner_id, title, doc_date, status, filename, mime, sha256, source, created_at, updated_at)
		VALUES (?, ?, ?, NULLIF(?, ''), 'ready', 'x.pdf', 'application/pdf', ?, 'upload', 1700000000, 1700000000)`,
		collection, owner.ID, title, date, sha)
	must(r.t, err)
	id, _ := res.LastInsertId()
	must(r.t, r.reindex(id, title))
	return id
}

func TestClaudeTagsEveryPayslipWithinTheCapAndAlexCanUndoIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	def := household(t, web)
	var slips2026 []int64
	for i := range 3 {
		slips2026 = append(slips2026, r.seed(alex, def, "Payslip 2026 "+itoa(int64(i)), "2026-0"+itoa(int64(i+1))+"-28", strings.Repeat(itoa(int64(i)), 64)))
	}
	slip2025 := r.seed(alex, def, "Payslip 2025", "2025-12-28", strings.Repeat("7", 64))

	cl := r.connectClaude(web)
	var found struct {
		Documents []api.DocumentRow `json:"documents"`
	}
	cl.ok("search_documents", map[string]any{"query": "payslip", "years": []int{2026}}, &found)
	if len(found.Documents) != 3 {
		t.Fatalf("Claude found %d payslips for 2026, want 3", len(found.Documents))
	}
	var ids []int64
	for _, d := range found.Documents {
		ids = append(ids, d.ID)
	}

	var done api.BulkResponse
	cl.ok("bulk_edit", map[string]any{"ids": ids, "op": "add_tag", "value": map[string]any{"name": "tax"}}, &done)
	if done.Count != 3 || done.Batch == "" {
		t.Fatalf("bulk answer = %+v", done)
	}
	for _, id := range slips2026 {
		d := web.document(t, id)
		if !hasTag(d, "tax") {
			t.Errorf("document %d lacks the tax tag", id)
		}
		if h := latestEdit(d, "tags"); h == nil || !h.ByClaude || h.Who != "Alex" {
			t.Errorf("document %d history = %+v, want a tag change by Claude for Alex", id, h)
		}
	}
	if hasTag(web.document(t, slip2025), "tax") {
		t.Error("the 2025 payslip was tagged too")
	}

	tooMany := make([]int64, limits.MCPBulkCap+1)
	for i := range tooMany {
		tooMany[i] = slips2026[0]
	}
	if tr := cl.call("bulk_edit", map[string]any{"ids": tooMany, "op": "add_tag", "value": map[string]any{"name": "tax"}}); !tr.IsError {
		t.Errorf("a bulk change over the cap of %d went through", limits.MCPBulkCap)
	}

	web.send("POST", "/api/bulk/"+done.Batch+"/undo", nil).want(t, 200)
	for _, id := range slips2026 {
		if hasTag(web.document(t, id), "tax") {
			t.Errorf("document %d still has the tag after the undo", id)
		}
	}
}

func latestEdit(d api.DocumentResponse, field string) *api.HistoryEntry {
	for i, h := range d.History {
		if h.Field == field && !h.Undone {
			return &d.History[i]
		}
	}
	return nil
}
