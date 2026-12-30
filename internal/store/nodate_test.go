package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/classify"
)

func undated(t *testing.T) *Store {
	t.Helper()
	s := doubted(t)
	note, err := NoDateNote(&classify.DateQuestion{Reason: "The date is unclear", Doubt: &classify.Doubt{Field: "date", Why: "No day is printed"}})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, s, "UPDATE documents SET doc_date = NULL, doubts = '[{\"field\":\"sender\",\"why\":\"It is a guess\"}]' WHERE id = 1")
	exec(t, s, "DELETE FROM history WHERE document_id = 1")
	exec(t, s, "INSERT INTO history (id, document_id, at, field, new) VALUES (900, 1, 1000, 'date', '"+note+"'), (901, 1, 1000, 'settled', 900)")
	return s
}

func TestPuttingBackClaudesUndoOfNoDateLeavesTheOtherQuestions(t *testing.T) {
	ctx := context.Background()
	s := undated(t)
	all := func() string {
		return state(t, s) + one[string](t, s, "SELECT doubts FROM documents WHERE id = 1")
	}
	was := all()
	claude := boss
	claude.ViaClaude = true
	_, batch, err := s.UndoAsOne(ctx, claude, 900)
	if err != nil {
		t.Fatal(err)
	}
	const want = `needs_look/date/The date is unclear/0[{"field":"date","why":"No day is printed"},{"field":"sender","why":"It is a guess"}]`
	if got := all(); got != want {
		t.Fatalf("undone: %s", got)
	}
	if _, err := s.UndoBatch(ctx, boss, batch); err != nil {
		t.Fatal(err)
	}
	if got := all(); got != was {
		t.Errorf("put back: %s, want %s", got, was)
	}
}

func TestAnsweringAnUndoneNoDateLeavesTheOtherQuestions(t *testing.T) {
	ctx := context.Background()
	date := api.PatchRequest{Date: str("2026-02-03")}
	sender := &api.SetRef{Name: "Brand New Ltd"}
	edit := func(r api.PatchRequest) func(*Store) error {
		return func(s *Store) error { _, err := s.Edit(ctx, boss, 1, r); return err }
	}
	noDate := func(s *Store) error { _, err := s.NoDate(ctx, boss, 1); return err }
	for name, c := range map[string]struct {
		answers []func(*Store) error
		want    string
	}{
		"a date":               {[]func(*Store) error{edit(date)}, doubtedState},
		"no date":              {[]func(*Store) error{noDate}, doubtedState},
		"the other one too":    {[]func(*Store) error{edit(api.PatchRequest{Date: date.Date, Sender: sender})}, settledState},
		"the other one before": {[]func(*Store) error{edit(api.PatchRequest{Sender: sender}), noDate}, settledState},
		"read again since": {[]func(*Store) error{func(s *Store) error {
			exec(t, s, "INSERT INTO history (document_id, at, field) VALUES (1, 4102444800, 'reread')")
			return nil
		}, noDate}, settledState},
	} {
		t.Run(name, func(t *testing.T) {
			s := undated(t)
			if _, err := s.Undo(ctx, boss, 900); err != nil {
				t.Fatal(err)
			}
			for _, answer := range c.answers {
				if err := answer(s); err != nil {
					t.Fatal(err)
				}
			}
			if got := state(t, s); got != c.want {
				t.Errorf("then it is %s, want %s", got, c.want)
			}
		})
	}
}

func TestUndoingTheAnswerToAnUndoneNoDatePutsItsQuestionAgain(t *testing.T) {
	ctx := context.Background()
	noDate := func(s *Store) (api.DocumentResponse, error) { return s.NoDate(ctx, boss, 1) }
	aDate := func(s *Store) (api.DocumentResponse, error) {
		return s.Edit(ctx, boss, 1, api.PatchRequest{Date: str("2026-02-03")})
	}
	const asked = `needs_look/date/The date is unclear/0[{"field":"date","why":"No day is printed"}`
	const beside = `,{"field":"sender","why":"It is a guess"}`
	for name, c := range map[string]struct {
		answer    func(*Store) (api.DocumentResponse, error)
		alone     bool // no other question is open
		want, end string
	}{
		"no date":        {noDate, false, asked + beside + "]", doubtedState},
		"a date":         {aDate, false, asked + beside + "]", doubtedState},
		"no date, alone": {noDate, true, asked + "]", settledState},
	} {
		t.Run(name, func(t *testing.T) {
			s := undated(t)
			if c.alone {
				exec(t, s, "UPDATE documents SET status = 'ready', step = '', reason = '', doubts = '' WHERE id = 1")
			}
			all := func() string {
				return state(t, s) + one[string](t, s, "SELECT doubts FROM documents WHERE id = 1")
			}
			if _, err := s.Undo(ctx, boss, 900); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				doc, err := c.answer(s)
				if err != nil {
					t.Fatal(err)
				}
				if got := state(t, s); got != c.end {
					t.Fatalf("answered: %s, want %s", got, c.end)
				}
				if _, err := s.Undo(ctx, boss, doc.Wrote[0]); err != nil {
					t.Fatal(err)
				}
				if got := all(); got != c.want {
					t.Fatalf("undone: %s, want %s", got, c.want)
				}
			}
		})
	}
}

func TestPuttingBackAnAnswerAboutTheDateLeavesTheOtherQuestions(t *testing.T) {
	ctx := context.Background()
	s := undated(t)
	if _, err := s.Undo(ctx, boss, 900); err != nil {
		t.Fatal(err)
	}
	doc, err := s.NoDate(ctx, boss, 1)
	if err != nil {
		t.Fatal(err)
	}
	claude := boss
	claude.ViaClaude = true
	_, batch, err := s.UndoAsOne(ctx, claude, doc.Wrote[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UndoBatch(ctx, boss, batch); err != nil {
		t.Fatal(err)
	}
	if got := state(t, s); got != doubtedState {
		t.Errorf("put back: %s, want %s", got, doubtedState)
	}
}

func TestNoDateIsNotUndoneWhilePagesAreUnread(t *testing.T) {
	ctx := context.Background()
	s := undated(t)
	exec(t, s, "UPDATE documents SET reason = 'Page 2 could not be read', missed_pages = '[2]' WHERE id = 1")
	doc, err := s.Get(ctx, boss, 1)
	if err != nil || doc.History[0].CanUndo {
		t.Errorf("Undo is offered, %v", err)
	}
	if _, err := s.Undo(ctx, boss, 900); !errors.Is(err, refusedMovedOn) {
		t.Errorf("Undo = %v, want %v", err, refusedMovedOn.sentence)
	}
}

func TestNoDateNamesTheEntryItWroteForUndo(t *testing.T) {
	ctx := context.Background()
	s := undated(t)
	if _, err := s.Undo(ctx, boss, 900); err != nil {
		t.Fatal(err)
	}
	doc, err := s.NoDate(ctx, boss, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := one[int64](t, s, "SELECT id FROM history WHERE document_id = 1 AND field = 'date' AND undone_at IS NULL")
	if !slices.Equal(doc.Wrote, []int64{want}) {
		t.Errorf("wrote %v, want [%d]", doc.Wrote, want)
	}
}

// keptWithUnreadPages is a store whose scan 30, filed without a date in the
// entry 900, was kept, and asks about its page 2 beside a doubt of the old one's.
func keptWithUnreadPages(t *testing.T, before func(s *Store)) *Store {
	t.Helper()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET held = 0, status = 'ready', step = '', missed_pages = '[2]' WHERE id = 30")
	exec(t, s, `INSERT INTO history (id, document_id, at, field, new) VALUES (900, 30, 50, 'date', '{"name":"no date","reason":"The date is unclear"}')`)
	exec(t, s, "INSERT INTO history (id, document_id, at, field, new) VALUES (901, 30, 50, 'settled', 900)")
	before(s)
	exec(t, s, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Two titles fit', doubts = '[{"field":"title","why":"Two titles fit"}]', doc_date = NULL WHERE id = 1`)
	exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 1")
	answerCopy(t, s, 7, "new")
	if got := asksOf(t, s); got != unreadAsked {
		t.Fatalf("kept, it is %s", got)
	}
	return s
}

const unreadAsked = "needs_look|retry|Page 2 could not be read|1"

func asksOf(t *testing.T, s *Store) string {
	t.Helper()
	return one[string](t, s, "SELECT concat_ws('|', status, step, reason, doubt) FROM documents WHERE id = 30")
}

func TestUndoingNoDateWaitsUntilTheUnreadPagesAreAccepted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := keptWithUnreadPages(t, func(*Store) {})
	if _, err := s.Undo(ctx, answerer, 900); !errors.Is(err, refusedMovedOn) {
		t.Errorf("undone while it asks about its pages: %v", err)
	}
	if got := asksOf(t, s); got != unreadAsked {
		t.Fatalf("after the undo it is %s", got)
	}
	if _, err := s.Confirm(ctx, answerer, newScan); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(ctx, answerer, 900); err != nil {
		t.Fatal(err)
	}
	if got := asksOf(t, s); got != "needs_look|date|The date is unclear|0" {
		t.Errorf("undone once they are accepted, it is %s", got)
	}
}

func TestUndoingAnAnswerToNoDateLeavesUnreadPagesAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var answer int64
	s := keptWithUnreadPages(t, func(s *Store) {
		if _, err := s.Undo(ctx, answerer, 900); err != nil {
			t.Fatal(err)
		}
		do(t, s, newScan, api.PatchRequest{Date: str("2026-02-03")})
		answer = entry(t, s, newScan, "date")
	})
	if _, err := s.Undo(ctx, answerer, answer); err != nil {
		t.Fatal(err)
	}
	if got := asksOf(t, s); got != unreadAsked {
		t.Errorf("it is %s", got)
	}
}
