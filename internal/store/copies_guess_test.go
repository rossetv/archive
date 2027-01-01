package store

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// senderOf is the sender of a paper, what is recorded of it, and whether a person set it.
func senderOf(t *testing.T, s *Store, id int) string {
	t.Helper()
	return one[string](t, s, `SELECT concat_ws('|', COALESCE((SELECT name FROM senders WHERE id = d.sender_id), '-'),
		COALESCE((SELECT state FROM document_guessed WHERE document_id = d.id AND key = 'sender'), '-'),
		set_by_person <> 0) FROM documents d WHERE id = ?`, id)
}

// filedBy gives a paper a sender as filing does, guessed or not.
func filedBy(t *testing.T, s *Store, id int, name, state string) {
	t.Helper()
	exec(t, s, "INSERT OR IGNORE INTO senders (name) VALUES ('"+name+"')")
	run(t, s, "UPDATE documents SET sender_id = (SELECT id FROM senders WHERE name = ?) WHERE id = ?", name, id)
	if state != "" {
		run(t, s, "INSERT INTO document_guessed VALUES (?, 'sender', ?)", id, state)
	}
}

func TestAGuessGoesWithTheValueTheKeptScanTakesOverAndComesBackOnUndo(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		old, neu           [2]string // sender and what is recorded of it
		kept, after, guess string
	}{
		"a guess is taken over":         {[2]string{"Acme Energy", "guessed"}, [2]string{"Borealis Grid", ""}, "Acme Energy|guessed|0", "Borealis Grid|-|0", "sender"},
		"a sure value replaces a guess": {[2]string{"Acme Energy", ""}, [2]string{"Borealis Grid", "guessed"}, "Acme Energy|-|0", "Borealis Grid|guessed|0", ""},
		"the same value, guessed":       {[2]string{"Acme Energy", "guessed"}, [2]string{"Acme Energy", ""}, "Acme Energy|guessed|0", "Acme Energy|-|0", "sender"},
		"the same value, sure":          {[2]string{"Acme Energy", ""}, [2]string{"Acme Energy", "guessed"}, "Acme Energy|-|0", "Acme Energy|guessed|0", ""},
	} {
		s := copyStore(t)
		filedBy(t, s, oldScan, c.old[0], c.old[1])
		filedBy(t, s, newScan, c.neu[0], c.neu[1])
		answerCopy(t, s, 7, "new")
		if got := senderOf(t, s, newScan); got != c.kept {
			t.Errorf("%s: kept %s, want %s", name, got, c.kept)
		}
		if got := guesses(t, s, newScan); got != c.guess {
			t.Errorf("%s: guessed %q", name, got)
		}
		undoKept(t, s, "new")
		if got := senderOf(t, s, newScan); got != c.after {
			t.Errorf("%s: after undo %s, want %s", name, got, c.after)
		}
	}
}

func TestAnUndoLeavesWhatAPersonSetSinceAlone(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		neu, set, want string
	}{
		"another sender":           {"Borealis Grid", "Mia", "Mia|guessed|1"},
		"the same, taken as right": {"Acme Energy", "Acme Energy", "Acme Energy|-|1"},
	} {
		s := copyStore(t)
		filedBy(t, s, oldScan, "Acme Energy", "guessed")
		filedBy(t, s, newScan, c.neu, "")
		answerCopy(t, s, 7, "new")
		if _, err := s.Edit(context.Background(), answerer, newScan, api.PatchRequest{Sender: &api.SetRef{Name: c.set}}); err != nil {
			t.Fatal(err)
		}
		undoKept(t, s, "new")
		if got := senderOf(t, s, newScan); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		if got := guesses(t, s, newScan); got != "" {
			t.Errorf("%s: a person's sender counts as guessed", name)
		}
	}
}

func TestADetailTheKeptScanDoesNotTakeOverKeepsItsGuess(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	filedBy(t, s, oldScan, "Acme Energy", "")
	filedBy(t, s, newScan, "Borealis Grid", "guessed")
	keepScan(t, s, 7, "old")
	if got := senderOf(t, s, oldScan); got != "Acme Energy|-|0" {
		t.Errorf("%s", got)
	}
}

func TestAnUndoThatOnlyPutsTheGuessBackTouchesNothingElse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	s := copyStore(t)
	for _, id := range []int{oldScan, newScan} {
		do(t, s, int64(id), api.PatchRequest{Attributes: map[string]api.AttributeChange{"a100": {Refs: names("Chess")}}})
	}
	run(t, s, "DELETE FROM document_by_hand")
	run(t, s, "INSERT INTO document_guessed VALUES (?, 'a100', 'guessed')", oldScan)
	answerCopy(t, s, 7, "new")
	// A person says the guess is right.
	if _, err := s.Edit(ctx, answerer, newScan, api.PatchRequest{Attributes: map[string]api.AttributeChange{"a100": {Refs: names("Chess")}}}); err != nil {
		t.Fatal(err)
	}
	undoKept(t, s, "new")
	if n := one[int](t, s, "SELECT COUNT(*) FROM document_by_hand WHERE document_id = ? AND attribute_id = 100", newScan); n != 1 {
		t.Errorf("the person's mark is gone")
	}

	// Filed anew since, the detail keeps what is recorded of it now.
	s = copyStore(t)
	filedBy(t, s, oldScan, "Acme Energy", "guessed")
	filedBy(t, s, newScan, "Acme Energy", "")
	answerCopy(t, s, 7, "new")
	run(t, s, "DELETE FROM document_guessed WHERE document_id = ?", newScan)
	filedBy(t, s, newScan, "Borealis Grid", "guessed")
	undoKept(t, s, "new")
	if got := senderOf(t, s, newScan); got != "Borealis Grid|guessed|0" {
		t.Errorf("filed since: %s", got)
	}
}
