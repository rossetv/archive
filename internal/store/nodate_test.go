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

func TestNoDateIsNotUndoneWhilePagesAreUnread(t *testing.T) {
	ctx := context.Background()
	s := undated(t)
	exec(t, s, "UPDATE documents SET reason = 'Page 2 could not be read', missed_pages = '[2]' WHERE id = 1")
	doc, err := s.Get(ctx, boss, 1)
	if err != nil || doc.History[0].CanUndo {
		t.Errorf("Undo is offered, %v", err)
	}
	if _, err := s.Undo(ctx, boss, 900); !errors.Is(err, ErrInvalid) {
		t.Errorf("Undo = %v, want ErrInvalid", err)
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
