package web

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestDocsUndoThatHidesTheDocumentAnswersWithoutIt(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addDoc(t, e.Alex, e.AlexCol, "Payslip", "application/pdf", strings.Repeat("c", 64))
	if err := e.DB.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'ai', 'payslips', ?)`, e.AlexCol); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE documents SET awaiting_rules = 1 WHERE id = ?`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rec := e.json(e.Alex, "PATCH", docPath(id, ""), api.PatchRequest{Collection: &e.AlexCol})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	hid := decodeInto[api.DocumentResponse](t, rec).History[0].ID
	rec = e.call(e.Robin, "POST", fmt.Sprintf("/api/history/%d/undo", hid), nil)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Errorf("undo: %d %s", rec.Code, rec.Body)
	}
}
