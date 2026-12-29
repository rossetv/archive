package pipeline

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/store"
)

func TestOnlyAPaperThatWaitsForADateItDoesNotHaveIsReleased(t *testing.T) {
	e := newEnv(t, 0)
	e.exec(t, `UPDATE attributes SET ask = 1 WHERE builtin = 'sender'`)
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
		"an archive date entry":       paper(missing, "", history(`NULL, 0, 'date', NULL`)),
		"held question of a tag only": paper(missing, "", `INSERT INTO held_questions VALUES (?, 'date', 'The date is missing', '[{"field":"date","why":""},{"field":"tag","why":"Two tags fit."}]', 0, 1)`),
	}
	kept := map[string]int64{
		"an unusable date offered": paper(why, `[{"field":"date","why":"No date is printed.","others":[{"value":"1200-01-01"}]}]`),
		"a date that was read":     paper("The date on this document could not be used", ""),
		"the model's own reason":   paper("Most of it is faint.", offered),
		"a date set by a person":   paper(missing, "", `UPDATE documents SET set_by_person = 2 WHERE id = ?`),
		"a date a person answered": paper(missing, "", history(`1, 0, 'date', NULL`)),
		"a date Claude answered":   paper(missing, "", history(`NULL, 1, 'date', NULL`)),
		"an answer that was undone": paper(missing, "",
			history(`NULL, 0, 'date', 2`)),
		"a paper a person confirmed": paper(missing, "", history(`1, 0, 'confirmed', NULL`)),
		"a stored date":              paper(missing, "", `UPDATE documents SET doc_date = '2026-01-02' WHERE id = ?`),
		"unread pages":               paper(missing, "", `UPDATE documents SET missed_pages = '[2]' WHERE id = ?`),
		"stopped by the AI":          paper(missing, "", `UPDATE documents SET ai_blocked = 1 WHERE id = ?`),
		"a job to do":                paper(missing, "", `INSERT INTO jobs (document_id, kind, payload, run_after, created_at, updated_at) VALUES (?, 'embed', '{}', 4102444800, 1, 1)`),
		"waiting for the rules":      paper(missing, "", `UPDATE documents SET awaiting_rules = 1 WHERE id = ?`),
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
		if n := e.str(t, `SELECT COUNT(*) FROM history WHERE document_id = ? AND field = 'date' AND new = '"no date"' AND user_id IS NULL`, id); n != "1" {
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
	if got, want := state(noSender), "needs_look|sender|The sender is missing|0|"+tag; got != want {
		t.Errorf("no sender: %q, want %q", got, want)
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
