package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// unsure records on a paper what Archive was unsure of.
func unsure(t *testing.T, s *Store, doc int64, u Unsure) {
	t.Helper()
	if err := s.db.Write(context.Background(), func(tx *sql.Tx) error { return SetUnsure(context.Background(), tx, doc, u) }); err != nil {
		t.Fatal(err)
	}
}

// guesses are the guessed keys of a paper, which the SQL condition must agree on.
func guesses(t *testing.T, s *Store, doc int64) string {
	t.Helper()
	u, err := ReadUnsure(context.Background(), s.db.R, doc)
	if err != nil {
		t.Fatal(err)
	}
	by := one[string](t, s, `SELECT COALESCE(group_concat(key, ' ' ORDER BY key), '') FROM document_guessed g
		WHERE document_id = ? AND `+Guessed("g.document_id", "g.key"), doc)
	if got := strings.Join(u.Guessed, " "); got != by {
		t.Errorf("read %q, condition %q", got, by)
	}
	return by
}

func TestAGuessLastsUntilAPersonsMarkAndReturnsWhenThatIsUndone(t *testing.T) {
	claude := boss
	claude.ViaClaude = true
	for name, p := range map[string]authz.Principal{"the person": boss, "the connector": claude} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			unsure(t, s, 1, Unsure{Guessed: []string{"title", "sender"}, Empty: []string{"type"}})
			if got := guesses(t, s, 1); got != "sender title" {
				t.Fatalf("guessed %q", got)
			}
			title := "Gas bill"
			doc, err := s.Edit(context.Background(), p, 1, api.PatchRequest{Title: &title})
			if err != nil {
				t.Fatal(err)
			}
			if got := guesses(t, s, 1); got != "sender" {
				t.Errorf("set by hand, guessed %q", got)
			}
			if _, err := s.Undo(context.Background(), boss, doc.Wrote[0]); err != nil {
				t.Fatal(err)
			}
			if got := guesses(t, s, 1); got != "sender title" {
				t.Errorf("undone, guessed %q", got)
			}
		})
	}
}

func TestUndoingWhatArchiveFiledLeavesTheDetailAGuess(t *testing.T) {
	for name, old := range map[string]any{"to nothing": nil, "to another sender": `{"id":11,"name":"Sam Only Ltd"}`} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			unsure(t, s, 2, Unsure{Guessed: []string{"sender"}})
			if _, err := s.db.W.Exec(`INSERT INTO history (id, document_id, at, field, old, new, was_set)
				VALUES (50, 2, 50, 'sender', ?, '{"id":10,"name":"Acme Energy"}', 0)`, old); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Undo(context.Background(), boss, 50); err != nil {
				t.Fatal(err)
			}
			if got := guesses(t, s, 2); got != "sender" {
				t.Errorf("guessed %q", got)
			}
		})
	}
}

func TestSettingWhatIsUnsureForgetsTheGuessOfWhatIsEmptyOrSure(t *testing.T) {
	s := newStore(t)
	unsure(t, s, 1, Unsure{Guessed: []string{"title", "date", "sender"}, Empty: []string{"type"}})
	unsure(t, s, 1, Unsure{Guessed: []string{"type"}, Empty: []string{"sender"}, Sure: []string{"date"}})
	u, err := ReadUnsure(context.Background(), s.db.R, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(u.Guessed, []string{"title", "type"}) || u.Empty != nil {
		t.Errorf("read %+v", u)
	}
}

func TestTheHistorySaysWhatArchiveWasUnsureOfByTheNamesOfNowAndCannotUndoIt(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	exec(t, s, "UPDATE attributes SET enabled = 0 WHERE key = 'person'")
	exec(t, s, "UPDATE attributes SET name = 'Issuer' WHERE key = 'sender'")
	for i, u := range []Unsure{
		{Guessed: []string{"sender", "type", "person"}, Empty: []string{"account"}, Sure: []string{"date"}},
		{Empty: []string{"type", "title"}},
		{Guessed: []string{"person"}},
		{},
	} {
		if err := s.db.Write(ctx, func(tx *sql.Tx) error { return LogUnsure(ctx, tx, 2, u, int64(100+i)) }); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, s, "UPDATE attributes SET enabled = 1 WHERE key = 'account'")
	doc, err := s.Get(ctx, boss, 2)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range doc.History {
		if h.Who != "Archive" || h.CanUndo {
			t.Errorf("entry %+v", h)
		}
		got = append(got, h.What)
	}
	want := []string{
		"Wasn’t sure of type and title, so left them empty",
		"Wasn’t sure of Issuer and type, so used its best guess. Wasn’t sure of Account, so left it empty. Is now sure of date",
	}
	if !slices.Equal(got, want) {
		t.Errorf("history %q, want %q", got, want)
	}
}
