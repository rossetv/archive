package store

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// archive stands for the system principal, which this package may not mint.
var archive = authz.Principal{AllCollections: true, Perms: authz.View | authz.Edit | authz.Trash}

func keepScan(t *testing.T, s *Store, pair int64, keep string) (later bool) {
	t.Helper()
	later, err := s.KeepScan(context.Background(), archive, pair, keep)
	if err != nil {
		t.Fatalf("keep %s of pair %d: %v", keep, pair, err)
	}
	return later
}

// bothPapers is all that an answer could change about the two papers and the pair.
func bothPapers(t *testing.T, s *Store, pair int64, papers ...int64) string {
	t.Helper()
	out := one[string](t, s, "SELECT concat_ws('|', state, answer, undo) FROM copy_pairs WHERE id = ?", pair)
	for _, id := range papers {
		out += "\n" + one[string](t, s, `SELECT concat_ws('|', held, status, step, collection_id, awaiting_rules, trashed_at, title, doc_date, sender_id, note, set_by_person,
			(SELECT group_concat(tag_id) FROM document_tags WHERE document_id = d.id),
			(SELECT COUNT(*) FROM history WHERE document_id = d.id)) FROM documents d WHERE id = ?`, id)
	}
	return out + one[string](t, s, "SELECT ' ' || COUNT(*) FROM dropped_scans")
}

// leftToAPerson expects the choice to change nothing and not to be tried again.
func leftToAPerson(t *testing.T, s *Store, name string, pair int64, keep string, papers ...int64) {
	t.Helper()
	before := bothPapers(t, s, pair, papers...)
	keepScan(t, s, pair, keep)
	if got := bothPapers(t, s, pair, papers...); got != before {
		t.Errorf("%s: changed from\n%s\nto\n%s", name, before, got)
	}
	if n := one[int](t, s, "SELECT untried FROM copy_pairs WHERE id = ?", pair); n != 0 {
		t.Errorf("%s: untried %d", name, n)
	}
}

// member puts a user in a group of their own.
func member(t *testing.T, s *Store, user int, perms authz.Perm, collections ...int) {
	t.Helper()
	run(t, s, "INSERT OR IGNORE INTO users (id, email, name, created_at) VALUES (?, ?, 'Mia', 1)", user, string(rune('a'+user))+"@example.org")
	run(t, s, "INSERT INTO groups (id, name, perms) VALUES (?, ?, ?)", 200+user, string(rune('a'+user)), int64(perms))
	run(t, s, "INSERT INTO group_members (group_id, user_id) VALUES (?, ?)", 200+user, user)
	for _, c := range collections {
		run(t, s, "INSERT INTO group_collections (group_id, collection_id) VALUES (?, ?)", 200+user, c)
	}
}

// thirdScan adds paper 31, which came in after the other two.
func thirdScan(t *testing.T, s *Store, collection int) {
	t.Helper()
	paper(t, s, 31, collection, "third.pdf", "ready", "", 0)
}

func TestKeepScanAnswersAsArchive(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	if keepScan(t, s, 7, "new") {
		t.Fatal("later")
	}
	if got := flags(t, s, newScan) + " " + flags(t, s, oldScan) + " " + pairs(t, s); got != "0|ready||0 0|ready||1 7 answered" {
		t.Errorf("%s", got)
	}
	if n := one[int](t, s, "SELECT COUNT(*) FROM history WHERE field = 'copy' AND user_id IS NULL AND via_claude = 0"); n != 2 {
		t.Errorf("%d entries by Archive", n)
	}
	trash, _, err := s.TrashPage(context.Background(), answerer, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range trash.Documents {
		if r.ID == oldScan && (r.MovedBy != "Archive" || !r.ByArchive) {
			t.Errorf("trash row %+v", r.TrashMove)
		}
	}
	if m := get(t, s, answerer, oldScan).Trash; m == nil || m.MovedBy != "Archive" || !m.ByArchive {
		t.Errorf("trash mark %+v", m)
	}
}

func TestADropByARemovedPersonIsNotArchives(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	exec(t, s, "UPDATE history SET user_id = NULL, user_gone = 1 WHERE field = 'copy'")
	exec(t, s, "UPDATE documents SET trashed_by = NULL WHERE id = 1")
	if m := get(t, s, answerer, oldScan).Trash; m == nil || m.MovedBy != "a removed user" || m.ByArchive {
		t.Errorf("trash mark %+v", m)
	}
}

func TestKeepScanWaitsWhileAScanIsStillRead(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET status = 'processing' WHERE id = 1")
	for _, keep := range []string{"new", "old"} {
		before := bothPapers(t, s, 7, oldScan, newScan)
		if !keepScan(t, s, 7, keep) {
			t.Errorf("%s: not later", keep)
		}
		if got := bothPapers(t, s, 7, oldScan, newScan); got != before || one[int](t, s, "SELECT untried FROM copy_pairs") != 1 {
			t.Errorf("%s: changed to %s", keep, got)
		}
	}
}

func TestKeepScanLeavesToAPersonWhatItMustNotDecide(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		keep  string
		setup func(t *testing.T, s *Store)
	}{
		"the owner may not delete": {"new", func(t *testing.T, s *Store) {
			member(t, s, 6, authz.View|authz.Edit, 1, 2)
			exec(t, s, "UPDATE documents SET owner_id = 6 WHERE id = 30")
		}},
		"the owner is disabled": {"new", func(t *testing.T, s *Store) {
			member(t, s, 6, authz.View|authz.Edit|authz.Trash, 1, 2)
			exec(t, s, "UPDATE users SET disabled = 1 WHERE id = 6")
			exec(t, s, "UPDATE documents SET owner_id = 6 WHERE id IN (1, 30)")
		}},
		"somebody sees only the scan that goes": {"old", func(t *testing.T, s *Store) {
			member(t, s, 2, authz.View, 1)
			exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
		}},
		"somebody sees only the kept one, which would move": {"new", func(t *testing.T, s *Store) {
			member(t, s, 2, authz.View, 2)
			exec(t, s, "UPDATE documents SET collection_id = 2, status = 'ready', step = '', held = 0 WHERE id = 30")
		}},
		"the kept scan would wait for the rules": {"new", func(t *testing.T, s *Store) {
			exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry' WHERE id = 1")
			exec(t, s, "UPDATE documents SET awaiting_rules = 1 WHERE id = 30")
		}},
		"a detail set by hand would be left behind": {"old", func(t *testing.T, s *Store) {
			do(t, s, newScan, api.PatchRequest{Title: str("mine")})
		}},
		"somebody taken off the scan that goes is on the kept one": {"old", func(t *testing.T, s *Store) {
			exec(t, s, "INSERT INTO people (id, name) VALUES (1, 'Mia'), (2, 'Leo')")
			exec(t, s, "INSERT INTO document_people VALUES (1, 1), (1, 2), (30, 1), (30, 2)")
			do(t, s, newScan, api.PatchRequest{RemovePeople: []int64{2}})
		}},
		"the sender was emptied on the scan that goes": {"old", func(t *testing.T, s *Store) {
			exec(t, s, "UPDATE documents SET sender_id = 10 WHERE id = 30")
			do(t, s, newScan, api.PatchRequest{Sender: &api.SetRef{}})
		}},
		"a tag was taken off the scan that goes": {"old", func(t *testing.T, s *Store) {
			exec(t, s, "INSERT INTO document_tags VALUES (30, 20), (30, 21)")
			do(t, s, newScan, api.PatchRequest{RemoveTags: []int64{21}})
		}},
		"the note was emptied on the scan that goes": {"old", func(t *testing.T, s *Store) {
			exec(t, s, "UPDATE documents SET note = 'for Leo' WHERE id IN (1, 30)")
			do(t, s, newScan, api.PatchRequest{Note: str("")})
		}},
		"the kept scan's folder was chosen by hand": {"new", func(t *testing.T, s *Store) {
			exec(t, s, "UPDATE documents SET collection_id = 2, set_by_person = 128 WHERE id = 30")
		}},
		"the kept scan's note was set by hand": {"new", func(t *testing.T, s *Store) {
			exec(t, s, "UPDATE documents SET note = 'first' WHERE id = 1")
			do(t, s, newScan, api.PatchRequest{Note: str("mine")})
		}},
		"the kept scan's tags were set by hand": {"new", func(t *testing.T, s *Store) {
			do(t, s, newScan, api.PatchRequest{AddTags: names("garden")})
		}},
		"the scan that goes was taken out of the Trash": {"new", func(t *testing.T, s *Store) {
			if err := s.MoveToTrash(context.Background(), answerer, oldScan); err != nil {
				t.Fatal(err)
			}
			if err := s.Restore(context.Background(), answerer, oldScan); err != nil {
				t.Fatal(err)
			}
			exec(t, s, "UPDATE documents SET held = 1, status = 'needs_look', step = 'copy' WHERE id = 30")
			exec(t, s, "UPDATE copy_pairs SET state = 'open', untried = 1")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := copyStore(t)
			c.setup(t, s)
			leftToAPerson(t, s, name, 7, c.keep, oldScan, newScan)
		})
	}
}

func TestKeepScanChoosesWhereWhatWasSetOnTheOtherReadsTheSame(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET note = 'paid' WHERE id = 1")
	exec(t, s, "INSERT INTO document_tags VALUES (30, 20)")
	do(t, s, newScan, api.PatchRequest{Title: str("beta"), Note: str("ask Sam"), AddTags: names("bills")})
	keepScan(t, s, 7, "old")
	if got := one[string](t, s, "SELECT concat_ws('|', state, note) FROM copy_pairs, documents d WHERE d.id = 1"); got != "answered|paid\n\nask Sam" {
		t.Errorf("%q", got)
	}
}

func TestKeepScanHoldsTheKeptScanToWhatWasSetOnTheOtherUntilItIsUndone(t *testing.T) {
	t.Parallel()
	// Each detail that is set by hand, or guessed and not set, with what is stored of it.
	details := func(s *Store, id int) string {
		return one[string](t, s, `SELECT concat_ws('|', set_by_person, title, doc_date, sender_id, type_id, note, collection_id,
			(SELECT group_concat(attribute_id ORDER BY attribute_id) FROM document_by_hand WHERE document_id = d.id),
			(SELECT group_concat(key ORDER BY key) FROM document_guessed WHERE document_id = d.id),
			(SELECT group_concat(concat_ws(' ', attribute_id, value_id, one, printed), ', ' ORDER BY attribute_id, value_id) FROM document_values WHERE document_id = d.id),
			(SELECT group_concat(tag_id ORDER BY tag_id) FROM document_tags WHERE document_id = d.id)) FROM documents d WHERE id = ?`, id)
	}
	setUp := func() *Store {
		s := copyStore(t)
		account := attributeID(t, s, "account")
		run(t, s, "INSERT INTO attribute_values (id, attribute_id, name) VALUES (900, ?, 'AE-20417'), (901, 100, 'Chess')", account)
		run(t, s, "INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, 'AE20417', 900, 'AE-20417')", account)
		run(t, s, "INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) VALUES (1, ?1, 900, 1, 'AE 20417'), (1, 100, 901, 0, '')", account)
		exec(t, s, "INSERT INTO document_guessed VALUES (1, 'sender'), (1, 'a100')")
		exec(t, s, "UPDATE documents SET note = 'paid, ask Sam', doc_date = NULL WHERE id = 1")
		exec(t, s, "INSERT INTO types (id, name) VALUES (40, 'Bill')")
		exec(t, s, "UPDATE documents SET type_id = 40, doc_date = '2026-01-10', collection_id = 1, set_by_person = 128 WHERE id = 30")
		do(t, s, newScan, api.PatchRequest{Title: str("beta"), Date: str(""), Sender: &api.SetRef{ID: 10}, Type: &api.SetRef{},
			AddTags: names("house", "bills"), Note: str("paid"), Attributes: map[string]api.AttributeChange{
				"a100": {Refs: names("Chess")}, "account": {ID: str("AE-20417")}}})
		return s
	}

	s := setUp()
	before := details(s, oldScan)
	keepScan(t, s, 7, "old")
	if pairs(t, s) != "7 answered" {
		t.Fatal(pairs(t, s))
	}
	note := one[int64](t, s, "SELECT set_by_person FROM documents WHERE id = 30") &^ one[int64](t, s, "SELECT set_by_person FROM documents WHERE id = 1")
	if note != int64(markOf("note")) {
		t.Errorf("marks the kept scan lacks: %b, want only the note's", note)
	}
	if got := one[string](t, s, `SELECT (SELECT COUNT(*) FROM document_by_hand WHERE document_id = 1) || ' by hand, ' ||
		(SELECT COUNT(*) FROM document_guessed WHERE document_id = 1) || ' guessed'`); got != "2 by hand, 0 guessed" {
		t.Error(got)
	}
	undoKept(t, s, "old")
	if got := details(s, oldScan); got != before {
		t.Errorf("after undo\n%s\nwant\n%s", got, before)
	}

	s = setUp()
	answerCopy(t, s, 7, "old")
	if got := details(s, oldScan); got != before {
		t.Errorf("a person's own answer changed it to\n%s", got)
	}
}

func TestKeepScanKeepsTheMarkOfAFolderBothAreIn(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET set_by_person = 128 WHERE id = 30")
	keepScan(t, s, 7, "new")
	if got := one[string](t, s, "SELECT concat_ws('|', trashed_at, collection_id, set_by_person & 128) FROM documents WHERE id = 30"); got != "1|128" {
		t.Errorf("kept scan %s", got)
	}
	if pairs(t, s) != "7 answered" {
		t.Error(pairs(t, s))
	}
}

func TestKeepScanNeverHidesThePaperFromSomebodyOfAnEarlierStep(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	member(t, s, 2, authz.View, 1)
	keepScan(t, s, 7, "new")
	thirdScan(t, s, 2)
	exec(t, s, "UPDATE documents SET created_at = 1 WHERE id = 31")
	pair(t, s, 8, 31, newScan, newScan, "open")
	leftToAPerson(t, s, "second step", 8, "old", newScan, 31)
}

func TestKeepScanNeverDropsAScanAPersonStoodBy(t *testing.T) {
	t.Parallel()
	for name, stand := range map[string]func(t *testing.T, s *Store){
		"an answer undone": func(t *testing.T, s *Store) {
			keepScan(t, s, 7, "new")
			undoKept(t, s, "new")
			if got := flags(t, s, oldScan) + " " + flags(t, s, newScan) + " " + pairs(t, s); got != "0|ready||0 1|needs_look|copy|0 7 open" {
				t.Errorf("after undo from the kept paper: %s", got)
			}
			if n := one[int](t, s, "SELECT untried FROM copy_pairs WHERE id = 7"); n != 0 {
				t.Errorf("what was undone is untried %d", n)
			}
			before := bothPapers(t, s, 7, oldScan, newScan)
			keepScan(t, s, 7, "new")
			if got := bothPapers(t, s, 7, oldScan, newScan); got != before {
				t.Errorf("chosen again: %s", got)
			}
			// The scan that had been kept has an answer undone too.
			paper(t, s, 32, 1, "fourth.pdf", "ready", "", 0)
			pair(t, s, 9, newScan, 32, 32, "open")
			leftToAPerson(t, s, "the other of the two", 9, "new", newScan, 32)
		},
		"keep both": func(t *testing.T, s *Store) { answerCopy(t, s, 7, "both") },
		"put back by hand": func(t *testing.T, s *Store) {
			keepScan(t, s, 7, "new")
			if err := s.Restore(context.Background(), answerer, oldScan); err != nil {
				t.Fatal(err)
			}
			// Both are kept now, so neither goes for a fourth.
			paper(t, s, 32, 1, "fourth.pdf", "ready", "", 0)
			pair(t, s, 9, newScan, 32, 32, "open")
			leftToAPerson(t, s, "the other of the two", 9, "new", newScan, 32)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := copyStore(t)
			stand(t, s)
			thirdScan(t, s, 1)
			pair(t, s, 8, oldScan, 31, 31, "open")
			leftToAPerson(t, s, name, 8, "new", oldScan, 31)
		})
	}
}

func TestAQuestionThatAReturnReopensIsNotChosen(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	if err := s.MoveToTrash(context.Background(), answerer, oldScan); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(context.Background(), answerer, oldScan); err != nil {
		t.Fatal(err)
	}
	if got := one[string](t, s, "SELECT concat_ws(' ', state, untried) FROM copy_pairs"); got != "open 0" {
		t.Errorf("pair %s", got)
	}
}

// apartScan files the new scan where only its editors see it, and the old one
// where Mia reads too.
func apartScan(t *testing.T, s *Store) {
	t.Helper()
	member(t, s, 2, authz.View, 1)
	exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 30")
}

func TestKeepScanNeverShowsWhatWasTypedToSomebodyNew(t *testing.T) {
	t.Parallel()
	for name, typed := range map[string]func(t *testing.T, s *Store){
		"a note":  func(t *testing.T, s *Store) { do(t, s, newScan, api.PatchRequest{Note: str("ask Sam")}) },
		"a title": func(t *testing.T, s *Store) { do(t, s, newScan, api.PatchRequest{Title: str("for Leo")}) },
		"a title taken back": func(t *testing.T, s *Store) {
			do(t, s, newScan, api.PatchRequest{Title: str("for Leo")})
			if _, err := s.Undo(context.Background(), boss, int64(one[int](t, s, "SELECT MAX(id) FROM history"))); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := copyStore(t)
			apartScan(t, s)
			typed(t, s)
			leftToAPerson(t, s, name, 7, "new", oldScan, newScan)
		})
	}
}

func TestKeepScanNeverShowsSomebodyNewWhatIsNotOnTheOtherScan(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]string{
		"filed where they cannot see it": "UPDATE documents SET awaiting_rules = 0 WHERE id = 30",
		"come by email":                  "UPDATE documents SET source = 'email' WHERE id = 30",
		"with a mark of its own":         `UPDATE copy_pairs SET look = '{"judged":true,"new":{"only":["handwriting"]}}'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := copyStore(t)
			apartScan(t, s)
			exec(t, s, "UPDATE documents SET awaiting_rules = 1 WHERE id = 30")
			exec(t, s, c)
			leftToAPerson(t, s, name, 7, "new", oldScan, newScan)
		})
	}
}

func TestKeepScanShowsAScanThatWaitedForTheRulesToSomebodyNew(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	apartScan(t, s)
	exec(t, s, "UPDATE documents SET awaiting_rules = 1 WHERE id = 30")
	// A printed line that the other cuts off is part of the document.
	exec(t, s, `UPDATE copy_pairs SET look = '{"judged":true,"new":{"only":["last_line"]},"old":{"cut":"last_line"}}'`)
	keepScan(t, s, 7, "new")
	if got := one[string](t, s, "SELECT concat_ws('|', state, answer, collection_id) FROM copy_pairs, documents d WHERE d.id = 30"); got != "answered|new|1" {
		t.Errorf("%s", got)
	}
}

func TestKeepScanTouchesNoPairThatIsNotItsToDecide(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup   string
		untried int
	}{
		"already tried":      {"UPDATE copy_pairs SET untried = 0", 0},
		"no longer eligible": {"UPDATE documents SET trashed_at = 1 WHERE id = 1", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := copyStore(t)
			exec(t, s, c.setup)
			before := bothPapers(t, s, 7, oldScan, newScan)
			if keepScan(t, s, 7, "new") {
				t.Error("later")
			}
			if got := bothPapers(t, s, 7, oldScan, newScan); got != before {
				t.Errorf("changed from\n%s\nto\n%s", before, got)
			}
			if n := one[int](t, s, "SELECT untried FROM copy_pairs"); n != c.untried {
				t.Errorf("untried %d", n)
			}
		})
	}
}
