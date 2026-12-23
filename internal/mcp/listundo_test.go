package mcp

import (
	"strings"
	"testing"
)

func TestUndoTakesBackAListChangeNamingTheOneThatStandsInTheWay(t *testing.T) {
	f := newFixture(t)
	bills := f.secondTag(t)
	other := f.insert(t, `INSERT INTO tags (name) VALUES ('other')`)
	f.insert(t, `INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`, f.AlexDoc, other)
	cs := dial(t, f.serve(t), "alex-token", nil)
	ok := func(tool string, args m) string {
		t.Helper()
		text, isErr := call(t, cs, tool, args)
		if isErr {
			t.Fatalf("%s: %s", tool, text)
		}
		return text
	}
	first := batchOf(t, ok("merge_values", m{"kind": "tag", "from_id": bills, "into_id": f.AlexTag}))
	later := batchOf(t, ok("rename_value", m{"kind": "tag", "id": f.AlexTag, "name": "money"}))

	text, isErr := call(t, cs, "undo", m{"batch": first})
	if !isErr || !strings.Contains(text, later) || !strings.Contains(text, "money") {
		t.Fatalf("with a later change standing: %v %s", isErr, text)
	}
	ok("undo", m{"batch": later})
	if text := ok("undo", m{"batch": first}); f.count(t, `SELECT COUNT(*) FROM document_tags WHERE document_id = ?`, f.AlexDoc) != 3 {
		t.Errorf("not brought back: %s", text)
	}
	if text := ok("undo", m{"batch": first}); !strings.Contains(text, `"already_undone":true`) {
		t.Errorf("again: %s", text)
	}
	var record string
	if err := f.DB.R.QueryRow(`SELECT batch FROM value_changes WHERE action = 'undo' ORDER BY id LIMIT 1`).Scan(&record); err != nil {
		t.Fatal(err)
	}
	if text, isErr := call(t, cs, "undo", m{"batch": record}); !isErr || text != "an undo cannot be undone" {
		t.Errorf("undo of an undo: %v %s", isErr, text)
	}
}
