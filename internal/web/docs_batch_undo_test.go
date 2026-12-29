package web

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/taxonomy"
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

func TestBatchUndoLeavesOutTheDocumentItIsToldTo(t *testing.T) {
	e := newDocsEnv(t)
	other := e.addDoc(t, e.Alex, e.AlexCol, "Payslip", "application/pdf", strings.Repeat("c", 64))
	rec := e.json(e.Alex, "POST", "/api/bulk", api.BulkRequest{IDs: []int64{e.AlexDoc, other}, Op: "add_tag", Value: &api.SetRef{Name: "tax"}})
	undo := "/api/bulk/" + decodeInto[api.BulkResponse](t, rec).Batch + "/undo"
	for _, bad := range []string{"x", "0", ""} {
		if rec := e.call(e.Alex, "POST", undo+"?except="+bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("except=%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	rec = e.call(e.Alex, "POST", undo+"?except="+fmt.Sprint(other), nil)
	if got := rec.Body.String(); !strings.Contains(got, `"count":1`) || strings.Contains(got, "skipped") {
		t.Errorf("without the other: %s", got)
	}
	if got := e.call(e.Alex, "POST", undo, nil).Body.String(); !strings.Contains(got, `"count":1`) {
		t.Errorf("the other was not left out: %s", got)
	}
}

// Undoing a bulk edit needs only the right to edit; a change to a list is not one.
func TestUndoOfABulkEditRefusesAChangeToAList(t *testing.T) {
	e := newDocsEnv(t)
	e.json(e.Alex, "PATCH", docPath(e.AlexDoc, ""), api.PatchRequest{Sender: &api.SetRef{Name: "Acme"}})
	lists := &taxonomy.Service{DB: e.DB}
	p := authz.Principal{UserID: e.Alex, Perms: authz.View | authz.ManageSettings, AllCollections: true}
	var id int64
	if err := e.DB.R.QueryRow(`SELECT id FROM senders WHERE name = 'Acme'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := lists.Delete(context.Background(), p, taxonomy.Sender, id); err != nil {
		t.Fatal(err)
	}
	changes, err := lists.Changes(context.Background(), p, false, 1)
	if err != nil || len(changes) != 1 {
		t.Fatalf("changes: %v %v", changes, err)
	}
	rec := e.call(e.Alex, "POST", "/api/bulk/"+changes[0].Batch+"/undo", nil)
	var sender sql.NullInt64
	if err := e.DB.R.QueryRow(`SELECT sender_id FROM documents WHERE id = ?`, e.AlexDoc).Scan(&sender); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusBadRequest || sender.Valid {
		t.Errorf("undo: %d %s, sender %v", rec.Code, rec.Body, sender)
	}
}
