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

func TestAGuessedAccountSavedAsItIsTeachesOnlyFromThePerson(t *testing.T) {
	claude := boss
	claude.ViaClaude = true
	for name, c := range map[string]struct {
		p     authz.Principal
		given string
	}{"the person": {boss, "836 227 104"}, "the connector": {claude, ""}} {
		t.Run(name, func(t *testing.T) {
			s := billed(t)
			numbered(t, s, 101, waterBill("512 340 981"))
			numbered(t, s, 102, waterBill("836 227 104"))
			number := "512 340 981"
			r := api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &number}}}
			if _, err := s.Edit(context.Background(), boss, 101, r); err != nil {
				t.Fatal(err)
			}
			// Archive filed it so, not a person.
			exec(t, s, `DELETE FROM history WHERE document_id = 101`)
			exec(t, s, `DELETE FROM document_by_hand WHERE document_id = 101`)
			unsure(t, s, 101, Unsure{Guessed: []string{"account"}})

			if _, err := s.Edit(context.Background(), c.p, 101, r); err != nil {
				t.Fatal(err)
			}
			if given, _ := placedOn(t, s, 102); given != c.given {
				t.Errorf("the next paper is given %q, want %q", given, c.given)
			}
		})
	}
}

func TestADateSettledByItsOrderIsAGuessAgainWhenUndoneAfterAnotherFiling(t *testing.T) {
	s := dated(t)
	answer(t, s, boss, stamped(t, s, 101, april, stampLine), april)
	stamped(t, s, 102, february, stampLine, `INSERT INTO document_guessed VALUES (?1, 'date')`)
	if now := arrives(t, s, 102); now != isApril {
		t.Fatalf("filed %q", now)
	}
	exec(t, s, `INSERT INTO history (document_id, at, field) VALUES (102, 1, 'reclassify')`)
	takeBack(t, s, 102, "date")
	if now, got := filedNow(t, s, 102), guesses(t, s, 102); now != isFebruary || got != "date" {
		t.Errorf("undone, %q and guessed %q", now, got)
	}
}

func TestAnEditUndoneLeavesAGuessOneBesideAValuePutBackInSettings(t *testing.T) {
	s := detailed(t)
	unsure(t, s, 9, Unsure{Guessed: []string{"tag"}})
	doc, err := s.Edit(context.Background(), boss, 9, api.PatchRequest{AddTags: []api.SetRef{{Name: "school"}}})
	if err != nil {
		t.Fatal(err)
	}
	// The undo of a deleted tag writes no entry.
	exec(t, s, `INSERT INTO tags (id, name) VALUES (29, 'garden')`)
	exec(t, s, `INSERT INTO document_tags (document_id, tag_id) VALUES (9, 29)`)
	if _, err := s.Undo(context.Background(), boss, doc.Wrote[0]); err != nil {
		t.Fatal(err)
	}
	if got := guesses(t, s, 9); got != "tag" {
		t.Errorf("guessed %q", got)
	}
}

func TestAnAccountFiledAlongIsNotSetByHandOnceAPersonsIsUndone(t *testing.T) {
	s := billed(t)
	numbered(t, s, 101, waterBill("512 340 981"))
	numbered(t, s, 102, waterBill("836 227 104"))
	number, other := "512 340 981", "7001 2233 4455"
	if o := shows(t, s, boss, 101, number).FiledAlong; o == nil || o.Others != 1 {
		t.Fatalf("filed_along = %+v", o)
	}
	before := marks(t, s, 102)
	if _, err := s.Edit(context.Background(), boss, 102, api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &other}}}); err != nil {
		t.Fatal(err)
	}
	takeBack(t, s, 102, "account")
	if got := marks(t, s, 102); got != before || got != "0 " {
		t.Errorf("marks %q, want %q as before", got, before)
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
