package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
)

func TestClaudesUndoOfAPersonsEditCanBePutBackFieldByField(t *testing.T) {
	ctx := context.Background()
	s := doubted(t)
	claude := boss
	claude.ViaClaude = true
	first := api.PatchRequest{Title: str("One"), Note: str("first"), Date: str("2020-01-02"), Sender: &api.SetRef{Name: "Sender A"},
		Type: &api.SetRef{Name: "Type A"}, AddPeople: []api.SetRef{{Name: "Person A"}}, AddTags: []api.SetRef{{Name: "tag a"}}}
	then := api.PatchRequest{Title: str("Two"), Note: str("second"), Date: str("2021-03-04"), Sender: &api.SetRef{},
		Type: &api.SetRef{Name: "Type B"}, AddPeople: []api.SetRef{{Name: "Person B"}}, AddTags: []api.SetRef{{Name: "tag b"}}}
	fields := func() string {
		t.Helper()
		var out string
		if err := s.db.R.QueryRow(`SELECT concat_ws('|', title, note, doc_date, coalesce((SELECT name FROM senders WHERE id = sender_id), '-'),
			(SELECT name FROM types WHERE id = type_id), (SELECT group_concat(name) FROM people JOIN document_people ON person_id = id WHERE document_id = 1),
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

func TestPuttingBackWhatClaudeUndidKeepsTheMarkOfAPersonsChoice(t *testing.T) {
	name := func(n string) *api.SetRef { return &api.SetRef{Name: n} }
	one, two := int64(1), int64(2)
	for field, c := range map[string]struct{ mine, later api.PatchRequest }{
		"title":      {api.PatchRequest{Title: str("Mine")}, api.PatchRequest{Title: str("Later")}},
		"note":       {api.PatchRequest{Note: str("mine")}, api.PatchRequest{Note: str("later")}},
		"date":       {api.PatchRequest{Date: str("2020-01-02")}, api.PatchRequest{Date: str("2021-01-02")}},
		"sender":     {api.PatchRequest{Sender: name("Mine")}, api.PatchRequest{Sender: name("Later")}},
		"type":       {api.PatchRequest{Type: name("Mine")}, api.PatchRequest{Type: name("Later")}},
		"person":     {api.PatchRequest{People: &[]api.SetRef{{Name: "Mine"}}}, api.PatchRequest{People: &[]api.SetRef{{Name: "Later"}}}},
		"collection": {api.PatchRequest{Collection: &two}, api.PatchRequest{Collection: &one}},
		"tags":       {api.PatchRequest{AddTags: []api.SetRef{{Name: "mine"}}}, api.PatchRequest{AddTags: []api.SetRef{{Name: "later"}}}},
	} {
		t.Run(field, func(t *testing.T) {
			ctx := context.Background()
			s := doubted(t)
			who := boss
			who.AllCollections = true
			claude := who
			claude.ViaClaude = true
			state := func() string {
				t.Helper()
				var out string
				if err := s.db.R.QueryRow(`SELECT concat_ws('|', set_by_person, title, note, doc_date, sender_id, type_id, collection_id,
					(SELECT group_concat(person_id) FROM document_people WHERE document_id = 1),
					(SELECT group_concat(tag_id) FROM document_tags WHERE document_id = 1)) FROM documents WHERE id = 1`).Scan(&out); err != nil {
					t.Fatal(err)
				}
				return out
			}
			edit := func(r api.PatchRequest) {
				t.Helper()
				if _, err := s.Edit(ctx, who, 1, r); err != nil {
					t.Fatal(err)
				}
			}
			last := func() (id int64) {
				t.Helper()
				if err := s.db.R.QueryRow(`SELECT MAX(id) FROM history WHERE field = ?`, field).Scan(&id); err != nil {
					t.Fatal(err)
				}
				return id
			}
			undoAndPutBack := func() {
				t.Helper()
				_, batch, err := s.UndoAsOne(ctx, claude, last())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.UndoBatch(ctx, who, batch); err != nil {
					t.Fatal(err)
				}
			}
			exec(t, s, `UPDATE documents SET collection_id = 1, set_by_person = 0, status = 'ready', step = '', doubt = 0`)
			exec(t, s, `DELETE FROM history`)
			edit(c.mine)
			want := state()
			undoAndPutBack()
			if got := state(); got != want {
				t.Fatalf("put back: %s, want %s", got, want)
			}
			edit(c.later)
			if _, err := s.Undo(ctx, who, last()); err != nil {
				t.Fatal(err)
			}
			if got := state(); got != want {
				t.Errorf("after another edit was undone: %s, want %s", got, want)
			}
			edit(c.later)
			exec(t, s, `UPDATE documents SET set_by_person = 0`)
			want = state()
			undoAndPutBack()
			if got := state(); got != want {
				t.Errorf("one that was not marked: %s, want %s", got, want)
			}
		})
	}
}

func TestPuttingBackClaudesUndoOfItsOwnEditBringsBackAllOfIt(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	s.Now = time.Now
	exec(t, s, `INSERT INTO groups (id, name, perms, all_collections) VALUES (9, 'Readers', 1, 0)`)
	exec(t, s, `INSERT INTO group_members (group_id, user_id) VALUES (9, 2)`)
	exec(t, s, `INSERT INTO group_collections (group_id, collection_id) VALUES (9, 1)`)
	claude := filer
	claude.ViaClaude = true
	state := func() string {
		t.Helper()
		return one[string](t, s, `SELECT concat_ws('|', collection_id, title, note, (SELECT group_concat(tag_id) FROM document_tags WHERE document_id = 1)) FROM documents WHERE id = 1`)
	}
	before, private := state(), int64(2)
	_, batch, err := s.EditAsOne(ctx, claude, 1, api.PatchRequest{Collection: &private, Title: str("Moved"), Note: str("n"), RemoveTags: []int64{20}})
	if err != nil {
		t.Fatal(err)
	}
	after := state()
	for _, want := range []string{before, after} {
		out, err := s.UndoBatch(ctx, claude, batch)
		if err != nil {
			t.Fatal(err)
		}
		if got := state(); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
		batch = out.Batch
	}
}

func TestPuttingBackWhatClaudeUndidSettlesTheLookItAskedFor(t *testing.T) {
	const undated = "UPDATE documents SET status = 'needs_look', step = 'date', reason = 'The date is missing', doc_date = NULL, doubt = 0 WHERE id = 1"
	one, noDate := int64(1), ""
	for name, c := range map[string]struct {
		before string
		mine   api.PatchRequest
		look   string
	}{
		"the AI's doubt": {"", api.PatchRequest{Title: str("Mine")}, doubtedState},
		"a missing date": {undated, api.PatchRequest{Date: str("2020-01-02")}, "needs_look/date/The date is missing/0"},
		"no date":        {undated, api.PatchRequest{Date: &noDate, Confirm: true}, "needs_look/date/The date is missing/0"},
		"a collection": {"UPDATE documents SET status = 'ready', step = '', reason = '', awaiting_rules = 1 WHERE id = 1;" +
			"INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'ai', 'payslips', 2)",
			api.PatchRequest{Collection: &one}, "needs_look/collection/Choose a collection/0"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := doubted(t)
			if c.before != "" {
				exec(t, s, c.before)
			}
			who := boss
			who.AllCollections = true
			claude := who
			claude.ViaClaude = true
			doc, err := s.Edit(ctx, who, 1, c.mine)
			if err != nil || state(t, s) != settledState {
				t.Fatalf("%s %v", state(t, s), err)
			}
			undo := func() string {
				t.Helper()
				_, batch, err := s.UndoAsOne(ctx, claude, doc.History[0].ID)
				if err != nil || state(t, s) != c.look {
					t.Fatalf("undone: %s %v", state(t, s), err)
				}
				return batch
			}
			if _, err := s.UndoBatch(ctx, who, undo()); err != nil {
				t.Fatal(err)
			}
			if got := state(t, s); got != settledState {
				t.Errorf("put back: %s", got)
			}
		})
	}
}

func TestPuttingBackAfterANewReadingKeepsItsJudgement(t *testing.T) {
	read := func(t *testing.T, s *Store) {
		exec(t, s, "INSERT INTO history (document_id, at, field) VALUES (1, 2000, 'reclassify')")
		exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'The sender is a guess' WHERE id = 1")
		exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 1")
	}
	for name, beforeTheUndo := range map[string]bool{"read before the undo": true, "read after it": false} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := doubted(t)
			claude := boss
			claude.ViaClaude = true
			doc, err := s.Edit(ctx, boss, 1, api.PatchRequest{Title: str("Mine")})
			if err != nil {
				t.Fatal(err)
			}
			if beforeTheUndo {
				read(t, s)
			}
			_, batch, err := s.UndoAsOne(ctx, claude, doc.History[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if !beforeTheUndo {
				read(t, s)
			}
			if _, err := s.UndoBatch(ctx, boss, batch); err != nil {
				t.Fatal(err)
			}
			if got := state(t, s); got != doubtedState {
				t.Errorf("put back: %s", got)
			}
		})
	}
}

// logReads counts the readings of the security log.
type logReads struct {
	querier
	n int
}

func (l *logReads) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "security_log") {
		l.n++
	}
	return l.querier.QueryRowContext(ctx, query, args...)
}

func TestAnUndoOfManyReadsTheSecurityLogOnce(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	claude := boss
	claude.ViaClaude = true
	r, err := s.Bulk(ctx, claude, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "trash"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := s.queryIDs(ctx, "SELECT id FROM history WHERE batch = ?", []any{r.Batch})
	if err != nil || len(entries) != 3 {
		t.Fatalf("%v %v", entries, err)
	}
	reads := &logReads{querier: s.db.R}
	if _, err := sharesAgain(ctx, reads, claude, entries, s.Now()); err != nil || reads.n != 1 {
		t.Errorf("%d readings, %v", reads.n, err)
	}
}
