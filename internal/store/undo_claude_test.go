package store

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestClaudesUndoOfAPersonsEditCanBePutBackFieldByField(t *testing.T) {
	ctx := context.Background()
	s := doubted(t)
	claude := boss
	claude.ViaClaude = true
	first := api.PatchRequest{Title: str("One"), Note: str("first"), Date: str("2020-01-02"), Sender: &api.SetRef{Name: "Sender A"},
		Type: &api.SetRef{Name: "Type A"}, Person: &api.SetRef{Name: "Person A"}, AddTags: []api.SetRef{{Name: "tag a"}}}
	then := api.PatchRequest{Title: str("Two"), Note: str("second"), Date: str("2021-03-04"), Sender: &api.SetRef{},
		Type: &api.SetRef{Name: "Type B"}, Person: &api.SetRef{Name: "Person B"}, AddTags: []api.SetRef{{Name: "tag b"}}}
	fields := func() string {
		t.Helper()
		var out string
		if err := s.db.R.QueryRow(`SELECT concat_ws('|', title, note, doc_date, coalesce((SELECT name FROM senders WHERE id = sender_id), '-'),
			(SELECT name FROM types WHERE id = type_id), (SELECT name FROM people WHERE id = person_id),
			(SELECT group_concat(name) FROM (SELECT name FROM tags JOIN document_tags ON tag_id = id WHERE document_id = 1 ORDER BY name)))
			FROM documents WHERE id = 1`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	edit := func(r api.PatchRequest) {
		t.Helper()
		if _, err := s.Edit(ctx, boss, 1, r); err != nil {
			t.Fatal(err)
		}
	}
	edit(first)
	before := fields()
	var last int64
	if err := s.db.R.QueryRow(`SELECT MAX(id) FROM history`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	edit(then)
	after := fields()
	rows, err := s.queryIDs(ctx, `SELECT id FROM history WHERE id > ? AND field <> 'settled'`, []any{last})
	if err != nil || len(rows) != 7 {
		t.Fatalf("%v %v", rows, err)
	}
	var batches []string
	for _, id := range rows {
		_, batch, err := s.UndoAsOne(ctx, claude, id)
		if err != nil {
			t.Fatal(err)
		}
		batches = append(batches, batch)
	}
	if got := fields(); got != before {
		t.Fatalf("undone: %s, want %s", got, before)
	}
	for _, batch := range batches {
		if out, err := s.UndoBatch(ctx, boss, batch); err != nil || out.Count != 1 {
			t.Fatalf("%+v %v", out, err)
		}
	}
	if got := fields(); got != after {
		t.Errorf("put back: %s, want %s", got, after)
	}
}
