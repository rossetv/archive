package mcp

import (
	"encoding/json"
	"testing"
)

func batchOf(t *testing.T, text string) string {
	t.Helper()
	var out struct {
		Batch string `json:"batch"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.Batch == "" {
		t.Fatalf("no batch: %s", text)
	}
	return out.Batch
}

func TestOneEditOrTrashCallMakesOneBatch(t *testing.T) {
	f := newFixture(t)
	cs := dial(t, f.serve(t), "alex-token", nil)
	text, isErr := call(t, cs, "edit_document", m{"id": f.AlexDoc, "title": "New title", "note": "new note"})
	batch := batchOf(t, text)
	if n := f.count(t, `SELECT COUNT(*) FROM history WHERE batch = ?`, batch); isErr || n != 2 {
		t.Errorf("edit: %d entries in the batch: %s", n, text)
	}
	text, isErr = call(t, cs, "move_to_trash", m{"id": f.AlexDoc})
	batch = batchOf(t, text)
	if n := f.count(t, `SELECT COUNT(*) FROM history WHERE batch = ? AND field = 'trash'`, batch); isErr || n != 1 {
		t.Errorf("trash: %d entries in the batch: %s", n, text)
	}
}

func TestARestoreIsRecorded(t *testing.T) {
	f := newFixture(t)
	cs := dial(t, f.serve(t), "alex-token", nil)
	call(t, cs, "move_to_trash", m{"id": f.AlexDoc})
	if text, isErr := call(t, cs, "restore_from_trash", m{"id": f.AlexDoc}); isErr {
		t.Fatal(text)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM history WHERE field = 'restored' AND via_claude = 1 AND user_id = ? AND document_id = ?`, f.Alex.UserID, f.AlexDoc); n != 1 {
		t.Errorf("%d restore entries", n)
	}
}
