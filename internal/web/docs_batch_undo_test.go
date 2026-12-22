package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestBatchUndoSaysWhatItLeftAndNamesNothingHidden(t *testing.T) {
	e := newDocsEnv(t)
	other := e.addDoc(t, e.Alex, e.AlexCol, "Payslip", "application/pdf", strings.Repeat("c", 64))
	rec := e.json(e.Alex, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{e.AlexDoc, other}, Op: "add_tag", Value: &api.SetRef{Name: "tax"}})
	batch := decodeInto[api.BulkResponse](t, rec).Batch
	if rec := e.json(e.Alex, "PATCH", docPath(other, ""), api.PatchRequest{AddTags: []api.SetRef{{Name: "work"}}}); rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	undo := "/api/bulk/" + batch + "/undo"
	if got := e.call(e.Sam, "POST", undo, nil).Body.String(); strings.Contains(got, "skipped") || !strings.Contains(got, `"count":0`) {
		t.Errorf("Sam, who sees neither document: %s", got)
	}
	want := fmt.Sprintf(`"count":1,"skipped":[{"id":%d,"why":"a later change replaced this one"}]`, other)
	if got := e.call(e.Alex, "POST", undo, nil).Body.String(); !strings.Contains(got, want) {
		t.Errorf("Alex: %s, want %s", got, want)
	}
}
