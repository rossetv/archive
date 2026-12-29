package web

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestARefusedUndoSaysWhy(t *testing.T) {
	e := newDocsEnv(t)
	doc := e.addDoc(t, e.Alex, e.AlexCol, "Water bill", "application/pdf", fmt.Sprintf("%064d", 1))
	e.json(e.Alex, "PATCH", fmt.Sprintf("/api/documents/%d", doc), json.RawMessage(`{"title":"Water bill May"}`))
	e.json(e.Alex, "PATCH", fmt.Sprintf("/api/documents/%d", doc), json.RawMessage(`{"title":"Water bill June"}`))
	first := e.count(t, `SELECT MIN(id) FROM history WHERE document_id = ? AND field = 'title'`, doc)
	refused := func(want string) {
		t.Helper()
		rec := e.call(e.Alex, "POST", fmt.Sprintf("/api/history/%d/undo", first), nil)
		if got := rec.Body.String(); rec.Code != 400 || got != `{"error":"`+want+`"}`+"\n" {
			t.Errorf("%d %q, want %q", rec.Code, got, want)
		}
	}
	refused("This was changed again later.")
	e.exec(t, `UPDATE history SET undone_at = at WHERE id = ?`, first)
	refused("This has been undone already.")
}
