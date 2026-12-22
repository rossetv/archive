package web

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestNoDateRouteSettlesAndUndoes(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'date', reason = 'No date found' WHERE id = ?`, e.AlexDoc)
	rec := e.call(e.Alex, "POST", docPath(e.AlexDoc, "/no-date"), nil)
	doc := decodeInto[api.DocumentResponse](t, rec)
	if rec.Code != 200 || doc.Status != "ready" || len(doc.History) == 0 || !doc.History[0].CanUndo {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec = e.call(e.Alex, "POST", docPath(e.AlexDoc, "/no-date"), nil); rec.Code != 400 {
		t.Errorf("a settled document: %d", rec.Code)
	}
	if rec = e.call(e.Sam, "POST", docPath(e.AlexDoc, "/no-date"), nil); rec.Code != 404 {
		t.Errorf("another household: %d", rec.Code)
	}
}

func TestBulkRerunSaysItCannotBeUndone(t *testing.T) {
	e := newDocsEnv(t)
	rec := e.json(e.Alex, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "rerun", What: "classify"})
	if res := decodeInto[map[string]any](t, rec); res["undoable"] != false {
		t.Errorf("%s", rec.Body)
	}
	rec = e.json(e.Alex, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{e.AlexDoc}, Op: "trash"})
	if res := decodeInto[map[string]any](t, rec); res["undoable"] != nil {
		t.Errorf("a batch that can be undone says so: %s", rec.Body)
	}
}

func TestTrashListCarriesTheTrueTotal(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE documents SET trashed_at = 5 WHERE id = ?`, e.AlexDoc)
	rec := e.call(e.Alex, "GET", "/api/trash", nil)
	if got := decodeInto[api.TrashResponse](t, rec); got.Total != 1 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
