package pipeline

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz/system"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

func TestAnAnswerAboutTheOrderOfADateFollowsTheSender(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t, 2)
	e.fake.set("confidence", "low")
	e.fake.set("reason", "The date reads two ways")
	e.fake.set("date", "2022-04-02")
	e.fake.set("doubts", []any{anID{"field": "date", "why": "The date reads two ways", "printed": "04/02/2022",
		"others": []any{map[string]any{"value": "2022-02-04", "printed": "04/02/2022"}}}})
	papers := 0
	arrives := func(sender, want string) int64 {
		t.Helper()
		e.fake.set("sender", sender)
		papers++
		id := e.file(t, fmt.Sprintf("Received 04/02/2022 by post, no. %d", papers))
		if got := e.str(t, `SELECT status || ' ' || doc_date FROM documents WHERE id = ?`, id); got != want {
			t.Fatalf("a paper from %s is %q, want %q", sender, got, want)
		}
		return id
	}
	const asked, filed = "needs_look 2022-04-02", "ready 2022-02-04"

	first := arrives("Acme Energy", asked)
	date := "2022-02-04"
	if _, err := store.New(e.db).Edit(ctx, e.alex, first, api.PatchRequest{Date: &date, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	arrives("Acme Energy", filed)
	arrives("Acme Water", asked)

	senders := &taxonomy.Service{DB: e.db}
	id := func(name string) (id int64) {
		t.Helper()
		if err := e.db.R.QueryRow(`SELECT id FROM senders WHERE name = ?`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	undo := func() {
		t.Helper()
		if _, err := senders.Undo(ctx, system.Principal(), e.str(t, `SELECT batch FROM value_changes WHERE action <> 'undo' ORDER BY id DESC LIMIT 1`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := senders.Merge(ctx, system.Principal(), taxonomy.Sender, id("Acme Energy"), id("Acme Water")); err != nil {
		t.Fatal(err)
	}
	arrives("Acme Water", filed)
	undo()
	arrives("Acme Water", asked)
	arrives("Acme Energy", filed)
	if err := senders.Delete(ctx, system.Principal(), taxonomy.Sender, id("Acme Energy")); err != nil {
		t.Fatal(err)
	}
	arrives("Acme Energy", asked)
	undo()
	arrives("Acme Energy", filed)
}

func TestAWaitingPaperThatShowsItsOrderIsReleasedOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 0)
	e.exec(t, `INSERT INTO senders (id, name) VALUES (1, 'Acme Energy'), (2, 'Globex Water')`)
	const (
		stamp = "RECEIVED 04/02/2022 by post"
		shows = stamp + "\nRECEIVED 15/02/2022 by post"
		asked = "needs_look 2022-04-02"
		date  = `{"field":"date","why":"The date reads two ways","others":[{"value":"2022-02-04"}]}`
	)
	next := 0
	paper := func(text string, more ...string) int64 {
		next++
		for _, q := range append([]string{
			`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, status, step, reason, doubts, sender_id, doc_date)
				VALUES (?1, ` + fmt.Sprint(e.coll, ",", e.alex.UserID) + `, printf('%064d', ?1), 'upload', 1, 1, 'needs_look', 'retry', 'The date reads two ways', '[` + date + `]', 1, '2022-04-02')`,
			`UPDATE documents SET doubt = 1 WHERE id = ?1`,
			`INSERT INTO pages (document_id, page, text, source) VALUES (?1, 1, '` + text + `', 'layer')`,
		}, more...) {
			e.exec(t, q, next)
		}
		return int64(next)
	}
	history := func(values string) string {
		return `INSERT INTO history (document_id, at, user_id, via_claude, field, undone_at) SELECT ?1, 1, ` + values
	}
	job := func(kind string) string {
		return `INSERT INTO jobs (document_id, kind, payload, run_after, created_at, updated_at) VALUES (?1, '` + kind + `', '{}', 4102444800, 1, 1)`
	}
	broken := paper(shows, `UPDATE documents SET doubts = '{' WHERE id = ?1`)
	released := map[string]int64{
		"the other way than read": paper(shows),
		"as it was read":          paper(shows, `UPDATE documents SET doc_date = '2022-02-04', doubts = replace(doubts, '02-04', '04-02') WHERE id = ?1`),
		"a job to index it":       paper(shows, job("embed")),
		"a date of Archive's":     paper(shows, history(`NULL, 0, 'date', NULL`)),
	}
	kept := map[string]int64{
		"a date in words on it":         paper(stamp + "\nTax year to 4 February 2022"),
		"nothing on it settles it":      paper(stamp),
		"a tag in doubt too":            paper(shows, `UPDATE documents SET doubts = json_insert(doubts, '$[#]', json('{"field":"tag","why":"Two fit"}')) WHERE id = ?1`),
		"a job to file it":              paper(shows, job("classify")),
		"unread pages":                  paper(shows, `UPDATE documents SET missed_pages = '[2]' WHERE id = ?1`),
		"stopped by the AI":             paper(shows, `UPDATE documents SET ai_blocked = 1 WHERE id = ?1`),
		"waiting for the rules":         paper(shows, `UPDATE documents SET awaiting_rules = 1 WHERE id = ?1`),
		"in the Trash":                  paper(shows, `UPDATE documents SET trashed_at = 1 WHERE id = ?1`),
		"a date a person set":           paper(shows, `UPDATE documents SET set_by_person = 2 WHERE id = ?1`),
		"a date a person answered":      paper(shows, history(`1, 0, 'date', NULL`)),
		"a date Claude answered":        paper(shows, history(`NULL, 1, 'date', NULL`)),
		"an answer that was undone":     paper(shows, history(`NULL, 0, 'date', 2`)),
		"an acceptance that was undone": paper(shows, history(`1, 0, 'confirmed', 2`)),
	}
	// An answer about another paper of the sender, which files new papers only.
	kept["its sender's order is known"] = paper(stamp, `UPDATE documents SET sender_id = 2 WHERE id = ?1`)
	answered := paper(stamp, `UPDATE documents SET sender_id = 2, status = 'ready', doc_date = '2022-02-04' WHERE id = ?1`)
	e.exec(t, `INSERT INTO date_answers (document_id, form, day_first, asked, batch) VALUES (?, 'received // by post', 1, 1, 'b')`, answered)
	state := func(id int64) string {
		t.Helper()
		return e.str(t, `SELECT status || ' ' || doc_date FROM documents WHERE id = ?`, id)
	}
	release := func(ctx context.Context) error {
		return ReleaseDates(ctx, e.db, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	}
	e.exec(t, `INSERT INTO date_order_due SELECT id FROM documents`)
	if err := release(ctx); err != nil {
		t.Fatal(err)
	}
	for name, id := range released {
		if got := state(id); got != "ready 2022-02-04" {
			t.Errorf("%s: %q, want released", name, got)
		}
		if n := e.str(t, `SELECT COUNT(*) FROM history WHERE document_id = ? AND user_id IS NULL AND note LIKE '%as the paper itself shows'`, id); n != "1" {
			t.Errorf("%s: %s history lines that say why", name, n)
		}
	}
	for name, id := range kept {
		if got := state(id); got != asked {
			t.Errorf("%s: %q, want still asked", name, got)
		}
	}
	if got := state(broken); got != asked {
		t.Errorf("one that cannot be read: %q", got)
	}
	if n := e.str(t, `SELECT COUNT(*) FROM date_answers`); n != "1" {
		t.Errorf("%s answers known, want the one there was", n)
	}

	// Taken back, a paper stays the person's, whatever runs again; and none that waits later is the upgrade's.
	undone := released["the other way than read"]
	var entry int64
	if err := e.db.R.QueryRow(`SELECT id FROM history WHERE document_id = ? AND note IS NOT NULL`, undone).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(e.db).Undo(ctx, e.alex, entry); err != nil {
		t.Fatal(err)
	}
	later := paper(shows)
	e.exec(t, `INSERT OR IGNORE INTO date_order_due VALUES (?)`, undone)
	lines := e.str(t, `SELECT COUNT(*) FROM history`)
	if err := release(ctx); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]int64{"one taken back": undone, "one that waits since": later} {
		if got := state(id); got != asked {
			t.Errorf("%s: %q, want still asked", name, got)
		}
	}
	if got := e.str(t, `SELECT COUNT(*) FROM history`); got != lines {
		t.Errorf("the second run wrote history: %s lines, were %s", got, lines)
	}

	// Cut off, it carries on at the next start. One that cannot be filed keeps neither the others nor the start.
	fails, last := paper(shows), paper(shows)
	e.exec(t, `INSERT INTO date_order_due VALUES (?), (?), (?)`, later, fails, last)
	cut, cancel := context.WithCancel(ctx)
	cancel()
	if err := release(cut); err == nil {
		t.Error("a release that was cut off says it is done")
	}
	e.exec(t, `CREATE TRIGGER fails BEFORE INSERT ON history WHEN NEW.document_id = `+fmt.Sprint(fails)+` BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if err := release(ctx); err != nil {
		t.Errorf("one paper stops the start: %v", err)
	}
	for id, want := range map[int64]string{later: "ready 2022-02-04", fails: asked, last: "ready 2022-02-04"} {
		if got := state(id); got != want {
			t.Errorf("after a cut paper %d is %q, want %q", id, got, want)
		}
	}
	if n := e.str(t, `SELECT COUNT(*) FROM date_order_due`); n != "0" {
		t.Errorf("%s papers left to look at", n)
	}
}

func TestASenderIsAskedOnceAboutDatesWithAYearOfTwoDigits(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.fake.set("confidence", "low")
	e.fake.set("sender", "Borealis Grid")
	file := func(date, printed string) int64 {
		t.Helper()
		e.fake.set("date", date)
		unsure := unsureOf("date")
		unsure["printed"] = printed
		return e.doubted(t, "Received "+printed+" by post", unsure)
	}
	first := file("2026-04-02", "4.2.26")
	e.status(t, first, "needs_look")
	date := "2026-02-04"
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, first, api.PatchRequest{Date: &date, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	next := file("2026-05-03", "5.3.26")
	e.status(t, next, "ready")
	if got := e.str(t, `SELECT doc_date FROM documents WHERE id = ?`, next); got != "2026-03-05" {
		t.Errorf("date %s", got)
	}
}
