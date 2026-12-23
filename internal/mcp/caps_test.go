package mcp

import (
	"strings"
	"testing"
	"time"
)

// claudeDid writes n history entries as Claude's own, made ago before now.
func (f *fixture) claudeDid(t *testing.T, n int, field string, ago time.Duration) {
	t.Helper()
	for range n {
		f.insert(t, `INSERT INTO history (document_id, at, user_id, via_claude, field) VALUES (?, ?, ?, 1, ?)`,
			f.AlexDoc, time.Now().Add(-ago).Unix(), f.Alex.UserID, field)
	}
}

func TestEachKindOfChangeStopsAtItsHourlyCap(t *testing.T) {
	for name, c := range map[string]struct {
		limit int
		field string
		tool  string
		args  func(f *fixture, ids []int64) m
	}{
		"trashed": {trashCap, "trash", "bulk_edit", func(_ *fixture, ids []int64) m { return m{"ids": ids, "op": "trash"} }},
		"moved": {moveCap, "collection", "bulk_edit", func(f *fixture, ids []int64) m {
			return m{"ids": ids, "op": "set_collection", "value": m{"id": f.AlexCol}}
		}},
		"restored": {moveCap, "restored", "restore_from_trash", func(_ *fixture, ids []int64) m { return m{"id": ids[0]} }},
		"reread":   {rereadCap, "reread", "rerun_documents", func(_ *fixture, ids []int64) m { return m{"ids": ids[:1], "what": "text"} }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			home := f.shared(t)
			ids := f.docs(t, 2, home)
			if name == "restored" {
				f.insert(t, `UPDATE documents SET trashed_at = 1 WHERE id IN (?, ?)`, ids[0], ids[1])
			}
			cs := dial(t, f.serve(t), "alex-token", nil)
			f.claudeDid(t, c.limit-1, c.field, time.Minute)
			f.claudeDid(t, 5, c.field, 2*time.Hour)
			if name == "trashed" || name == "moved" {
				if text, isErr := call(t, cs, c.tool, c.args(f, ids)); !isErr || !strings.Contains(text, "no such cap") {
					t.Fatalf("two with one left: %s", text)
				}
				ids = ids[:1]
			}
			if text, isErr := call(t, cs, c.tool, c.args(f, ids)); isErr {
				t.Fatalf("the last one: %s", text)
			}
			f.claudeDid(t, 1, c.field, time.Minute)
			next := f.docs(t, 1, home)
			if name == "restored" {
				f.insert(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, next[0])
			}
			if text, isErr := call(t, cs, c.tool, c.args(f, next)); !isErr || !strings.Contains(text, "no such cap") {
				t.Errorf("over: %v %s", isErr, text)
			}
		})
	}
}

func TestListChangesStopAtTheirHourlyCap(t *testing.T) {
	f := newFixture(t)
	bills := f.secondTag(t)
	for i := range listCap - 1 {
		f.insert(t, `INSERT INTO value_changes (batch, at, user_id, via_claude, kind, action, old_id, old_name, documents)
			VALUES (?, ?, ?, 1, 'tag', 'delete', 999, 'x', 0)`, i, time.Now().Unix(), f.Alex.UserID)
	}
	who := &person{action: "accept"}
	cs := dial(t, f.serve(t), "alex-token", who.options())
	if text, isErr := call(t, cs, "rename_value", m{"kind": "tag", "id": bills, "name": "invoices"}); isErr {
		t.Fatalf("the sixtieth: %s", text)
	}
	for tool, args := range map[string]m{
		"rename_value": {"kind": "tag", "id": bills, "name": "other"},
		"merge_values": {"kind": "tag", "from_id": bills, "into_id": f.AlexTag},
		"delete_value": {"kind": "tag", "id": bills},
	} {
		if text, isErr := call(t, cs, tool, args); !isErr || !strings.Contains(text, "no such cap") {
			t.Errorf("%s: %v %s", tool, isErr, text)
		}
	}
	if len(who.asked) != 0 {
		t.Errorf("asked about what is refused: %q", who.asked)
	}
}

func TestTheCapsAreCountedFromTheIndexOfClaudesChanges(t *testing.T) {
	f := newFixture(t)
	rows, err := f.DB.R.Query("EXPLAIN QUERY PLAN "+countDone, f.Alex.UserID, 0, "trash", "trash")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan string
	for rows.Next() {
		var a, b, c int
		var line string
		if err := rows.Scan(&a, &b, &c, &line); err != nil {
			t.Fatal(err)
		}
		plan += line
	}
	if !strings.Contains(plan, "SEARCH history USING INDEX history_claude (at>?)") {
		t.Error(plan)
	}
}
