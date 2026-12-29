package pipeline

import (
	"cmp"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/store"
)

func TestOnlyAPaperThatWaitsForADateItDoesNotHaveIsReleased(t *testing.T) {
	e := newEnv(t, 0)
	e.exec(t, `UPDATE attributes SET ask = 1 WHERE builtin IN ('sender', 'tag')`)
	e.exec(t, `INSERT INTO senders (id, name) VALUES (1, 'Acme Energy')`)
	const (
		missing = "The date is missing"
		why     = "No date is printed."
		offered = `[{"field":"date","why":"No date is printed.","others":[{"value":"2026-03-11"}]}]`
		tag     = `[{"field":"tag","why":"Two tags fit."}]`
	)
	next := 0
	paper := func(reason, doubts string, more ...string) int64 {
		next++
		id := int64(next)
		e.exec(t, `INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, status, step, reason, doubts, sender_id)
			VALUES (?, ?, ?, ?, 'upload', 1, 1, 'needs_look', 'date', ?, ?, 1)`, id, e.coll, e.alex.UserID, fmt.Sprintf("%064d", id), reason, doubts)
		for _, q := range more {
			e.exec(t, q, id)
		}
		return id
	}
	history := func(values string) string {
		return `INSERT INTO history (document_id, at, user_id, via_claude, field, undone_at) SELECT ?, 1, ` + values
	}
	released := map[string]int64{
		"nothing to say":              paper(missing, ""),
		"a doubt's why":               paper(why, offered),
		"no sender either":            paper(missing, "", `UPDATE documents SET sender_id = NULL WHERE id = ?`),
		"a job to index it":           paper(missing, "", `INSERT INTO jobs (document_id, kind, payload, run_after, created_at, updated_at) VALUES (?, 'embed', '{}', 4102444800, 1, 1)`),
		"an archive date entry":       paper(missing, "", history(`NULL, 0, 'date', NULL`)),
		"held question of a tag only": paper(missing, "", `INSERT INTO held_questions VALUES (?, 'date', 'The date is missing', '[{"field":"date","why":""},{"field":"tag","why":"Two tags fit."}]', 0, 1)`),
	}
	kept := map[string]int64{
		"an unusable date offered": paper(why, `[{"field":"date","why":"No date is printed.","others":[{"value":"1200-01-01"}]}]`),
		"a date that was read":     paper("The date on this document could not be used", ""),
		"a date set by a person":   paper(missing, "", `UPDATE documents SET set_by_person = 2 WHERE id = ?`),
		"a date a person answered": paper(missing, "", history(`1, 0, 'date', NULL`)),
		"a date Claude answered":   paper(missing, "", history(`NULL, 1, 'date', NULL`)),
		"an answer that was undone": paper(missing, "",
			history(`NULL, 0, 'date', 2`)),
		"the date question confirmed": paper(missing, "", history(`1, 0, 'confirmed', NULL`)),
		"a stored date":               paper(missing, "", `UPDATE documents SET doc_date = '2026-01-02' WHERE id = ?`),
		"unread pages":                paper(missing, "", `UPDATE documents SET missed_pages = '[2]' WHERE id = ?`),
		"stopped by the AI":           paper(missing, "", `UPDATE documents SET ai_blocked = 1 WHERE id = ?`),
		"a job to file it":            paper(missing, "", `INSERT INTO jobs (document_id, kind, payload, run_after, created_at, updated_at) VALUES (?, 'classify', '{}', 4102444800, 1, 1)`),
		"waiting for the rules":       paper(missing, "", `UPDATE documents SET awaiting_rules = 1 WHERE id = ?`),
	}
	alsoTag := paper(missing, tag)
	noSender := paper(missing, tag, `UPDATE documents SET sender_id = NULL WHERE id = ?`)

	run := func() {
		t.Helper()
		e.exec(t, `INSERT OR IGNORE INTO date_release_due VALUES (1)`)
		if err := ReleaseDates(context.Background(), e.db, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	state := func(id int64) string {
		t.Helper()
		return e.str(t, `SELECT concat_ws('|', status, step, reason, doubt, doubts) FROM documents WHERE id = ?`, id)
	}
	run()
	for name, id := range released {
		if got := state(id); got != "ready|||0|" {
			t.Errorf("%s: %q, want released", name, got)
		}
		if n := e.str(t, `SELECT COUNT(*) FROM history WHERE document_id = ? AND field = 'date' AND new ->> '$.name' = 'no date' AND user_id IS NULL`, id); n != "1" {
			t.Errorf("%s: %s history entries saying there is no date", name, n)
		}
	}
	for name, id := range kept {
		if got := e.str(t, `SELECT status || '|' || step FROM documents WHERE id = ?`, id); got != "needs_look|date" {
			t.Errorf("%s: %q, want still asked", name, got)
		}
	}
	if got, want := state(alsoTag), "needs_look|retry|Two tags fit.|1|"+tag; got != want {
		t.Errorf("a tag doubt too: %q, want %q", got, want)
	}
	if got, want := state(noSender), "needs_look|retry|Two tags fit.|1|"+tag; got != want {
		t.Errorf("no sender, which nobody doubted: %q, want %q", got, want)
	}
	held := e.str(t, `SELECT step || '|' || reason || '|' || doubts FROM held_questions`)
	if want := `retry|Two tags fit.|[{"field":"tag","why":"Two tags fit."}]`; held != want {
		t.Errorf("held question %q, want %q", held, want)
	}

	entries := e.str(t, `SELECT COUNT(*) FROM history`)
	before := state(alsoTag) + state(noSender)
	run()
	if got := e.str(t, `SELECT COUNT(*) FROM history`); got != entries || state(alsoTag)+state(noSender) != before {
		t.Errorf("a second release changed something: %s history entries, were %s", got, entries)
	}

	// A paper that starts to wait later is not the upgrade's to release.
	later := paper(missing, "")
	if err := ReleaseDates(context.Background(), e.db, time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT status FROM documents WHERE id = ?`, later); got != "needs_look" {
		t.Errorf("a paper that waits after the release: %q", got)
	}

	// Undo brings the question back.
	var entry int64
	if err := e.db.R.QueryRow(`SELECT id FROM history WHERE document_id = ? AND field = 'date'`, released["nothing to say"]).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(e.db).Undo(context.Background(), e.alex, entry); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT status || '|' || step FROM documents WHERE id = ?`, released["nothing to say"]); got != "needs_look|date" {
		t.Errorf("after undo %q", got)
	}
}

func TestAReleasedPaperWaitsOnlyForWhatANewReadingWouldAsk(t *testing.T) {
	const (
		blank   = "The date line is blank, so the document date is unknown."
		pages   = "No issue date is shown, and pages 4 and 5 are not in the text."
		scan    = "Half of the page is illegible"
		date    = `{"field":"date","why":"No issue day appears on the pages provided.","others":[{"value":"2026-02-03","printed":"3 February"},{"value":"2026-03-04"}]}`
		bare    = `{"field":"date","why":"No issue day appears on the pages provided."}`
		person  = `{"field":"person","why":"Two people are named."}`
		sender  = `{"field":"sender","why":"Two firms are named.","value":"Acme Energy","others":[{"value":"Globex Water"}]}`
		expires = `{"field":"expires","why":"No end is printed."}`
		seen    = "Marked as having no date. No issue day appears on the pages provided"
	)
	for name, c := range map[string]struct {
		reason, doubts, change string
		want, says             string
		back                   string // the reason after Undo, where not the one before
	}{
		"no doubt named":         {blank, "", "", "ready|||0|", "Marked as having no date. The date line is blank, so the document date is unknown", ""},
		"a doubt in other words": {pages, "[" + bare + "]", "", "ready|||0|", seen, ""},
		"a person to name": {"The date is unclear.", "[" + date + "," + person + "]", "",
			"needs_look|retry|Two people are named.|1|[" + person + "]", seen + ". Seen on the paper: 3 Feb 2026 and 4 Mar 2026", ""},
		"a sender to check": {"The date is unclear.", "[" + date + "," + sender + "]", "",
			"needs_look|retry|Two firms are named.|1|[" + sender + "]", seen + ". Seen on the paper: 3 Feb 2026 and 4 Mar 2026", ""},
		"a sender to name": {"The date is unclear.", "[" + bare + "," + sender + "]", `UPDATE documents SET sender_id = NULL`,
			"needs_look|sender|Two firms are named.|0|[" + sender + "]", seen, ""},
		"a page nobody can read":   {scan, "[" + bare + "]", "", "needs_look|retry|" + scan + "|1|", seen, "No issue day appears on the pages provided."},
		"an end that is not there": {pages, "[" + bare + "," + expires + "]", `UPDATE attributes SET enabled = 1, ask = 1 WHERE key = 'expires'`, "ready|||0|", seen, ""},
		"a person since named":     {"Two people are named.", "[" + person + "," + bare + "]", `UPDATE documents SET set_by_person = 32`, "ready|||0|", seen, "No issue day appears on the pages provided."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			e.exec(t, `UPDATE attributes SET ask = 1 WHERE builtin IN ('sender', 'person')`)
			e.exec(t, `INSERT INTO senders (id, name) VALUES (1, 'Acme Energy')`)
			e.exec(t, `INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, status, step, reason, doubts, sender_id)
				VALUES (1, ?, ?, ?, 'upload', 1, 1, 'needs_look', 'date', ?, ?, 1)`, e.coll, e.alex.UserID, fmt.Sprintf("%064d", 1), c.reason, c.doubts)
			if c.change != "" {
				e.exec(t, c.change)
			}
			e.exec(t, `INSERT OR IGNORE INTO date_release_due VALUES (1)`)
			if err := ReleaseDates(context.Background(), e.db, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)); err != nil {
				t.Fatal(err)
			}
			state := func() string {
				return e.str(t, `SELECT concat_ws('|', status, step, reason, doubt, doubts) FROM documents`)
			}
			if got := state(); got != c.want {
				t.Errorf("released as %q, want %q", got, c.want)
			}
			s := store.New(e.db)
			doc, err := s.Get(context.Background(), e.alex, 1)
			if err != nil || len(doc.History) != 1 || doc.History[0].What != c.says {
				t.Fatalf("history %+v, %v", doc.History, err)
			}
			if _, err := s.Undo(context.Background(), e.alex, doc.History[0].ID); err != nil {
				t.Fatal(err)
			}
			doubts := c.doubts
			switch name {
			case "an end that is not there", "a person since named":
				doubts = "[" + bare + "]"
			}
			if got, want := state(), "needs_look|date|"+cmp.Or(c.back, c.reason)+"|0|"+doubts; got != want {
				t.Errorf("after undo %q, want %q", got, want)
			}
		})
	}
}
