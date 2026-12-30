package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/jobs"
)

// undoKept takes back the latest answer from the history of the scan it kept.
func undoKept(t *testing.T, s *Store, kept string) {
	t.Helper()
	id := newScan
	if kept == "old" {
		id = oldScan
	}
	hid := one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = ? AND field = 'copy'", id)
	if _, err := s.Undo(context.Background(), answerer, hid); err != nil {
		t.Fatalf("undo: %v", err)
	}
}

// filedAs is everything a person or the AI files on a paper.
func filedAs(t *testing.T, s *Store, id int64) string {
	t.Helper()
	d := get(t, s, answerer, id)
	ref := func(r *api.Ref) string {
		if r == nil {
			return ""
		}
		return r.Name
	}
	out := fmt.Sprintf("%s|%s|%s|%s|%s|%v|%v|%s", d.Title, d.Date, ref(d.Sender), ref(d.Type), d.Note, d.Tags, d.People, d.Collection.Name)
	for _, a := range d.Attributes {
		out += fmt.Sprintf("|%s=%v %s %s %v %v", a.Key, a.Refs, a.Text, a.Date, a.Amount, a.Account)
	}
	return out + one[string](t, s, `SELECT concat_ws('|', set_by_person, (SELECT group_concat(attribute_id ORDER BY attribute_id) FROM document_by_hand WHERE document_id = d.id),
		(SELECT group_concat(attribute_id) FROM attribute_fills WHERE document_id = d.id),
		(SELECT reason FROM held_questions WHERE document_id = d.id)) FROM documents d WHERE id = ?`, id)
}

func TestKeepingTheNewScanAndUndoingCarriesEveryKindOfField(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	edit := api.PatchRequest{
		Note: str("keep the warranty"), Type: &api.SetRef{Name: "Bill"}, People: &[]api.SetRef{{Name: "Alex"}}, Collection: new(int64(2)),
		Attributes: map[string]api.AttributeChange{
			"amount":  {Amount: &api.AmountValue{Figure: "84.20", Currency: "EUR"}},
			"due":     {Date: str("2026-02-01")},
			"number":  {Text: str("INV-9")},
			"about":   {Ref: &api.SetRef{Name: "Boiler"}},
			"account": {ID: str("1234 5678")},
			"a100":    {Refs: names("Chess", "Rowing")},
		},
	}
	if _, err := s.Edit(ctx, answerer, oldScan, edit); err != nil {
		t.Fatal(err)
	}
	run(t, s, "INSERT INTO attribute_fills (attribute_id, document_id) VALUES (100, ?)", oldScan)
	run(t, s, "INSERT INTO held_questions VALUES (?, 'date', 'Which date?', '', 0, 1)", oldScan)
	old, before := filedAs(t, s, oldScan), filedAs(t, s, newScan)
	answerCopy(t, s, 7, "new")
	if got := filedAs(t, s, newScan); got != old {
		t.Errorf("new scan holds\n%s\nwant\n%s", got, old)
	}
	undoKept(t, s, "new")
	if got := filedAs(t, s, newScan); got != before {
		t.Errorf("after undo the new scan holds\n%s\nwant\n%s", got, before)
	}
	if got := filedAs(t, s, oldScan); got != old {
		t.Errorf("after undo the old scan holds\n%s\nwant\n%s", got, old)
	}
	if flags(t, s, oldScan) != "0|ready||0" || flags(t, s, newScan) != "1|needs_look|copy|0" || pairs(t, s) != "7 open" {
		t.Errorf("old %s, new %s, %s", flags(t, s, oldScan), flags(t, s, newScan), pairs(t, s))
	}
	if _, err := s.AnswerCopy(ctx, answerer, 7, "new"); err != nil {
		t.Errorf("answered again: %v", err)
	}
}

func TestUndoSaysThatTheKeptScanStayedInTheOtherOnesCollection(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		edited, moved, stayed bool
	}{
		"nothing changed since":         {},
		"changed since":                 {edited: true, stayed: true},
		"changed and moved since":       {edited: true, moved: true},
		"moved since, nothing else was": {moved: true},
	} {
		s := copyStore(t)
		exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
		out := answerCopy(t, s, 7, "new")
		if c.edited {
			do(t, s, newScan, api.PatchRequest{Title: str("corrected")})
		}
		if c.moved {
			exec(t, s, "UPDATE documents SET collection_id = 1 WHERE id = 30")
		}
		got, err := s.Undo(context.Background(), answerer, out.Entry)
		if err != nil {
			t.Fatal(err)
		}
		if got.Stayed != c.stayed {
			t.Errorf("%s: stayed %v in %q", name, got.Stayed, got.Collection.Name)
		}
	}
}

func TestAnEditMadeAfterTheAnswerStaysOnUndo(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	do(t, s, newScan, api.PatchRequest{Title: str("corrected")})
	undoKept(t, s, "new")
	got := get(t, s, answerer, newScan)
	if got.Title != "corrected" || got.Sender != nil {
		t.Errorf("after undo %q %v", got.Title, got.Sender)
	}
}

func TestUndoFollowsARenamedValue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	tx, err := s.db.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE senders SET name = 'Acme Power' WHERE id = 10"); err != nil {
		t.Fatal(err)
	}
	if err := Renamed(ctx, tx, "sender", "b", 10, "Acme Energy", 10, "Acme Power"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	undoKept(t, s, "new")
	if got := get(t, s, answerer, newScan); got.Sender != nil {
		t.Errorf("the renamed sender stayed: %v", got.Sender)
	}
}

func TestANewScanTakesOverAnOpenQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'date', reason = 'Which date?', doubts = '[]' WHERE id = 1")
	exec(t, s, `INSERT INTO history (document_id, at, user_id, field, old, new) VALUES (1, 50, NULL, 'sender', NULL, '{"id":10,"name":"Acme Energy"}')`)
	exec(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (30, 1, 'Dated 2026-01-10', 'layer')")
	answerCopy(t, s, 7, "new")
	if got := flags(t, s, newScan); got != "0|needs_look|date|0" {
		t.Errorf("new scan %s", got)
	}
	r, err := s.Review(ctx, answerer, newScan)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Doubts) != 1 || r.Doubts[0].Field != "date" || r.Doubts[0].Guess == nil || r.Doubts[0].Guess.Page != 1 {
		t.Errorf("review %+v", r)
	}
	undoKept(t, s, "new")
	if got := flags(t, s, newScan); got != "1|needs_look|copy|0" {
		t.Errorf("after undo %s", got)
	}
}

func TestUndoingADropPutsParkedWorkBack(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	run(t, s, "INSERT INTO jobs (document_id, kind, state, run_after, created_at, updated_at) VALUES (1, 'embed', 'queued', ?, 1, 1)", jobs.Parked)
	answerCopy(t, s, 7, "new")
	// From the history of the dropped scan, which is in Trash.
	undoKept(t, s, "old")
	if got := one[int64](t, s, "SELECT run_after FROM jobs WHERE document_id = 1 AND kind = 'embed'"); got != 0 {
		t.Errorf("still parked until %d", got)
	}
}

func TestUndoOfKeepingBothHoldsAPaperNotYetFiled(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "both")
	undoKept(t, s, "new")
	if got := flags(t, s, newScan); got != "1|needs_look|copy|0" {
		t.Errorf("new scan %s", got)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM jobs WHERE document_id = ? AND kind = 'classify' AND state = 'queued'", newScan); got != 0 {
		t.Errorf("%d classify jobs", got)
	}
}

func TestUndoOfKeepingBothLeavesAFilingMadeSince(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "both")
	exec(t, s, "UPDATE documents SET status = 'ready', step = '' WHERE id = 30")
	exec(t, s, "UPDATE jobs SET state = 'done' WHERE document_id = 30")
	exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (30, 60, 'title', '"Bill"')`)
	// The only detail filed is then put right by a person.
	do(t, s, newScan, api.PatchRequest{Title: str("Window guarantee")})
	undoKept(t, s, "new")
	if got := flags(t, s, newScan); got != "0|ready||0" || pairs(t, s) != "7 open" {
		t.Errorf("new scan %s, %s", got, pairs(t, s))
	}
}

func TestUndoOfADropOpensTheOtherQuestionsItEnded(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	paper(t, s, 31, 1, "third.pdf", "needs_look", "copy", 1)
	pair(t, s, 8, oldScan, 31, 31, "open")
	answerCopy(t, s, 7, "new")
	if got := flags(t, s, 31); got != "0|processing|classifying|0" {
		t.Errorf("third scan %s", got)
	}
	undoKept(t, s, "new")
	if got := flags(t, s, 31); got != "1|needs_look|copy|0" || pairs(t, s) != "7 open, 8 open" {
		t.Errorf("third scan %s, %s", got, pairs(t, s))
	}
}

func TestUndoIsRefusedOnceItCannotPutThingsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	claude := answerer
	claude.ViaClaude = true
	for name, c := range map[string]struct {
		as     authz.Principal
		before func(t *testing.T, s *Store)
		want   error
	}{
		"after the purge": {as: answerer, want: refusedMovedOn, before: func(t *testing.T, s *Store) {
			if err := s.DeleteForever(ctx, answerer, oldScan, true); err != nil {
				t.Fatal(err)
			}
		}},
		"after the dropped scan was put back by hand": {as: answerer, want: refusedMovedOn, before: func(t *testing.T, s *Store) {
			if err := s.Restore(ctx, answerer, oldScan); err != nil {
				t.Fatal(err)
			}
		}},
		"after the kept scan went to Trash": {as: answerer, want: refusedMovedOn, before: func(t *testing.T, s *Store) {
			if err := s.MoveToTrash(ctx, answerer, newScan); err != nil {
				t.Fatal(err)
			}
		}},
		"after a later answer": {as: answerer, want: refusedMovedOn, before: func(t *testing.T, s *Store) {
			paper(t, s, 31, 1, "third.pdf", "needs_look", "copy", 1)
			pair(t, s, 8, newScan, 31, 31, "open")
			answerCopy(t, s, 8, "both")
		}},
		"by Claude":            {as: claude, want: ErrForbidden},
		"without Trash rights": {as: noTrash, want: ErrNotFound}, // to them the dropped scan is not there
	} {
		s := copyStore(t)
		out := answerCopy(t, s, 7, "new")
		if c.before != nil {
			c.before(t, s)
		}
		if _, err := s.Undo(ctx, c.as, out.Entry); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if got := one[int](t, s, "SELECT COUNT(*) FROM copy_pairs WHERE id = 7 AND state = 'open'"); got != 0 {
			t.Errorf("%s reopened the question", name)
		}
	}
}

func TestAQuestionBetweenTwoDroppedScansIsAskedAgainOnceBothAreBack(t *testing.T) {
	t.Parallel()
	for name, order := range map[string][2]int64{"the first drop undone first": {newScan, 20}, "the last drop undone first": {20, newScan}} {
		s := copyStore(t)
		paper(t, s, 20, 1, "second.pdf", "ready", "", 0)
		paper(t, s, 31, 1, "third.pdf", "needs_look", "copy", 1)
		pair(t, s, 8, oldScan, 31, 31, "open")
		pair(t, s, 9, 20, 31, 31, "open")
		answerCopy(t, s, 7, "new")
		answerCopy(t, s, 9, "old")
		for _, kept := range order {
			hid := one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = ? AND field = 'copy'", kept)
			if _, err := s.Undo(context.Background(), answerer, hid); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if got := pairs(t, s) + ", third " + flags(t, s, 31); got != "7 open, 8 open, 9 open, third 1|needs_look|copy|0" {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestUndoTakesTheAnswersValuesOutOfAListChangedSince(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clubs := func(all ...string) map[string]api.AttributeChange {
		return map[string]api.AttributeChange{"a100": {Refs: names(all...)}}
	}
	rename := func(t *testing.T, s *Store) {
		if err := s.db.Write(ctx, func(tx *sql.Tx) error {
			var id int64
			if err := tx.QueryRow("SELECT id FROM tags WHERE name = 'deeds'").Scan(&id); err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE tags SET name = 'title deeds' WHERE id = ?", id); err != nil {
				return err
			}
			return Renamed(ctx, tx, "tags", "b", id, "deeds", id, "title deeds")
		}); err != nil {
			t.Fatal(err)
		}
	}
	added := api.PatchRequest{AddTags: names("later"), AddPeople: names("Kim"), Attributes: clubs("Chess", "Rowing")}
	for name, c := range map[string]struct {
		answer string
		since  func(t *testing.T, s *Store)
		want   string // tags, people and clubs, and which of the first two a person set
	}{
		"added to": {"new", func(t *testing.T, s *Store) { do(t, s, newScan, added) }, "garden,later|Kim|Rowing|1|1"},
		"added to, and one renamed": {"new", func(t *testing.T, s *Store) {
			rename(t, s)
			do(t, s, newScan, added)
		}, "garden,later|Kim|Rowing|1|1"},
		"one taken off in Settings": {"new", func(t *testing.T, s *Store) {
			exec(t, s, "DELETE FROM document_people WHERE document_id = 30 AND person_id = (SELECT id FROM people WHERE name = 'Alex')")
		}, "garden|||1|0"},
		"added to the old one": {"old", func(t *testing.T, s *Store) { do(t, s, oldScan, api.PatchRequest{AddTags: names("later")}) }, "deeds,later|Alex,Noa|Chess|1|1"},
	} {
		s := copyStore(t)
		exec(t, s, "DELETE FROM document_tags WHERE document_id = 1")
		do(t, s, oldScan, api.PatchRequest{AddTags: names("deeds"), People: &[]api.SetRef{{Name: "Alex"}, {Name: "Noa"}}, Attributes: clubs("Chess")})
		do(t, s, newScan, api.PatchRequest{AddTags: names("garden")})
		id := answerCopy(t, s, 7, c.answer).Kept
		c.since(t, s)
		undoKept(t, s, c.answer)
		got := one[string](t, s, `SELECT concat_ws('|',
			(SELECT coalesce(group_concat(v.name ORDER BY v.name), '') FROM document_tags j JOIN tags v ON v.id = j.tag_id WHERE j.document_id = d.id),
			(SELECT coalesce(group_concat(v.name ORDER BY v.name), '') FROM document_people j JOIN people v ON v.id = j.person_id WHERE j.document_id = d.id),
			(SELECT coalesce(group_concat(v.name ORDER BY v.name), '') FROM document_values j JOIN attribute_values v ON v.id = j.value_id WHERE j.document_id = d.id AND j.attribute_id = 100),
			set_by_person & ? <> 0, set_by_person & ? <> 0) FROM documents d WHERE id = ?`, int64(markOf("tags")), int64(markOf("person")), id)
		if got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestTheHistoryTellsWhichAnswerItWasAndWhatItLeft(t *testing.T) {
	t.Parallel()
	for answer, left := range map[string]bool{"new": false, "old": true, "both": false} {
		s := copyStore(t)
		do(t, s, newScan, api.PatchRequest{Title: str("Window guarantee")})
		answerCopy(t, s, 7, answer)
		for _, id := range []int64{oldScan, newScan} {
			if h := get(t, s, answerer, id).History[0]; h.Answer != answer || h.Left != left {
				t.Errorf("%s, on %d: %+v", answer, id, h)
			}
		}
	}
}
