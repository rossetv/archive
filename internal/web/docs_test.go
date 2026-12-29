package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/store"
)

func (e *docsEnv) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.DB.R.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// addDoc inserts a ready document owned by owner and returns its id.
func (e *docsEnv) addDoc(t *testing.T, owner, col int64, title, mime, sha string) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	if err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, size, pages, source, created_at, updated_at)
			VALUES (?, ?, ?, 'ready', 'scan.pdf', ?, ?, 10, 1, 'upload', 100, 100)`, col, owner, title, mime, sha)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return search.IndexMeta(ctx, tx, id, title, "", nil, "")
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *docsEnv) trashDoc(t *testing.T, id int64) {
	t.Helper()
	if rec := e.call(e.Alex, "POST", fmt.Sprintf("/api/documents/%d/trash", id), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("trash %d: %d %s", id, rec.Code, rec.Body)
	}
}

func docPath(id int64, suffix string) string { return fmt.Sprintf("/api/documents/%d%s", id, suffix) }

func TestDocsScopeSweep(t *testing.T) {
	e := newDocsEnv(t)
	table := slices.Concat(sweepLibrary, sweepDocument, sweepBulk, sweepUpload, sweepValues, sweepActivity, sweepTrash)
	missing, stale := uncovered(Routes(docsSweepAreas(e.sweepFixture)).Routes(), table)
	if len(missing) > 0 || len(stale) > 0 {
		t.Fatalf("routes without a sweep row: %v; rows without a route: %v", missing, stale)
	}
	if bad := runSweep(e.sweepFixture, e.H, table); len(bad) > 0 {
		t.Fatal(strings.Join(bad, "\n"))
	}
}

func TestDocsSamSeesOnlyHisOwn(t *testing.T) {
	e := newDocsEnv(t)
	for _, path := range []string{"/api/documents", "/api/documents?q=bill", "/api/facets", "/api/arrivals", "/api/activity", "/api/values/collection"} {
		rec := e.call(e.Sam, "GET", path, nil)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), alexTitle) || strings.Contains(rec.Body.String(), alexCol) {
			t.Errorf("%s: %d leaks Alex's data: %s", path, rec.Code, rec.Body)
		}
	}
	list := decodeInto[api.DocumentsResponse](t, e.call(e.Sam, "GET", "/api/documents", nil))
	if len(list.Documents) != 1 || list.Documents[0].ID != e.SamDoc {
		t.Errorf("Sam's list: %+v", list.Documents)
	}
}

// keyPaths collects the object keys of v, joined by dots, looking through arrays.
func keyPaths(v any, prefix string, into map[string]bool) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			into[prefix+k] = true
			keyPaths(x, prefix+k+".", into)
		}
	case []any:
		for _, x := range t {
			keyPaths(x, prefix, into)
		}
	}
}

func TestDocsResponsesFitTheGoldenShapes(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, 'Dear Alex, your bill is due', 'layer')`, e.AlexDoc)
	e.exec(t, `UPDATE documents SET pages = 1 WHERE id = ?`, e.AlexDoc)
	gone := e.addDoc(t, e.Alex, e.AlexCol, "Old receipt", "application/pdf", strings.Repeat("c", 64))
	e.trashDoc(t, gone)
	filed := e.addFile(t, "application/pdf", onePagePDF(200, 280))
	cases := []struct{ path, golden string }{
		{"/api/documents", "documents.json"},
		{"/api/facets", "facets.json"},
		{"/api/arrivals", "arrivals.json"},
		{docPath(e.AlexDoc, ""), "document.json"},
		{docPath(e.AlexDoc, "/text?page=1&q=bill"), "document_text.json"},
		{docPath(filed, "/sizes"), "sizes.json"},
		{docPath(e.AlexDoc, "/matches?q=bill"), "matches.json"},
		{"/api/activity", "activity.json"},
		{"/api/trash", "trash.json"},
		{"/api/values/collection", "values.json"},
	}
	for _, c := range cases {
		rec := e.call(e.Alex, "GET", c.path, nil)
		if rec.Code != 200 {
			t.Errorf("%s: %d %s", c.path, rec.Code, rec.Body)
			continue
		}
		raw, err := os.ReadFile(filepath.Join("..", "api", "testdata", c.golden))
		if err != nil {
			t.Fatal(err)
		}
		var want, got any
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		wk, gk := map[string]bool{}, map[string]bool{}
		keyPaths(want, "", wk)
		keyPaths(got, "", gk)
		for k := range gk {
			// via has a different shape per source, and each golden shows one.
			if !wk[k] && !strings.Contains(k, "via.") {
				t.Errorf("%s: key %q is not in %s", c.path, k, c.golden)
			}
		}
		if c.golden == "document_text.json" && !gk["ranges"] {
			t.Errorf("%s: no ranges", c.path)
		}
	}
}

func TestDocsListFiltersWithRepeatedKeys(t *testing.T) {
	e := newDocsEnv(t)
	needs := e.addDoc(t, e.Alex, e.AlexCol, "Unreadable scan", "application/pdf", strings.Repeat("d", 64))
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'date', reason = 'No date' WHERE id = ?`, needs)
	e.exec(t, `INSERT INTO senders (id, name) VALUES (1, 'Acme Energy'), (2, 'Acme Water')`)
	e.exec(t, `UPDATE documents SET sender_id = 1 WHERE id = ?`, e.AlexDoc)
	e.exec(t, `UPDATE documents SET sender_id = 2 WHERE id = ?`, needs)
	ids := func(path string) []int64 {
		rec := e.call(e.Alex, "GET", path, nil)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		var out []int64
		for _, d := range decodeInto[api.DocumentsResponse](t, rec).Documents {
			out = append(out, d.ID)
		}
		slices.Sort(out)
		return out
	}
	if got := ids("/api/documents?status=needs"); !slices.Equal(got, []int64{needs}) {
		t.Errorf("status=needs: %v", got)
	}
	if got := ids("/api/documents?sender=1&sender=2"); len(got) != 2 {
		t.Errorf("two senders: %v", got)
	}
	if got := ids("/api/documents?sender=1"); !slices.Equal(got, []int64{e.AlexDoc}) {
		t.Errorf("one sender: %v", got)
	}
	for _, bad := range []string{"sort=best", "status=odd", "year=abc", "limit=0", "from=2026-02-30"} {
		if rec := e.call(e.Alex, "GET", "/api/documents?"+bad, nil); rec.Code != 400 {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
}

func TestDocsEditThenUndo(t *testing.T) {
	e := newDocsEnv(t)
	rec := e.json(e.Alex, "PATCH", docPath(e.AlexDoc, ""), api.PatchRequest{Title: ptr("Energy bill, December"), AddTags: []api.SetRef{{Name: "energy"}}})
	if rec.Code != 200 {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	doc := decodeInto[api.DocumentResponse](t, rec)
	if doc.Title != "Energy bill, December" || len(doc.Tags) != 1 || doc.Tags[0].Name != "energy" {
		t.Fatalf("patched: %+v", doc)
	}
	var titleEntry int64
	for _, h := range doc.History {
		if h.Field == "title" && h.CanUndo {
			titleEntry = h.ID
		}
	}
	if titleEntry == 0 {
		t.Fatalf("no undoable title entry: %+v", doc.History)
	}
	if rec := e.call(e.Sam, "POST", fmt.Sprintf("/api/history/%d/undo", titleEntry), nil); rec.Code != 404 {
		t.Errorf("Sam undoing Alex's edit: %d", rec.Code)
	}
	rec = e.call(e.Alex, "POST", fmt.Sprintf("/api/history/%d/undo", titleEntry), nil)
	if rec.Code != 200 || decodeInto[api.DocumentResponse](t, rec).Title != alexTitle {
		t.Errorf("undo: %d %s", rec.Code, rec.Body)
	}
	if rec := e.call(e.Alex, "PATCH", docPath(e.AlexDoc, ""), strings.NewReader(`{"colour":"red"}`)); rec.Code != 400 {
		t.Errorf("unknown field: %d", rec.Code)
	}
	long := strings.Repeat("x", 600)
	if rec := e.json(e.Alex, "PATCH", docPath(e.AlexDoc, ""), api.PatchRequest{AddTags: []api.SetRef{{Name: long}}}); rec.Code != 400 {
		t.Errorf("overlong tag: %d %s", rec.Code, rec.Body)
	}
}

func ptr[T any](v T) *T { return &v }

func TestDocsDeleteForeverNeedsASingleUseGrant(t *testing.T) {
	e := newDocsEnv(t)
	a := e.addDoc(t, e.Alex, e.AlexCol, "Trashed A", "application/pdf", strings.Repeat("e", 64))
	b := e.addDoc(t, e.Alex, e.AlexCol, "Trashed B", "application/pdf", strings.Repeat("f", 64))
	live := e.addDoc(t, e.Alex, e.AlexCol, "Still live", "application/pdf", strings.Repeat("9", 64))
	e.trashDoc(t, a)
	e.trashDoc(t, b)
	exists := func(id int64) bool { return e.count(t, `SELECT COUNT(*) FROM documents WHERE id = ?`, id) == 1 }
	del := func(id int64, hdr ...string) int {
		return e.call(e.Robin, "DELETE", docPath(id, ""), nil, hdr...).Code
	}

	if code := del(a); code != 403 || !exists(a) {
		t.Fatalf("no grant: %d", code)
	}
	// A grant for another document, or another user, does nothing.
	if code := del(a, e.stepUp(e.Robin, "tok-b", fmt.Sprintf("delete_forever:%d", b))...); code != 403 || !exists(a) {
		t.Fatalf("grant for another document: %d", code)
	}
	if code := del(a, e.stepUp(e.Alex, "tok-alex", fmt.Sprintf("delete_forever:%d", a))...); code != 403 || !exists(a) {
		t.Fatalf("grant of another user: %d", code)
	}
	// A live document is not found, and the grant stays unspent.
	hdr := e.stepUp(e.Robin, "tok-live", fmt.Sprintf("delete_forever:%d", live))
	if code := del(live, hdr...); code != 404 || !exists(live) {
		t.Fatalf("live document: %d", code)
	}
	if err := e.Step.ConsumeStepUp(context.Background(), "tok-live", fakeNonce, e.Robin, fmt.Sprintf("delete_forever:%d", live)); err != nil {
		t.Fatalf("a refused call spent the grant: %v", err)
	}
	hdr = e.stepUp(e.Robin, "tok-a", fmt.Sprintf("delete_forever:%d", a))
	if code := del(a, hdr...); code != 204 || exists(a) {
		t.Fatalf("with grant: %d", code)
	}
	// The same grant cannot be spent again.
	if code := del(b, hdr...); code != 403 || !exists(b) {
		t.Fatalf("reused grant: %d", code)
	}
	// Sam cannot reach Alex's trashed document at all.
	e.Step.issue("tok-sam", e.Sam, fmt.Sprintf("delete_forever:%d", b))
	if code := e.call(e.Sam, "DELETE", docPath(b, ""), nil, StepupHeader, "tok-sam").Code; code != 403 && code != 404 || !exists(b) {
		t.Fatalf("Sam: %d", code)
	}
}

func TestDocsEmptyTrashNeedsAGrantAndCounts(t *testing.T) {
	e := newDocsEnv(t)
	for i, sha := range []string{"1", "2"} {
		e.trashDoc(t, e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprintf("Trashed %d", i), "application/pdf", strings.Repeat(sha, 64)))
	}
	if rec := e.call(e.Robin, "POST", "/api/trash/empty", nil); rec.Code != 403 {
		t.Fatalf("no grant: %d", rec.Code)
	}
	if rec := e.call(e.Robin, "POST", "/api/trash/empty", nil, e.stepUp(e.Robin, "wrong", "delete_forever:1")...); rec.Code != 403 {
		t.Fatalf("grant for another action: %d", rec.Code)
	}
	hdr := e.stepUp(e.Robin, "tok-empty", "empty_trash")
	seen := decodeInto[api.TrashResponse](t, e.call(e.Robin, "GET", "/api/trash", nil)).Seen
	rec := e.json(e.Robin, "POST", "/api/trash/empty", api.EmptyTrashRequest{Seen: seen})
	if rec.Code != 403 {
		t.Fatalf("no grant: %d", rec.Code)
	}
	rec = e.call(e.Robin, "POST", "/api/trash/empty", strings.NewReader(`{"seen":"`+seen+`"}`), hdr...)
	if rec.Code != 200 || decodeInto[api.EmptyTrashResponse](t, rec).Count != 2 {
		t.Fatalf("empty: %d %s", rec.Code, rec.Body)
	}
	if rec := e.call(e.Robin, "POST", "/api/trash/empty", nil, hdr...); rec.Code != 403 {
		t.Fatalf("reused grant: %d", rec.Code)
	}
	if e.count(t, `SELECT COUNT(*) FROM documents WHERE id = ?`, e.AlexDoc) != 1 {
		t.Error("a live document went with the Trash")
	}
}

func TestDocsDeletingForGoodTakesThePagePictures(t *testing.T) {
	e := newDocsEnv(t)
	trashed := func(title, sha string) int64 {
		id := e.addDoc(t, e.Alex, e.AlexCol, title, "application/pdf", sha)
		if err := e.D.Files.CachePage(sha, 1, docsViewVariant, []byte("page")); err != nil {
			t.Fatal(err)
		}
		e.trashDoc(t, id)
		return id
	}
	cached := func(sha string) bool {
		f, err := e.D.Files.OpenCachedPage(sha, 1, docsViewVariant)
		if err != nil {
			return false
		}
		_ = f.Close()
		return true
	}
	single, shared, rest := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)
	one := trashed("One", single)
	trashed("Two", rest)
	trashed("Copy", shared)
	e.addDoc(t, e.Alex, e.AlexCol, "Original", "application/pdf", shared)

	hdr := e.stepUp(e.Robin, "tok-one", fmt.Sprintf("delete_forever:%d", one))
	if rec := e.call(e.Robin, "DELETE", docPath(one, ""), nil, hdr...); rec.Code != 204 {
		t.Fatalf("delete: %d", rec.Code)
	}
	if cached(single) || !cached(rest) {
		t.Fatalf("after deleting one: its pictures %v, another's %v", cached(single), cached(rest))
	}
	seen := decodeInto[api.TrashResponse](t, e.call(e.Robin, "GET", "/api/trash", nil)).Seen
	if rec := e.call(e.Robin, "POST", "/api/trash/empty", strings.NewReader(`{"seen":"`+seen+`"}`), e.stepUp(e.Robin, "tok-all", "empty_trash")...); rec.Code != 200 {
		t.Fatalf("empty: %d %s", rec.Code, rec.Body)
	}
	if cached(rest) || !cached(shared) {
		t.Errorf("after emptying: deleted %v, shared %v", cached(rest), cached(shared))
	}
}

func TestDocsTrashRestoreAndHistory(t *testing.T) {
	e := newDocsEnv(t)
	if rec := e.call(e.Sam, "POST", docPath(e.AlexDoc, "/trash"), nil); rec.Code != 404 {
		t.Fatalf("Sam trashing Alex's: %d", rec.Code)
	}
	e.trashDoc(t, e.AlexDoc)
	if list := decodeInto[api.DocumentsResponse](t, e.call(e.Alex, "GET", "/api/documents", nil)); len(list.Documents) != 0 {
		t.Errorf("trashed document still listed: %+v", list.Documents)
	}
	tr := decodeInto[api.TrashResponse](t, e.call(e.Alex, "GET", "/api/trash", nil))
	if len(tr.Documents) != 1 || tr.Documents[0].ID != e.AlexDoc || tr.Documents[0].MovedBy == "" {
		t.Fatalf("trash: %+v", tr)
	}
	if tr := decodeInto[api.TrashResponse](t, e.call(e.Sam, "GET", "/api/trash", nil)); len(tr.Documents) != 0 {
		t.Errorf("Sam sees Alex's Trash: %+v", tr)
	}
	if rec := e.call(e.Alex, "GET", docPath(e.AlexDoc, "/download"), nil); rec.Code != 404 {
		t.Errorf("download from the Trash: %d", rec.Code)
	}
	if rec := e.call(e.Alex, "POST", docPath(e.AlexDoc, "/restore"), nil); rec.Code != 204 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if list := decodeInto[api.DocumentsResponse](t, e.call(e.Alex, "GET", "/api/documents", nil)); len(list.Documents) != 1 {
		t.Errorf("restored document not listed")
	}
}

func TestDocsBulkTrashReadsNaturallyAndUndoes(t *testing.T) {
	e := newDocsEnv(t)
	other := e.addDoc(t, e.Alex, e.AlexCol, "Second", "application/pdf", strings.Repeat("3", 64))
	rec := e.json(e.Alex, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{e.AlexDoc, other, e.SamDoc}, Op: "trash"})
	res := decodeInto[api.BulkResponse](t, rec)
	if rec.Code != 200 || res.Count != 2 || res.Batch == "" {
		t.Fatalf("bulk trash: %d %+v", rec.Code, res)
	}
	if e.count(t, `SELECT COUNT(*) FROM documents WHERE id = ? AND trashed_at IS NOT NULL`, e.SamDoc) != 0 {
		t.Fatal("bulk trashed Sam's document")
	}
	doc := decodeInto[api.DocumentResponse](t, e.call(e.Alex, "GET", docPath(e.AlexDoc, ""), nil))
	if !doc.InTrash || len(doc.History) == 0 || doc.History[0].What != "Moved to Trash" {
		t.Errorf("history: %+v", doc.History)
	}
	if rec := e.call(e.Sam, "POST", "/api/bulk/"+res.Batch+"/undo", nil); decodeInto[api.BulkResponse](t, rec).Count != 0 {
		t.Errorf("Sam undid Alex's batch: %s", rec.Body)
	}
	if got := decodeInto[api.BulkResponse](t, e.call(e.Alex, "POST", "/api/bulk/"+res.Batch+"/undo", nil)); got.Count != 2 {
		t.Errorf("undo: %+v", got)
	}
}

func TestDocsBulkRerunGoesThroughThePipeline(t *testing.T) {
	e := newDocsEnv(t)
	busy := e.addDoc(t, e.Alex, e.AlexCol, "Reading now", "application/pdf", strings.Repeat("4", 64))
	e.exec(t, `UPDATE documents SET status = 'processing', step = 'text' WHERE id = ?`, busy)
	rec := e.json(e.Alex, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{e.AlexDoc, busy, e.SamDoc}, Op: "rerun", What: "classify"})
	if res := decodeInto[api.BulkResponse](t, rec); rec.Code != 200 || res.Count != 1 {
		t.Fatalf("rerun: %d %s", rec.Code, rec.Body)
	}
	if want := []rerunCall{{e.AlexDoc, "classify"}}; !slices.Equal(e.Rerun.calls, want) {
		t.Errorf("pipeline calls: %+v", e.Rerun.calls)
	}
	for name, req := range map[string]api.BulkRequest{
		"bad what": {IDs: []int64{e.AlexDoc}, Op: "rerun", What: "everything"},
		"no ids":   {Op: "rerun", What: "text"},
		"over cap": {IDs: make([]int64, limits.WebBulkCap+1), Op: "add_tag", Value: &api.SetRef{Name: "x"}},
	} {
		if rec := e.json(e.Alex, "POST", "/api/bulk", req); rec.Code != 400 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	// A reader without edit permission cannot rerun.
	e.exec(t, `UPDATE groups SET perms = ? WHERE name = ?`, int64(authz.View), "Sam group")
	if rec := e.json(e.Sam, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{e.SamDoc}, Op: "rerun", What: "text"}); rec.Code != 403 {
		t.Errorf("rerun without edit: %d", rec.Code)
	}
}

func TestDocsRerunOfADocumentWithARunningJobIsBusy(t *testing.T) {
	e := newDocsEnv(t)
	e.Rerun.busy = map[int64]bool{e.AlexDoc: true}
	rec := e.json(e.Alex, "POST", docPath(e.AlexDoc, "/rerun"), api.RerunRequest{What: "text"})
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "try again shortly") {
		t.Errorf("single rerun of a busy document: %d %s", rec.Code, rec.Body)
	}
	rec = e.json(e.Alex, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "rerun", What: "text"})
	if res := decodeInto[api.BulkResponse](t, rec); rec.Code != 200 || res.Count != 0 {
		t.Errorf("bulk rerun of a busy document: %d %s", rec.Code, rec.Body)
	}
}

func TestDocsSingleRerun(t *testing.T) {
	e := newDocsEnv(t)
	if rec := e.json(e.Alex, "POST", docPath(e.AlexDoc, "/rerun"), api.RerunRequest{What: "text"}); rec.Code != 200 {
		t.Fatalf("rerun: %d %s", rec.Code, rec.Body)
	}
	if len(e.Rerun.calls) != 1 {
		t.Fatalf("calls: %+v", e.Rerun.calls)
	}
	if rec := e.json(e.Alex, "POST", docPath(e.AlexDoc, "/rerun"), api.RerunRequest{What: "bogus"}); rec.Code != 400 {
		t.Errorf("bad what: %d", rec.Code)
	}
	if len(e.Rerun.calls) != 1 {
		t.Errorf("a refused rerun reached the pipeline: %+v", e.Rerun.calls)
	}
}

func TestDocsConfirmClearsNeedsALook(t *testing.T) {
	e := newDocsEnv(t)
	doubt := func(id int64) {
		e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Two dates' WHERE id = ?`, id)
	}
	confirm := func(user, id int64) *httptest.ResponseRecorder {
		return e.call(user, "POST", docPath(id, "/confirm"), nil)
	}
	doubt(e.AlexDoc)
	e.exec(t, `INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (?, 'ocr', 1, 1)`, e.AlexDoc)
	if rec := confirm(e.Alex, e.AlexDoc); rec.Code != 400 || !strings.Contains(rec.Body.String(), "still being read") {
		t.Errorf("unread document: %d %s", rec.Code, rec.Body)
	}
	e.exec(t, `DELETE FROM jobs WHERE document_id = ?`, e.AlexDoc)
	e.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, 'Dear Alex', 'layer')`, e.AlexDoc)
	rec := confirm(e.Alex, e.AlexDoc)
	if rec.Code != 200 {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	doc := decodeInto[api.DocumentResponse](t, rec)
	if doc.Status != "ready" || doc.Reason != "" || len(doc.History) != 1 || doc.History[0].Field != "confirmed" || doc.History[0].Who != "Alex" {
		t.Errorf("confirmed: %+v", doc)
	}
	if rec := confirm(e.Alex, e.AlexDoc); rec.Code != 400 || !strings.Contains(rec.Body.String(), "does not need a look") {
		t.Errorf("second confirm: %d %s", rec.Code, rec.Body)
	}
	doubt(e.AlexDoc)
	e.trashDoc(t, e.AlexDoc)
	if rec := confirm(e.Alex, e.AlexDoc); rec.Code != 404 {
		t.Errorf("trashed: %d", rec.Code)
	}
	doubt(e.SamDoc)
	e.exec(t, `UPDATE groups SET perms = ? WHERE name = ?`, int64(authz.View), "Sam group")
	if rec := confirm(e.Sam, e.SamDoc); rec.Code != 403 {
		t.Errorf("without edit: %d", rec.Code)
	}
}

func TestDocsPagesInTheTrashAreForThoseWhoMaySeeIt(t *testing.T) {
	e := newDocsEnv(t)
	sha := strings.Repeat("7", 64)
	id := e.addDoc(t, e.Alex, e.AlexCol, "Old receipt", "application/pdf", sha)
	if err := e.D.Files.CachePage(sha, 1, docsViewVariant, []byte("page")); err != nil {
		t.Fatal(err)
	}
	e.trashDoc(t, id)
	page := func(user int64) int { return e.call(user, "GET", docPath(id, "/pages/1"), nil).Code }
	if code := page(e.Robin); code != 200 {
		t.Errorf("who may see the Trash: %d", code)
	}
	e.exec(t, `UPDATE groups SET perms = ? WHERE name = ?`, int64(authz.View), "Robin group")
	if code := page(e.Robin); code != 404 {
		t.Errorf("who may not: %d", code)
	}
	e.exec(t, `DELETE FROM documents WHERE id = ?`, id)
	if code := page(e.Alex); code != 404 {
		t.Errorf("purged: %d", code)
	}
}

func TestDocsPageJPEGIsScoped(t *testing.T) {
	e := newDocsEnv(t)
	sha := strings.Repeat("8", 64)
	id := e.addDoc(t, e.Alex, e.AlexCol, "Receipt", "application/pdf", sha)
	if err := e.D.Files.CachePage(sha, 1, docsPlainVariant, []byte("page")); err != nil {
		t.Fatal(err)
	}
	alex := authz.Principal{UserID: e.Alex, Perms: authz.View, Collections: []int64{e.AlexCol}}
	if got, err := e.D.PageJPEG(context.Background(), alex, id, 1); err != nil || string(got) != "page" {
		t.Errorf("own page: %q %v", got, err)
	}
	for name, c := range map[string]struct {
		p authz.Principal
		n int
	}{"someone else": {authz.Principal{UserID: e.Sam, Perms: authz.View}, 1}, "page zero": {alex, 0}, "past the last": {alex, 2}} {
		if _, err := e.D.PageJPEG(context.Background(), c.p, id, c.n); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func upload(e *docsEnv, user int64, parts ...[2]string) *httptest.ResponseRecorder {
	body, ct := multipartBody(parts...)
	return e.call(user, "POST", "/api/documents", body, "Content-Type", ct)
}

const pdfBytes = "%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n"

func TestDocsUploadStoresAndSpotsDuplicates(t *testing.T) {
	e := newDocsEnv(t)
	rec := upload(e, e.Alex, [2]string{"bill.pdf", pdfBytes + "one"}, [2]string{"again.pdf", pdfBytes + "one"})
	if rec.Code != 200 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	files := decodeInto[api.UploadResponse](t, rec).Results
	if len(files) != 2 || files[0].DocumentID == 0 || files[0].Duplicate || !files[1].Duplicate || files[1].DocumentID != files[0].DocumentID {
		t.Fatalf("files: %+v", files)
	}
	got := decodeInto[api.DocumentResponse](t, e.call(e.Alex, "GET", docPath(files[0].DocumentID, ""), nil))
	if got.Status != "processing" || got.File.Name != "bill.pdf" {
		t.Errorf("new document: %+v", got.DocumentRow)
	}
	// Sam cannot see it, so his upload of the same file is a new document, not a duplicate of Alex's.
	e.exec(t, `UPDATE collections SET is_default = 0`)
	e.exec(t, `UPDATE collections SET is_default = 1 WHERE id = ?`, e.SamCol)
	if f := decodeInto[api.UploadResponse](t, upload(e, e.Sam, [2]string{"bill.pdf", pdfBytes + "one"})).Results; len(f) != 1 || f[0].DocumentID == 0 || f[0].Duplicate {
		t.Errorf("Sam's copy: %+v", f)
	}
}

func TestDocsUploadRefusals(t *testing.T) {
	e := newDocsEnv(t)
	before := e.count(t, `SELECT COUNT(*) FROM documents`)
	if rec := upload(e, e.Alex); rec.Code != 400 {
		t.Errorf("no files: %d", rec.Code)
	}
	if rec := e.call(e.Alex, "POST", "/api/documents", strings.NewReader("{}"), "Content-Type", "application/json"); rec.Code != 400 {
		t.Errorf("not multipart: %d", rec.Code)
	}
	e.exec(t, `UPDATE groups SET perms = ? WHERE name = ?`, int64(authz.View), "Sam group")
	if rec := upload(e, e.Sam, [2]string{"bill.pdf", pdfBytes}); rec.Code != 403 {
		t.Errorf("without upload permission: %d", rec.Code)
	}
	if after := e.count(t, `SELECT COUNT(*) FROM documents`); after != before {
		t.Errorf("a refused upload made %d documents", after-before)
	}
}

// countingZeros yields n zero bytes and counts what was read from it.
type countingZeros struct{ left, read int64 }

func (z *countingZeros) Read(p []byte) (int, error) {
	if z.left == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), z.left)
	clear(p[:n])
	z.left -= n
	z.read += n
	return int(n), nil
}

func TestDocsUploadStopsReadingAtTheSizeLimit(t *testing.T) {
	e := newDocsEnv(t)
	const slack = 16 << 20
	zeros := &countingZeros{left: limits.MaxUploadBytes + 4*slack}
	prefix := "--B\r\nContent-Disposition: form-data; name=\"files\"; filename=\"big.pdf\"\r\nContent-Type: application/pdf\r\n\r\n" + pdfBytes
	body := io.MultiReader(strings.NewReader(prefix), zeros, strings.NewReader("\r\n--B--\r\n"))
	rec := e.call(e.Alex, "POST", "/api/documents", body, "Content-Type", "multipart/form-data; boundary=B")
	if res := decodeInto[api.UploadResponse](t, rec).Results; rec.Code != 200 || len(res) != 1 || res[0].Error == "" {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
	if zeros.read > limits.MaxUploadBytes+slack {
		t.Errorf("read %d bytes after the limit: the file was not streamed", zeros.read-limits.MaxUploadBytes)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM documents WHERE filename = 'big.pdf'`); n != 0 {
		t.Errorf("%d documents made", n)
	}
	var left []string
	_ = filepath.WalkDir(e.Dir, func(p string, d os.DirEntry, _ error) error {
		if !d.IsDir() {
			left = append(left, p)
		}
		return nil
	})
	if len(left) != 0 {
		t.Errorf("files left on disk: %v", left)
	}
}

func pngBytes() []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 8, 6)))
	return b.Bytes()
}

func TestDocsPageImageAndDownload(t *testing.T) {
	e := newDocsEnv(t)
	data := pngBytes()
	sha, _, err := e.D.Files.Put(context.Background(), bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	id := e.addDoc(t, e.Alex, e.AlexCol, "Photo of a receipt", "image/png", sha)
	e.exec(t, `UPDATE documents SET filename = 'receipt, "1".png' WHERE id = ?`, id)

	rec := e.call(e.Alex, "GET", docPath(id, "/pages/1"), nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" || !bytes.HasPrefix(rec.Body.Bytes(), []byte{0xff, 0xd8}) {
		t.Fatalf("page: %d %s %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Bytes()[:min(8, rec.Body.Len())])
	}
	etag := rec.Header().Get("ETag")
	if _, err := e.D.Files.OpenCachedPage(sha, 1, docsViewVariant); err != nil {
		t.Errorf("page not cached: %v", err)
	}
	if again := e.call(e.Alex, "GET", docPath(id, "/pages/1"), nil, "If-None-Match", etag); again.Code != http.StatusNotModified {
		t.Errorf("revalidation: %d", again.Code)
	}
	for name, path := range map[string]string{"past the last": "/pages/2", "page zero": "/pages/0", "not a number": "/pages/x"} {
		if rec := e.call(e.Alex, "GET", docPath(id, path), nil); rec.Code != 404 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if rec := e.call(e.Sam, "GET", docPath(id, "/pages/1"), nil); rec.Code != 404 {
		t.Errorf("Sam's page: %d", rec.Code)
	}

	dl := e.call(e.Alex, "GET", docPath(id, "/download"), nil)
	if dl.Code != 200 || !bytes.Equal(dl.Body.Bytes(), data) {
		t.Fatalf("download: %d", dl.Code)
	}
	if cd := dl.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || strings.Contains(cd, "\n") {
		t.Errorf("disposition %q", cd)
	}
	if dl.Header().Get("X-Content-Type-Options") != "nosniff" || dl.Header().Get("Content-Type") != "image/png" {
		t.Errorf("headers: %v", dl.Header())
	}
}

func TestDocsPageText(t *testing.T) {
	e := newDocsEnv(t)
	text := "Your electricity bill is due on Friday"
	e.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, ?, 'layer')`, e.AlexDoc, text)
	e.exec(t, `UPDATE documents SET pages = 1 WHERE id = ?`, e.AlexDoc)
	ctx := context.Background()
	if err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		return search.IndexPages(ctx, tx, e.AlexDoc, []search.PageText{{Page: 1, Text: text}})
	}); err != nil {
		t.Fatal(err)
	}
	got := decodeInto[api.TextResponse](t, e.call(e.Alex, "GET", docPath(e.AlexDoc, "/text?page=1&q=bill"), nil))
	if got.Text != text || len(got.Ranges) != 1 || string([]rune(got.Text)[got.Ranges[0][0]:got.Ranges[0][1]]) != "bill" {
		t.Errorf("highlight: %+v", got)
	}
	if got := decodeInto[api.TextResponse](t, e.call(e.Alex, "GET", docPath(e.AlexDoc, "/text"), nil)); got.Text != text || len(got.Ranges) != 0 {
		t.Errorf("plain: %+v", got)
	}
	if rec := e.call(e.Alex, "GET", docPath(e.AlexDoc, "/text?page=2"), nil); rec.Code != 404 {
		t.Errorf("page 2: %d", rec.Code)
	}
	if rec := e.call(e.Alex, "GET", docPath(e.AlexDoc, "/text?page=x"), nil); rec.Code != 400 {
		t.Errorf("bad page: %d", rec.Code)
	}
}

func TestDocsValues(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `INSERT INTO senders (id, name) VALUES (1, 'Acme Energy'), (2, 'Zed Water')`)
	e.exec(t, `UPDATE documents SET sender_id = 1 WHERE id = ?`, e.AlexDoc)
	e.exec(t, `UPDATE documents SET sender_id = 2 WHERE id = ?`, e.SamDoc)
	vals := func(user int64, path string) api.ValuesResponse {
		rec := e.call(user, "GET", path, nil)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return decodeInto[api.ValuesResponse](t, rec)
	}
	if v := vals(e.Alex, "/api/values/sender?q=acme"); v.Kind != "sender" || len(v.Values) != 1 || v.Values[0].Name != "Acme Energy" || v.Values[0].Count != 1 {
		t.Errorf("sender: %+v", v)
	}
	if v := vals(e.Sam, "/api/values/sender"); len(v.Values) != 1 || v.Values[0].Name != "Zed Water" {
		t.Errorf("Sam's senders: %+v", v)
	}
	if v := vals(e.Sam, "/api/values/collection"); len(v.Values) != 1 || v.Values[0].ID != e.SamCol {
		t.Errorf("Sam's collections: %+v", v)
	}
	if rec := e.call(e.Alex, "GET", "/api/values/colour", nil); rec.Code != 404 {
		t.Errorf("unknown kind: %d", rec.Code)
	}
}

func TestDocsActivity(t *testing.T) {
	e := newDocsEnv(t)
	e.D.Warnings = func(context.Context, authz.Principal) []api.HealthPart {
		return []api.HealthPart{{Key: "email", Title: "Email", State: "bad", Summary: "refused", Link: "#/settings/email"}}
	}
	busy := e.addDoc(t, e.Alex, e.AlexCol, "Reading now", "application/pdf", strings.Repeat("5", 64))
	e.exec(t, `UPDATE documents SET status = 'processing', step = 'text' WHERE id = ?`, busy)
	got := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
	if len(got.Processing) != 1 || got.Processing[0].ID != busy || len(got.Lately.Entries) != 1 || got.Lately.Entries[0].Document.ID != e.AlexDoc {
		t.Errorf("activity: %+v", got)
	}
	if len(got.Warnings) != 1 {
		t.Errorf("warnings: %+v", got)
	}
	if sam := decodeInto[api.ActivityResponse](t, e.call(e.Sam, "GET", "/api/activity", nil)); len(sam.Held) != 0 {
		t.Errorf("held mail shown to a non-admin: %+v", sam.Held)
	}
	grantEverything(t, e.sweepFixture, e.Alex)
	if held := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil)).Held; len(held) != 1 || held[0].From != "bills@example.com" {
		t.Errorf("held mail: %+v", held)
	}
	if rec := e.json(e.Alex, "POST", "/api/held/7/accept", api.AcceptHeldRequest{UserID: e.Sam}); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"documents_filed":1}` {
		t.Errorf("accept: %d %s", rec.Code, rec.Body)
	}
	if rec := e.call(e.Alex, "POST", "/api/held/7/drop", nil); rec.Code != 200 {
		t.Errorf("drop: %d", rec.Code)
	}
	if !slices.Equal(e.Held.accepted, []int64{7}) || !slices.Equal(e.Held.dropped, []int64{7}) {
		t.Errorf("held calls: %+v", e.Held)
	}
	if rec := e.json(e.Alex, "POST", "/api/held/7/accept", api.AcceptHeldRequest{}); rec.Code != 400 {
		t.Errorf("accept without a user: %d", rec.Code)
	}
	if rec := e.json(e.Alex, "POST", "/api/held/7/accept", api.AcceptHeldRequest{UserID: noSuchUser}); rec.Code != 400 {
		t.Errorf("accept for an unknown user: %d, want 400", rec.Code)
	}
}

func TestDocsRefuseStateChangesWithoutTheForgeryHeader(t *testing.T) {
	e := newDocsEnv(t)
	for _, c := range []struct{ method, path string }{
		{"PATCH", docPath(e.AlexDoc, "")}, {"POST", docPath(e.AlexDoc, "/trash")}, {"POST", "/api/bulk"},
		{"POST", "/api/documents"}, {"DELETE", docPath(e.AlexDoc, "")}, {"POST", "/api/trash/empty"},
	} {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(`{"ids":[1],"op":"trash"}`))
		r.AddCookie(e.AlexCookie)
		rec := httptest.NewRecorder()
		e.H.ServeHTTP(rec, r)
		if rec.Code != 403 {
			t.Errorf("%s %s: %d", c.method, c.path, rec.Code)
		}
	}
	if e.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`) != 0 {
		t.Error("a forged request trashed a document")
	}
}

func TestDocsMissingOriginalAnswersFileMissingNotAServerError(t *testing.T) {
	e := newDocsEnv(t)
	sha := strings.Repeat("ab", 32) // a document row whose blob was never stored
	id := e.addDoc(t, e.Alex, e.AlexCol, "Lost receipt", "image/png", sha)
	for _, path := range []string{"/download", "/pages/1"} {
		rec := e.call(e.Alex, "GET", docPath(id, path), nil)
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), "missing") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestArrivalsAndActivityCarryTrueTotals(t *testing.T) {
	e := newDocsEnv(t)
	for i := range 55 {
		id := e.addDoc(t, e.Alex, e.AlexCol, "Waiting", "application/pdf", fmt.Sprintf("%064d", i+1))
		e.exec(t, `UPDATE documents SET status = 'processing', step = 'text' WHERE id = ?`, id)
	}
	arr := decodeInto[api.ArrivalsResponse](t, e.call(e.Alex, "GET", "/api/arrivals", nil))
	act := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil))
	if arr.ProcessingTotal != 55 || act.ProcessingTotal != 55 || len(arr.Processing) >= 55 {
		t.Errorf("totals: arrivals %d (%d rows), activity %d", arr.ProcessingTotal, len(arr.Processing), act.ProcessingTotal)
	}
}

func TestReviewMarksWhereAValueStandsOnAPDF(t *testing.T) {
	e := newDocsEnv(t)
	data := []byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n" +
		"3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Contents 4 0 R/Resources<</Font<</F1 5 0 R>>>>>>endobj\n" +
		"4 0 obj<</Length 44>>stream\nBT /F1 18 Tf 50 700 Td (Water bill) Tj ET\nendstream endobj\n" +
		"5 0 obj<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n")
	sha, _, err := e.D.Files.Put(context.Background(), bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'retry', doubt = 1, title = 'Water bill', sha256 = ?,
		doubts = '[{"field":"title","why":"cut off","printed":"Water bill"}]' WHERE id = ?`, sha, e.AlexDoc)
	e.exec(t, `INSERT OR REPLACE INTO pages (document_id, page, text, source) VALUES (?, 1, 'Water bill', 'ai')`, e.AlexDoc)
	var r api.ReviewResponse
	rec := e.call(e.Alex, "GET", alexDocPath(e.sweepFixture, "/review"), nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || len(r.Doubts) != 1 || r.Doubts[0].Guess == nil {
		t.Fatalf("review: %d %s", rec.Code, rec.Body)
	}
	// The file's own words place the value, so it is not told as a scan's.
	if g := r.Doubts[0].Guess; g.Box == nil || g.Box.W <= 0 || g.Box.Y > 0.2 || g.Place != "" {
		t.Errorf("box = %+v, place %q", g.Box, g.Place)
	}
}

func TestDocsAnswersAreRefusedWhenWhatWasSeenHasChanged(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Two dates', doc_date = '2025-06-12' WHERE id = ?`, e.AlexDoc)
	rec := e.call(e.Alex, "PATCH", docPath(e.AlexDoc, ""), strings.NewReader(`{"date":"2025-06-03","confirm":true,"seen":{"date":"2025-01-01"}}`))
	var out struct {
		Document api.DocumentResponse `json:"document"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 409 {
		t.Fatalf("stale answer: %d %s", rec.Code, rec.Body)
	}
	if out.Document.Date != "2025-06-12" || out.Document.Status != "needs" || len(out.Document.History) != 0 {
		t.Errorf("changed all the same: %+v", out.Document)
	}
}

func TestDocsAnswerAndConfirmationAreSavedTogetherOrNotAtAll(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Two dates', title = 'Old' WHERE id = ?`, e.AlexDoc)
	e.exec(t, `INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (?, 'ocr', 1, 1)`, e.AlexDoc)
	const answer = `{"title":"New","confirm":true,"seen":{"title":"Old"}}`
	rec := e.call(e.Alex, "PATCH", docPath(e.AlexDoc, ""), strings.NewReader(answer))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "still being read") {
		t.Fatalf("unread document: %d %s", rec.Code, rec.Body)
	}
	doc := decodeInto[api.DocumentResponse](t, e.call(e.Alex, "GET", docPath(e.AlexDoc, ""), nil))
	if doc.Title != "Old" || len(doc.History) != 0 {
		t.Errorf("half saved: %+v", doc)
	}
	e.exec(t, `DELETE FROM jobs WHERE document_id = ?`, e.AlexDoc)
	rec = e.call(e.Alex, "PATCH", docPath(e.AlexDoc, ""), strings.NewReader(answer))
	doc = decodeInto[api.DocumentResponse](t, rec)
	if rec.Code != 200 || doc.Title != "New" || doc.Status != "ready" || len(doc.History) != 2 {
		t.Errorf("saved: %d %+v", rec.Code, doc)
	}
}

func TestDocsNoDateAnswerSettlesADocumentWaitingForOne(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'date', doc_date = NULL WHERE id = ?`, e.AlexDoc)
	rec := e.call(e.Alex, "PATCH", docPath(e.AlexDoc, ""), strings.NewReader(`{"date":"","confirm":true,"seen":{"date":""}}`))
	if doc := decodeInto[api.DocumentResponse](t, rec); rec.Code != 200 || doc.Status != "ready" || len(doc.History) == 0 {
		t.Errorf("no date: %d %s", rec.Code, rec.Body)
	}
}

func TestDocsAnAnswerToADocumentSettledMeanwhileIsRefused(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE documents SET status = 'ready', title = 'Theirs' WHERE id = ?`, e.AlexDoc)
	rec := e.call(e.Alex, "PATCH", docPath(e.AlexDoc, ""), strings.NewReader(`{"title":"Mine","confirm":true,"seen":{"title":"Theirs"}}`))
	if rec.Code != 409 {
		t.Fatalf("answered a settled document: %d %s", rec.Code, rec.Body)
	}
	doc := decodeInto[api.DocumentResponse](t, e.call(e.Alex, "GET", docPath(e.AlexDoc, ""), nil))
	if doc.Title != "Theirs" || len(doc.History) != 0 {
		t.Errorf("changed all the same: %+v", doc)
	}
}

func TestDocsBulkRerunSaysWhatItSkipped(t *testing.T) {
	e := newDocsEnv(t)
	busy := e.addDoc(t, e.Alex, e.AlexCol, "Reading now", "application/pdf", strings.Repeat("4", 64))
	e.exec(t, `UPDATE documents SET status = 'processing', step = 'text' WHERE id = ?`, busy)
	binned := e.addDoc(t, e.Alex, e.AlexCol, "Binned", "application/pdf", strings.Repeat("5", 64))
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, binned)
	// Sam's document, made busy, and one that does not exist are neither counted nor named.
	e.exec(t, `UPDATE documents SET status = 'processing', step = 'text' WHERE id = ?`, e.SamDoc)
	rec := e.json(e.Alex, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{busy, binned, e.SamDoc, 999999}, Op: "rerun", What: "text"})
	res := decodeInto[api.BulkResponse](t, rec)
	want := []api.SkippedDocument{{ID: busy, Why: "being read already"}, {ID: binned, Why: "in Trash"}}
	if rec.Code != 200 || res.Count != 0 || !slices.Equal(res.Skipped, want) {
		t.Errorf("rerun: %d %s", rec.Code, rec.Body)
	}
}

// A household may have more accounts than one list carries, so those of one sender are asked for by name.
func TestTheAccountsOfOneSenderAreListedHoweverManyThereAre(t *testing.T) {
	e := newAttrEnv(t)
	e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = 'account'`)
	e.exec(t, `INSERT INTO senders (id, name) VALUES (1, 'Acme Energy'), (2, 'Globex Water')`)
	for i := range docsValuesLimit + 1 {
		doc := e.addDoc(t, e.Alex, e.AlexCol, "Bill", "application/pdf", fmt.Sprintf("%064d", i))
		sender := 1
		if i == docsValuesLimit {
			sender = 2
		}
		e.exec(t, `UPDATE documents SET sender_id = ? WHERE id = ?`, sender, doc)
		e.exec(t, `INSERT INTO attribute_values (id, attribute_id, name) SELECT ?, id, ? FROM attributes WHERE key = 'account'`, 9000+i, fmt.Sprintf("Flat %d", i))
		e.exec(t, `INSERT INTO attribute_ids (attribute_id, value_id, shown, norm) SELECT id, ?, ?, ? FROM attributes WHERE key = 'account'`,
			9000+i, fmt.Sprintf("ID%03d", i), fmt.Sprintf("ID%03d", i))
		e.exec(t, `INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) SELECT ?, id, ?, 1, ? FROM attributes WHERE key = 'account'`,
			doc, 9000+i, fmt.Sprintf("ID%03d", i))
	}
	ids := func(who int64, query string) (out []string) {
		t.Helper()
		rec := e.call(who, "GET", "/api/values/account"+query, nil)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
		for _, v := range decodeInto[api.ValuesResponse](t, rec).Values {
			out = append(out, v.IDs...)
		}
		return out
	}
	last := fmt.Sprintf("ID%03d", docsValuesLimit)
	if got := ids(e.Alex, "?of=Globex+Water"); !slices.Equal(got, []string{last}) {
		t.Errorf("of the second sender: %v", got)
	}
	if got := ids(e.Alex, "?of=Acme+Energy"); len(got) != docsValuesLimit {
		t.Errorf("of the first sender: %d", len(got))
	}
	if got := ids(e.Alex, ""); len(got) != docsValuesLimit {
		t.Errorf("with no sender named: %d", len(got))
	}
	// Somebody who sees none of those documents is told of none.
	if got := ids(e.Sam, "?of=Globex+Water"); len(got) != 0 {
		t.Errorf("Sam: %v", got)
	}
}
