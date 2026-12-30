package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

// oneFolder lets Kim read collection 1 only and Lee collection 2 only.
func oneFolder(t *testing.T, s *Store) (kim, lee authz.Principal) {
	t.Helper()
	run(t, s, "INSERT INTO groups (id, name, perms) VALUES (102, 'First', ?), (103, 'Second', ?)", int64(authz.View), int64(authz.View))
	exec(t, s, "INSERT INTO group_members (group_id, user_id) VALUES (102, 3), (103, 4)")
	exec(t, s, "INSERT INTO group_collections (group_id, collection_id) VALUES (102, 1), (103, 2)")
	return authz.Principal{UserID: 3, Collections: []int64{1}, Perms: authz.View}, authz.Principal{UserID: 4, Collections: []int64{2}, Perms: authz.View}
}

func hidden(t *testing.T, s *Store, p authz.Principal, id int64) bool {
	t.Helper()
	_, err := s.Get(context.Background(), p, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	return err != nil
}

func folder(t *testing.T, s *Store, id int) string {
	t.Helper()
	return one[string](t, s, "SELECT collection_id || '|' || awaiting_rules || '|' || (set_by_person & ? <> 0) FROM documents WHERE id = ?",
		int64(markOf("collection")), id)
}

func TestNoAnswerIsTakenOnceTheNewScansOwnerNoLongerSeesTheOldOne(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	kim, _ := oneFolder(t, s)
	run(t, s, "UPDATE documents SET owner_id = ? WHERE id = 30", kim.UserID)
	exec(t, s, "UPDATE documents SET collection_id = 2, note = 'private' WHERE id = 1")
	old, neu := filedAs(t, s, oldScan), filedAs(t, s, newScan)
	for _, answer := range []string{"new", "old", "both"} {
		if _, err := s.AnswerCopy(context.Background(), answerer, 7, answer); !errors.Is(err, refusedCopyGone) {
			t.Errorf("%s: %v", answer, err)
		}
	}
	if filedAs(t, s, oldScan) != old || filedAs(t, s, newScan) != neu {
		t.Errorf("a paper changed:\n%s\n%s", filedAs(t, s, oldScan), filedAs(t, s, newScan))
	}
	if got := flags(t, s, oldScan) + " " + flags(t, s, newScan); got != "0|ready||0 1|needs_look|copy|0" {
		t.Errorf("scans %s", got)
	}
}

func TestUndoHoldsThePaperAgainWhateverWasAnsweredOnItSince(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, since := range map[string]func(s *Store) error{
		"no date": func(s *Store) error { _, err := s.NoDate(ctx, answerer, newScan); return err },
		"a date": func(s *Store) error {
			_, err := s.Edit(ctx, answerer, newScan, api.PatchRequest{Date: str("2026-02-03")})
			return err
		},
		"confirmed": func(s *Store) error {
			exec(t, s, "UPDATE documents SET step = 'retry', doubt = 1 WHERE id = 30")
			_, err := s.Confirm(ctx, answerer, newScan)
			return err
		},
		"filed again by the AI": func(s *Store) error {
			exec(t, s, `INSERT INTO history (document_id, at, field, old, new) VALUES (30, 60, 'title', '"beta"', '"Bill"')`)
			exec(t, s, "UPDATE documents SET title = 'Bill', status = 'ready', step = '' WHERE id = 30")
			return nil
		},
	} {
		s := copyStore(t)
		exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'date', reason = 'Which date?', doc_date = NULL WHERE id = 1")
		exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (1, 50, 'title', '"beta"')`)
		answerCopy(t, s, 7, "new")
		if err := since(s); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := flags(t, s, newScan); got != "0|ready||0" {
			t.Fatalf("%s: before undo %s", name, got)
		}
		undoKept(t, s, "new")
		if got := flags(t, s, newScan); got != "1|needs_look|copy|0" {
			t.Errorf("%s: after undo %s", name, got)
		}
		answerCopy(t, s, 7, "both")
		if got := one[int](t, s, "SELECT COUNT(*) FROM jobs WHERE document_id = 30 AND kind = 'classify' AND state = 'queued'"); got != 1 {
			t.Errorf("%s: %d jobs file it after keeping both", name, got)
		}
		// The confirmation from before counts for nothing the second time.
		undoKept(t, s, "new")
		if got := flags(t, s, newScan); got != "1|needs_look|copy|0" {
			t.Errorf("%s: after the second undo %s", name, got)
		}
	}
}

func TestUndoWhileAScanIsReadAgain(t *testing.T) {
	t.Parallel()
	for state, want := range map[string]string{"queued": "1|processing|reading|0", "running": "0|processing|reading|0"} {
		s := copyStore(t)
		answerCopy(t, s, 7, "new")
		exec(t, s, "UPDATE documents SET status = 'processing', step = 'reading' WHERE id = 30")
		run(t, s, "INSERT INTO jobs (document_id, kind, state, created_at, updated_at) VALUES (30, 'extract', ?, 1, 1)", state)
		undoKept(t, s, "new")
		if got := flags(t, s, newScan); got != want {
			t.Errorf("%s: %s, want %s", state, got, want)
		}
		if got := one[string](t, s, "SELECT state FROM jobs WHERE document_id = 30 AND kind = 'extract'"); got != state {
			t.Errorf("%s: the reading is %s", state, got)
		}
	}
}

func TestUndoAsksAFiledScanItsOwnQuestionAgainUnlessItWasAnswered(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const (
		noDate   = "step = 'date', reason = 'Which date?'"
		noSender = "status = 'needs_look', step = 'sender', reason = 'No sender', sender_id = NULL"
		unread   = `step = 'retry', reason = 'Page 2 could not be read', missed_pages = '[2]', doubts = '[{"field":"type","why":"A bill?"}]'`
		title    = `step = 'retry', reason = 'The title may be wrong', doubts = '[{"field":"title","why":"The title may be wrong"}]'`
		kind     = `step = 'retry', reason = 'A bill?', doubts = '[{"field":"type","why":"A bill?"}]'`
	)
	edit := func(r api.PatchRequest) func(*Store) error {
		return func(s *Store) error { _, err := s.Edit(ctx, answerer, newScan, r); return err }
	}
	accept := func(s *Store) error { _, err := s.Confirm(ctx, answerer, newScan); return err }
	for name, c := range map[string]struct {
		own   string // what the new scan waits on, a doubt where it has a doubtful detail
		doubt int
		old   string // the state of the old scan, which the new one takes
		since func(*Store) error
		want  string
	}{
		"another question was answered":           {noDate, 0, noSender, edit(api.PatchRequest{Sender: &api.SetRef{Name: "Acme Water"}}), "needs_look|date|Which date?"},
		"its own was answered":                    {noDate, 0, "status = 'ready'", edit(api.PatchRequest{Date: str("2026-02-03")}), "ready||"},
		"its own was, and not the one taken over": {noDate, 0, noSender, edit(api.PatchRequest{Date: str("2026-02-03")}), "ready||"},
		"another doubt was accepted":              {title, 1, "status = 'needs_look', " + kind, accept, "needs_look|retry|The title may be wrong"},
		"another doubt in the same words was accepted": {strings.ReplaceAll(title, "The title may be wrong", "Look again"), 1,
			"status = 'needs_look', " + strings.ReplaceAll(kind, "A bill?", "Look again"), accept, "needs_look|retry|Look again"},
		"another detail was corrected":   {title, 1, "status = 'ready'", edit(api.PatchRequest{Type: &api.SetRef{Name: "Bill"}}), "needs_look|retry|The title may be wrong"},
		"its own doubt was corrected":    {title, 1, "status = 'ready'", edit(api.PatchRequest{Title: str("Window guarantee")}), "ready||"},
		"its unread pages were accepted": {unread, 0, "status = 'ready'", accept, "ready||"},
		"a detail it doubts beside its unread pages was corrected": {unread, 1, "status = 'ready'", edit(api.PatchRequest{Type: &api.SetRef{Name: "Bill"}}),
			"needs_look|retry|Page 2 could not be read"},
		"it was read again": {noDate, 0, "status = 'ready'", func(s *Store) error {
			exec(t, s, "INSERT INTO history (document_id, at, user_id, field) VALUES (30, 60, 1, 'reread')")
			return nil
		}, "ready||"},
		"it is being read again": {noDate, 0, "status = 'ready'", func(s *Store) error {
			exec(t, s, "UPDATE documents SET status = 'processing', step = 'reading' WHERE id = 30")
			return nil
		}, "processing|reading|"},
	} {
		s := copyStore(t)
		exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (1, 50, 'title', '"beta"')`)
		exec(t, s, "UPDATE documents SET "+c.old+" WHERE id = 1")
		exec(t, s, "UPDATE documents SET held = 0, "+c.own+" WHERE id = 30")
		run(t, s, "UPDATE documents SET doubt = ? WHERE id = 30", c.doubt)
		exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 1 AND step = 'retry'")
		answerCopy(t, s, 7, "new")
		if err := c.since(s); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		undoKept(t, s, "new")
		if got := one[string](t, s, "SELECT concat_ws('|', status, step, reason) FROM documents WHERE id = 30"); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestUndoLeavesAScanThatAnotherAnswerFiledSince(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	paper(t, s, 20, 1, "second.pdf", "ready", "", 0)
	paper(t, s, 31, 1, "third.pdf", "needs_look", "copy", 1)
	pair(t, s, 8, oldScan, 31, 31, "open")
	pair(t, s, 9, 20, 31, 31, "open")
	answerCopy(t, s, 7, "new")
	answerCopy(t, s, 9, "new")
	undoKept(t, s, "new")
	if got := flags(t, s, 31) + ", " + pairs(t, s); got != "0|ready||0, 7 open, 8 open, 9 answered" {
		t.Errorf("third scan %s", got)
	}
}

func TestUndoOfKeepingTheOldScanLeavesAFilingMadeSince(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	unfiled(t, s)
	do(t, s, newScan, api.PatchRequest{Note: str("paid in May")})
	answerCopy(t, s, 7, "old")
	exec(t, s, "UPDATE documents SET status = 'ready', step = '' WHERE id = 1")
	exec(t, s, "UPDATE jobs SET state = 'done' WHERE document_id = 1")
	exec(t, s, `INSERT INTO history (document_id, at, field, old, new) VALUES (1, 60, 'title', '"beta"', '"Bill"')`)
	undoKept(t, s, "old")
	if got := flags(t, s, oldScan); got != "0|ready||0" || get(t, s, answerer, oldScan).Note != "" {
		t.Errorf("old scan %s, note %q", got, get(t, s, answerer, oldScan).Note)
	}
}

func TestAScanHeldAgainStillKnowsItsPagesWereGivenUpOn(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, `INSERT INTO jobs (document_id, kind, state, payload, created_at, updated_at) VALUES (30, 'classify', 'done', '{"gave_up":true}', 1, 1)`)
	answerCopy(t, s, 7, "both")
	exec(t, s, "DELETE FROM jobs WHERE state = 'done'") // as time does
	undoKept(t, s, "new")
	answerCopy(t, s, 7, "both")
	if got := one[int](t, s, "SELECT COUNT(*) FROM jobs WHERE document_id = 30 AND state = 'queued' AND payload ->> '$.gave_up' = 1"); got != 1 {
		t.Errorf("%d jobs that know", got)
	}
}

func TestACopyKeptInsteadGoesWhereTheOldOneWas(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		set  string
		want string
	}{
		"in another folder":        {"note = 'private'", "2|0|0"},
		"not yet shared by a rule": {"note = 'private', awaiting_rules = 1", "2|1|0"},
	} {
		s := copyStore(t)
		kim, lee := oneFolder(t, s)
		exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
		exec(t, s, "UPDATE documents SET "+c.set+" WHERE id = 1")
		exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 30")
		do(t, s, newScan, api.PatchRequest{Collection: new(int64(1))})
		answerCopy(t, s, 7, "new")
		if got := folder(t, s, newScan); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		if !hidden(t, s, kim, newScan) {
			t.Errorf("%s: read by who could not read the old one", name)
		}
		if waits := c.want == "2|1|0"; hidden(t, s, lee, newScan) != waits {
			t.Errorf("%s: hidden from the old one's readers: %v", name, !waits)
		}
		undoKept(t, s, "new")
		if got := folder(t, s, newScan); got != "1|0|1" {
			t.Errorf("%s: after undo %s", name, got)
		}
	}
}

// unfiled makes the old scan the one that waits, never filed, beside a new one
// that is filed.
func unfiled(t *testing.T, s *Store) {
	t.Helper()
	exec(t, s, "UPDATE documents SET held = 1, status = 'needs_look', step = 'copy', reason = '' WHERE id = 1")
	exec(t, s, "UPDATE documents SET held = 0, status = 'ready', step = '' WHERE id = 30")
	exec(t, s, "UPDATE copy_pairs SET asks_id = 1")
}

func TestAnUnfiledScansFolderIsTakenOnlyWhereAPersonChoseItAndTheOtherIsNotFiled(t *testing.T) {
	t.Parallel()
	const failed = "needs_look', step = 'retry', reason = 'No text to classify"
	for name, c := range map[string]struct {
		old  string
		neu  string
		want string
	}{
		"parked":                               {"collection_id = 2", "ready", "1|0|0"},
		"waiting for the rules":                {"collection_id = 2, awaiting_rules = 1", "ready", "1|0|0"},
		"put there by a person":                {"collection_id = 2, set_by_person = 128", "ready", "1|0|0"},
		"parked, neither filed":                {"collection_id = 2", failed, "1|0|0"},
		"put there by a person, neither filed": {"collection_id = 2, set_by_person = 128", failed, "2|0|1"},
	} {
		s := copyStore(t)
		_, lee := oneFolder(t, s)
		unfiled(t, s)
		exec(t, s, "UPDATE documents SET status = '"+c.neu+"' WHERE id = 30")
		do(t, s, newScan, api.PatchRequest{Note: str("private")})
		exec(t, s, "UPDATE documents SET "+c.old+" WHERE id = 1")
		before := flags(t, s, newScan)
		answerCopy(t, s, 7, "new")
		if got := folder(t, s, newScan); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		if moved := c.want == "2|0|1"; hidden(t, s, lee, newScan) == moved {
			t.Errorf("%s: read in the old one's folder: %v", name, !moved)
		}
		undoKept(t, s, "new")
		if got := folder(t, s, newScan) + " " + flags(t, s, newScan); got != "1|0|0 "+before {
			t.Errorf("%s: after undo %s", name, got)
		}
	}
}

func TestAKeptScanThatWaitsForTheRulesAsksForItsFolder(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (1, 50, 'title', '"beta"')`)
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', awaiting_rules = 1 WHERE id = 1")
	answerCopy(t, s, 7, "new")
	if got := flags(t, s, newScan); got != "0|needs_look|collection|0" {
		t.Errorf("new scan %s", got)
	}
}

func TestATypedNoteGoesAlongOnlyWhereItsReadersCouldReadIt(t *testing.T) {
	t.Parallel()
	const (
		apart    = "UPDATE documents SET collection_id = 2 WHERE id = 1"
		together = "UPDATE documents SET collection_id = 1 WHERE id = 1"
	)
	typed := api.PatchRequest{Note: str("private"), AddTags: names("garden")}
	for name, c := range map[string]struct {
		answer string
		set    string
		on     int64 // the scan it was typed on, 0 for none
		note   string
		left   bool
	}{
		"old, where all could":                     {"old", together, newScan, "private", false},
		"old, where not all could":                 {"old", apart, newScan, "", true},
		"old, with nothing typed":                  {"old", apart, 0, "", false},
		"old, which the rules may yet file":        {"old", "UPDATE documents SET awaiting_rules = 1 WHERE id = 1", newScan, "", true},
		"old, with the same typed on it":           {"old", apart + "; UPDATE documents SET note = 'private' WHERE id = 1; INSERT INTO document_tags SELECT 1, id FROM tags WHERE name = 'garden'", newScan, "private", false},
		"new, where all could":                     {"new", together, oldScan, "private", false},
		"new, where not all could":                 {"new", apart, oldScan, "", true},
		"new, the old one seen by its owner alone": {"new", "UPDATE documents SET awaiting_rules = 1 WHERE id = 1", oldScan, "", true},
		"new, with nothing typed":                  {"new", apart, 0, "", false},
	} {
		s := copyStore(t)
		oneFolder(t, s)
		if c.answer == "new" {
			unfiled(t, s)
		} else {
			exec(t, s, "UPDATE documents SET held = 1, status = 'needs_look', step = 'copy' WHERE id = 1")
			exec(t, s, "UPDATE documents SET held = 0, status = 'ready', step = '' WHERE id = 30")
		}
		if c.on != 0 {
			do(t, s, c.on, typed)
		}
		exec(t, s, c.set)
		out := answerCopy(t, s, 7, c.answer)
		if got := get(t, s, answerer, out.Kept); got.Note != c.note || out.Left != c.left {
			t.Errorf("%s: note %q, left %v", name, got.Note, out.Left)
		}
	}
}

func TestUndoPutsAScanBackToWaitingForTheRules(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET awaiting_rules = 1 WHERE id = 30")
	exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
	answerCopy(t, s, 7, "new")
	undoKept(t, s, "new")
	if got := folder(t, s, newScan); got != "1|1|0" {
		t.Errorf("after undo %s", got)
	}
}

func TestUndoGivesNobodyWhatWasEditedOutOfTheOldScan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	edit := func(t *testing.T, s *Store) {
		do(t, s, newScan, api.PatchRequest{Note: str("private, and paid")})
	}
	accept := func(t *testing.T, s *Store) {
		if _, err := s.Confirm(ctx, answerer, newScan); err != nil {
			t.Fatal(err)
		}
	}
	number := api.PatchRequest{Attributes: map[string]api.AttributeChange{"number": {Text: str("INV-9")}}}
	for name, c := range map[string]struct {
		set   string // the new scan, and with a second statement the old one
		since func(t *testing.T, s *Store)
		want  string
	}{
		"edited": {"", edit, "2|0|1"},
		"edited, the new one still waiting for the rules": {"UPDATE documents SET awaiting_rules = 1 WHERE id = 30", edit, "2|0|1"},
		"edited, and only the rules to wait for":          {"UPDATE documents SET awaiting_rules = 1 WHERE id = 30; UPDATE documents SET collection_id = 1 WHERE id = 1", edit, "1|0|1"},
		"the old one's question accepted":                 {"UPDATE documents SET status = 'needs_look', step = 'sender', reason = 'Is it Harbour Glass?' WHERE id = 1", accept, "2|0|1"},
		"its own unread pages accepted":                   {"UPDATE documents SET missed_pages = '[2]' WHERE id = 30", accept, "1|0|0"},
		"a detail filled in by Archive": {"", func(t *testing.T, s *Store) {
			exec(t, s, `INSERT INTO history (document_id, at, field, old, new) VALUES (30, 60, 'number', NULL, '"INV-9"')`)
			exec(t, s, `INSERT INTO history (document_id, at, field, old, new) VALUES (30, 60, 'a100', '[]', '[{"id":1,"name":"Chess"}]')`)
		}, "1|0|0"},
		"a detail added by someone whose account is gone": {"", func(t *testing.T, s *Store) { goneEdit(t, s, newScan, number) }, "2|0|1"},
		"a detail added and taken off by someone whose account is gone": {"", func(t *testing.T, s *Store) {
			goneEdit(t, s, newScan, number)
			if _, err := s.Undo(ctx, answerer, entry(t, s, newScan, "number")); err != nil {
				t.Fatal(err)
			}
		}, "2|0|1"},
		"a detail filled in by Archive and taken off by a person": {"", func(t *testing.T, s *Store) {
			exec(t, s, `INSERT INTO document_details (document_id, attribute_id, text) SELECT 30, id, 'INV-9' FROM attributes WHERE key = 'number'`)
			exec(t, s, `INSERT INTO history (document_id, at, field, old, new) VALUES (30, 60, 'number', NULL, '"INV-9"')`)
			if _, err := s.Undo(ctx, answerer, entry(t, s, newScan, "number")); err != nil {
				t.Fatal(err)
			}
		}, "1|0|0"},
		"a detail changed by Archive": {"", func(t *testing.T, s *Store) {
			exec(t, s, `INSERT INTO history (document_id, at, field, old, new) VALUES (30, 60, 'title', '"beta"', '"Bill"')`)
		}, "2|0|1"},
		"put in Trash and back": {"", func(t *testing.T, s *Store) {
			if err := errors.Join(s.MoveToTrash(ctx, answerer, newScan), s.Restore(ctx, answerer, newScan)); err != nil {
				t.Fatal(err)
			}
		}, "1|0|0"},
	} {
		s := copyStore(t)
		exec(t, s, "UPDATE documents SET collection_id = 2, note = 'private' WHERE id = 1")
		if c.set != "" {
			exec(t, s, c.set)
		}
		answerCopy(t, s, 7, "new")
		c.since(t, s)
		undoKept(t, s, "new")
		if got := folder(t, s, newScan); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestUndoTakesEverythingBackForWhoSeesOnlyTheOldFolder(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
	do(t, s, oldScan, api.PatchRequest{Attributes: map[string]api.AttributeChange{"number": {Text: str("INV-9")}}})
	before := filedAs(t, s, newScan)
	out := answerCopy(t, s, 7, "new")
	p := authz.Principal{UserID: 5, Collections: []int64{2}, Perms: answerer.Perms}
	if _, err := s.Undo(context.Background(), p, out.Entry); err != nil && !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if got := filedAs(t, s, newScan); got != before {
		t.Errorf("after undo\n%s\nwant\n%s", got, before)
	}
}

func TestTheOldCopyTakesNothingItsReadersCouldNotRead(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	_, lee := oneFolder(t, s)
	exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
	do(t, s, newScan, api.PatchRequest{Note: str("private"), AddTags: names("garden")})
	if !answerCopy(t, s, 7, "old").Left {
		t.Error("does not say that the note stayed")
	}
	if got := get(t, s, lee, oldScan); got.Note != "" || len(got.Tags) != 2 {
		t.Errorf("reads %q %v", got.Note, got.Tags)
	}
	if got := one[string](t, s, "SELECT note FROM documents WHERE id = 30"); got != "private" {
		t.Errorf("the dropped scan holds %q", got)
	}
}

func TestUndoDoesNotTellOfALaterAnswerAboutAnotherScan(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	out := answerCopy(t, s, 7, "both")
	paper(t, s, 31, 2, "third.pdf", "needs_look", "copy", 1)
	pair(t, s, 8, newScan, 31, 31, "open")
	answerCopy(t, s, 8, "both")
	if _, err := s.Undo(context.Background(), oneSided, out.Entry); !errors.Is(err, refusedMovedOn) {
		t.Errorf("undo: %v", err)
	}
}

func TestAThirdCopyTakesOverFromAScanKeptBefore(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]struct{ before, since string }{
		"with a question":     {"UPDATE documents SET status = 'needs_look', step = 'date' WHERE id = 1", ""},
		"with unread pages":   {"UPDATE documents SET missed_pages = '[2]' WHERE id = 30", ""},
		"that failed a rerun": {"", "UPDATE documents SET status = 'needs_look', step = 'retry' WHERE id = 30"},
	} {
		s := copyStore(t)
		exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (1, 50, 'title', '"beta"')`)
		for i, q := range []string{set.before, set.since} {
			if q != "" {
				exec(t, s, q)
			}
			if i == 0 {
				answerCopy(t, s, 7, "new")
			}
		}
		paper(t, s, 31, 1, "third.pdf", "needs_look", "copy", 1)
		pair(t, s, 8, newScan, 31, 31, "open")
		answerCopy(t, s, 8, "new")
		if got := get(t, s, answerer, 31); got.Title != "beta" || got.Sender == nil {
			t.Errorf("%s: third scan %q %v", name, got.Title, got.Sender)
		}
		if n := one[int](t, s, "SELECT COUNT(*) FROM jobs WHERE document_id = 31 AND kind = 'classify'"); n != 0 {
			t.Errorf("%s: the AI files it again", name)
		}
	}
}

func TestAnAnsweredCopyQuestionSaysThatItWasAnswered(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	answerCopy(t, s, 7, "new")
	var said *refusal
	if _, err := s.AnswerCopy(context.Background(), answerer, 7, "old"); !errors.As(err, &said) || said.Text() != "This question has been answered already." {
		t.Errorf("answered twice: %v", err)
	}
}

func TestWhatAPersonClearedOnTheOldCopyIsClearedOnTheNewOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET held = 0, status = 'ready', step = '', doc_date = '2026-03-04', sender_id = 11 WHERE id = 30")
	amount := func(id int64) map[string]api.AttributeChange {
		return map[string]api.AttributeChange{"amount": {Amount: &api.AmountValue{Figure: "84.20", Currency: "EUR"}}}
	}
	do(t, s, newScan, api.PatchRequest{Attributes: amount(newScan)})
	exec(t, s, "DELETE FROM document_by_hand WHERE document_id = 30")
	do(t, s, oldScan, api.PatchRequest{Attributes: amount(oldScan)})
	hid := one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = 1 AND field LIKE '%amount%'")
	if _, err := s.Undo(ctx, answerer, hid); err != nil {
		t.Fatal(err)
	}
	exec(t, s, "INSERT OR IGNORE INTO document_by_hand (document_id, attribute_id) SELECT 1, id FROM attributes WHERE key = 'amount'")
	run(t, s, "UPDATE documents SET doc_date = NULL, sender_id = NULL, set_by_person = ? WHERE id = 1", int64(markOf("date")|markOf("sender")))
	old, before := filedAs(t, s, oldScan), filedAs(t, s, newScan)
	answerCopy(t, s, 7, "new")
	if got := filedAs(t, s, newScan); got != old {
		t.Errorf("new scan holds\n%s\nwant\n%s", got, old)
	}
	undoKept(t, s, "new")
	if got := filedAs(t, s, newScan); got != before {
		t.Errorf("after undo\n%s\nwant\n%s", got, before)
	}
}

func TestAKeptNewScanAsksAboutItsUnreadPagesUntilTheyAreAccepted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const (
		told    = "needs_look|retry|Page 2 could not be read|2"
		settled = "ready|||0"
		asking  = "UPDATE documents SET held = 0, status = 'needs_look', step = 'retry', reason = 'Page 2 could not be read', ai_blocked = 2 WHERE id = 30"
	)
	state := func(s *Store) string {
		return one[string](t, s, "SELECT concat_ws('|', status, step, reason, ai_blocked) FROM documents WHERE id = 30")
	}
	accept := func(s *Store) {
		if _, err := s.Confirm(ctx, answerer, newScan); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		before func(s *Store)
		want   string
	}{
		"accepted": {func(s *Store) {
			exec(t, s, asking)
			accept(s)
		}, settled},
		"accepted, then held by an undo": {func(s *Store) {
			answerCopy(t, s, 7, "new")
			accept(s)
			undoKept(t, s, "new")
		}, settled},
		"accepted, taken back, then held by an undo": {func(s *Store) {
			answerCopy(t, s, 7, "new")
			accept(s)
			if _, err := s.Undo(ctx, answerer, one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = 30 AND field = 'confirmed'")); err != nil {
				t.Fatal(err)
			}
			undoKept(t, s, "new")
		}, told},
		"accepted, held by an undo, then read again": {func(s *Store) {
			answerCopy(t, s, 7, "new")
			accept(s)
			undoKept(t, s, "new")
			exec(t, s, "INSERT INTO history (document_id, at, user_id, field) VALUES (30, 60, 1, 'reread')")
		}, told},
		"accepted, then asked about again": {func(s *Store) {
			exec(t, s, asking)
			accept(s)
			exec(t, s, asking)
		}, told},
		"accepted, then waiting on a doubt": {func(s *Store) {
			exec(t, s, asking)
			accept(s)
			exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Unsure' WHERE id = 30")
			exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 30")
		}, settled},
		"accepted for want of a key": {func(s *Store) {
			exec(t, s, "UPDATE documents SET held = 0, status = 'needs_look', step = 'retry', reason = 'Set a model and its key in Settings', ai_blocked = 1 WHERE id = 30")
			accept(s)
		}, told},
		"accepted for a doubt": {func(s *Store) {
			exec(t, s, "UPDATE documents SET held = 0, status = 'needs_look', step = 'retry', reason = 'Is it 84.20?' WHERE id = 30")
			exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 30")
			accept(s)
		}, told},
		"filed with nobody told": {func(s *Store) {
			exec(t, s, "UPDATE documents SET held = 0, status = 'ready', step = '' WHERE id = 30")
		}, told},
	} {
		s := copyStore(t)
		exec(t, s, "UPDATE documents SET missed_pages = '[2]' WHERE id = 30")
		exec(t, s, `INSERT INTO jobs (document_id, kind, state, payload, created_at, updated_at) VALUES (30, 'classify', 'done', '{"gave_up":true}', 1, 1)`)
		c.before(s)
		before := state(s)
		answerCopy(t, s, 7, "new")
		if got := state(s); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		undoKept(t, s, "new")
		if got := state(s); got != before {
			t.Errorf("%s: after undo %s, want %s", name, got, before)
		}
	}
}

func TestAKeptNewScanWithUnreadPagesAlsoAsksWhatTheOldOneAsked(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]string{
		"date":  "step = 'date', reason = 'Which date?', doc_date = NULL",
		"title": `step = 'retry', reason = 'The title may be wrong', doubts = '[{"field":"title","why":"The title may be wrong"}]'`,
	} {
		s := copyStore(t)
		exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (1, 50, 'title', '"beta"')`)
		exec(t, s, "UPDATE documents SET status = 'needs_look', "+set+" WHERE id = 1")
		exec(t, s, "UPDATE documents SET doubt = 1 WHERE id = 1 AND step = 'retry'")
		exec(t, s, "UPDATE documents SET missed_pages = '[2]' WHERE id = 30")
		answerCopy(t, s, 7, "new")
		r, err := s.Review(context.Background(), answerer, newScan)
		if err != nil {
			t.Fatal(err)
		}
		if r.Cause != "unread_pages" || len(r.Doubts) != 2 || r.Doubts[0].Field != name || r.Doubts[1].Field != "read" {
			t.Errorf("%s: asks %s %+v", name, r.Cause, r.Doubts)
		}
	}
}

func TestACorrectionLeavesUnreadPagesAndAMissingDateToBeAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := copyStore(t)
	exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (1, 50, 'title', '"beta"')`)
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'date', reason = 'Which date?', doc_date = NULL WHERE id = 1")
	exec(t, s, "UPDATE documents SET missed_pages = '[2]' WHERE id = 30")
	answerCopy(t, s, 7, "new")
	do(t, s, newScan, api.PatchRequest{Title: str("Window guarantee")})
	r, err := s.Review(ctx, answerer, newScan)
	if err != nil {
		t.Fatal(err)
	}
	if r.Cause != "unread_pages" || len(r.Doubts) != 2 || r.Doubts[0].Field != "date" || r.Doubts[1].Field != "read" {
		t.Fatalf("after a correction it asks %q %+v", r.Cause, r.Doubts)
	}
	do(t, s, newScan, api.PatchRequest{Date: str("2026-02-03"), Confirm: true})
	if got := flags(t, s, newScan); got != "0|ready||0" {
		t.Errorf("once answered it is %s", got)
	}
	if n := one[int](t, s, "SELECT COUNT(*) FROM history WHERE document_id = 30 AND field = 'confirmed' AND old ->> '$.reason' = 'Page 2 could not be read'"); n != 1 {
		t.Errorf("%d acceptances of the pages", n)
	}
}

func TestTheNotesOfTwoScansAreJoinedWithoutSayingOrLosingAnything(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ old, neu, want string }{
		"written on after an undo": {"private", "private, paid", "private, paid"},
		"joined before":            {"private\n\npaid", "paid", "private\n\npaid"},
		"a word in another word":   {"paid", "unpaid", "paid\n\nunpaid"},
		"a longer figure":          {"Paid 84", "Paid 84.20", "Paid 84\n\nPaid 84.20"},
		"said to be otherwise":     {"paid", "not paid", "paid\n\nnot paid"},
	} {
		for _, answer := range []string{"new", "old"} {
			s := copyStore(t)
			do(t, s, oldScan, api.PatchRequest{Note: str(c.old)})
			do(t, s, newScan, api.PatchRequest{Note: str(c.neu)})
			out := answerCopy(t, s, 7, answer)
			if got := get(t, s, answerer, out.Kept).Note; got != c.want || out.Left {
				t.Errorf("%s, %s kept: %q, left %v", name, answer, got, out.Left)
			}
		}
	}
}

func TestAJoinedNoteOverTheLimitCanBeCorrectedButNotMadeLonger(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	do(t, s, oldScan, api.PatchRequest{Note: str(strings.Repeat("a", 1500))})
	do(t, s, newScan, api.PatchRequest{Note: str(strings.Repeat("b", 1500))})
	answerCopy(t, s, 7, "new")
	joined := get(t, s, answerer, newScan).Note
	corrected := "c" + joined[1:]
	do(t, s, newScan, api.PatchRequest{Note: str(corrected)})
	if _, err := s.Edit(context.Background(), answerer, newScan, api.PatchRequest{Note: str(corrected + "d")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("made longer: %v", err)
	}
	if got := get(t, s, answerer, newScan).Note; got != corrected {
		t.Errorf("the note holds %d characters", len(got))
	}
}

func TestAnAnswerSaysWhenWhatAPersonSetGoesWithTheDroppedScan(t *testing.T) {
	t.Parallel()
	title := api.PatchRequest{Title: str("Window guarantee")}
	clubs := api.PatchRequest{Attributes: map[string]api.AttributeChange{"a100": {Refs: names("Chess")}}}
	never := func(t *testing.T, s *Store) {
		unfiled(t, s)
		exec(t, s, "UPDATE documents SET collection_id = 2 WHERE id = 1")
	}
	for name, c := range map[string]struct {
		set      func(t *testing.T, s *Store)
		old, neu api.PatchRequest
		answer   string
		want     bool
	}{
		"a title":                           {nil, api.PatchRequest{}, title, "old", true},
		"a date":                            {nil, api.PatchRequest{}, api.PatchRequest{Date: str("2026-02-03")}, "old", true},
		"people":                            {nil, api.PatchRequest{}, api.PatchRequest{People: &[]api.SetRef{{Name: "Alex"}}}, "old", true},
		"an attribute of their own":         {nil, api.PatchRequest{}, clubs, "old", true},
		"a folder":                          {nil, api.PatchRequest{}, api.PatchRequest{Collection: new(int64(2))}, "old", true},
		"a title, with another on the kept": {nil, api.PatchRequest{Title: str("Window")}, title, "new", true},
		"a title on one never filed, from another folder": {never, title, api.PatchRequest{}, "new", true},
		"a title, taken over":                             {nil, title, api.PatchRequest{}, "new", false},
		"the same on both":                                {nil, title, title, "old", false},
		"a date taken off":                                {func(t *testing.T, s *Store) { exec(t, s, "UPDATE documents SET doc_date = '2026-02-03' WHERE id = 30") }, api.PatchRequest{}, api.PatchRequest{Date: str("")}, "old", false},
		"set by Archive":                                  {func(t *testing.T, s *Store) { exec(t, s, "UPDATE documents SET doc_date = '2026-02-03' WHERE id = 30") }, api.PatchRequest{}, api.PatchRequest{}, "old", false},
	} {
		s := copyStore(t)
		exec(t, s, "UPDATE documents SET held = 0, status = 'ready', step = '' WHERE id = 30")
		oneFolder(t, s)
		if c.set != nil {
			c.set(t, s)
		}
		for id, r := range map[int64]api.PatchRequest{oldScan: c.old, newScan: c.neu} {
			if _, err := s.Edit(context.Background(), answerer, id, r); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if got := answerCopy(t, s, 7, c.answer).Left; got != c.want {
			t.Errorf("%s: left %v", name, got)
		}
	}
}

func TestUndoAsksForNoFolderOfAScanThatStaysInOne(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "UPDATE documents SET held = 0, awaiting_rules = 1, step = 'collection', reason = 'Choose a collection' WHERE id = 30")
	exec(t, s, `INSERT INTO history (document_id, at, field, new) VALUES (30, 50, 'title', '"scan"')`)
	for _, edited := range []bool{false, true} {
		answerCopy(t, s, 7, "new")
		if edited {
			do(t, s, newScan, api.PatchRequest{Note: str("private")})
		}
		undoKept(t, s, "new")
		want := "0|needs_look|collection|0 1|1|0"
		if edited {
			want = "0|ready||0 1|0|1"
		}
		if got := flags(t, s, newScan) + " " + folder(t, s, newScan); got != want {
			t.Errorf("edited %v: %s, want %s", edited, got, want)
		}
	}
}

func TestUndoOfKeepingBothLeavesAPaperAPersonAccepted(t *testing.T) {
	t.Parallel()
	s := copyStore(t)
	exec(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (30, 1, 'Guarantee', 'layer')")
	answerCopy(t, s, 7, "both")
	exec(t, s, "UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Processing failed after several tries' WHERE id = 30")
	exec(t, s, "UPDATE jobs SET state = 'failed' WHERE document_id = 30")
	if _, err := s.Confirm(context.Background(), answerer, newScan); err != nil {
		t.Fatal(err)
	}
	undoKept(t, s, "new")
	if got := flags(t, s, newScan) + ", " + pairs(t, s); got != "0|ready||0, 7 open" {
		t.Errorf("after undo %s", got)
	}
}

// byNoa has someone do something whose account is then deleted.
func byNoa(t *testing.T, s *Store, do func(p authz.Principal) error) {
	t.Helper()
	exec(t, s, "INSERT INTO users (id, email, name, created_at) VALUES (6, 'noa@example.com', 'Noa', 1)")
	run(t, s, "INSERT INTO groups (id, name, perms) VALUES (106, 'Admins', ?)", int64(authz.ManageSettings|authz.ManageUsers))
	exec(t, s, "INSERT INTO group_members (group_id, user_id) VALUES (106, 2)")
	p := answerer
	p.UserID = 6
	if err := errors.Join(do(p), (&auth.Service{DB: s.db}).DeleteUser(context.Background(), 6)); err != nil {
		t.Fatal(err)
	}
}

func goneEdit(t *testing.T, s *Store, doc int64, r api.PatchRequest) {
	t.Helper()
	byNoa(t, s, func(p authz.Principal) error {
		_, err := s.Edit(context.Background(), p, doc, r)
		return err
	})
}

func TestNothingDoneByADeletedAccountIsAFiling(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	edit := func(r api.PatchRequest) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) { goneEdit(t, s, oldScan, r) }
	}
	for name, do := range map[string]func(*testing.T, *Store){
		"an edit": edit(api.PatchRequest{AddTags: names("garden")}),
		"an edit taken back": func(t *testing.T, s *Store) {
			goneEdit(t, s, oldScan, api.PatchRequest{Title: str("Window guarantee")})
			if _, err := s.Undo(ctx, answerer, entry(t, s, oldScan, "title")); err != nil {
				t.Fatal(err)
			}
		},
		"an account split off": func(t *testing.T, s *Store) {
			byNoa(t, s, func(p authz.Principal) error {
				return s.db.Write(ctx, func(tx *sql.Tx) error { return LogSplit(ctx, tx, p, "account", "b", 60, []int64{oldScan}) })
			})
		},
		"put in Trash and back": func(t *testing.T, s *Store) {
			byNoa(t, s, func(p authz.Principal) error {
				p.Perms |= authz.Restore
				return errors.Join(s.MoveToTrash(ctx, p, oldScan), s.Restore(ctx, p, oldScan))
			})
			exec(t, s, "UPDATE copy_pairs SET state = 'open'")
		},
	} {
		s := copyStore(t)
		_, lee := oneFolder(t, s)
		unfiled(t, s)
		exec(t, s, "UPDATE documents SET held = 0, step = 'retry', reason = 'No text to classify', collection_id = 2 WHERE id = 1")
		do(t, s)
		answerCopy(t, s, 7, "new")
		if !hidden(t, s, lee, newScan) {
			t.Errorf("%s: the filed scan went to the folder of one never filed", name)
		}
	}
}
