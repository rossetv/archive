package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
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

// notedPDF is one page of text with a note typed onto it.
func notedPDF(text, note string) []byte {
	body := func(s string, y int) string { return fmt.Sprintf("BT /F1 12 Tf 2 %d Td (%s) Tj ET", y, s) }
	stream := func(dict, s string) string {
		return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(s), s)
	}
	const res = "/Resources << /Font << /F1 3 0 R >> >>"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 5 0 R /Annots [6 0 R] " + res + " >>",
		stream("", body(text, 700)),
		"<< /Type /Annot /Subtype /FreeText /Contents (" + note + ") /Rect [50 600 350 624] /AP << /N 7 0 R >> >>",
		stream("/Type /XObject /Subtype /Form /BBox [0 0 300 24] "+res, body(note, 5)),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

// filedUnchecked uploads files, waits until each is dealt with, and then owes
// them all a look for notes.
func (e *env) filedUnchecked(t *testing.T, files ...[]byte) []int64 {
	t.Helper()
	e.p.rereadWait = time.Millisecond
	ids := make([]int64, len(files))
	for i, f := range files {
		ids[i] = e.upload(t, fmt.Sprintf("paper%d.pdf", i), f)
	}
	e.jobsIdle(t)
	for _, id := range ids {
		e.exec(t, `INSERT INTO notes_unchecked (document_id) VALUES (?)`, id)
	}
	return ids
}

func (e *env) reread(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e.p.RereadNoted(ctx)
	if ctx.Err() != nil {
		t.Fatal("still looking for notes")
	}
	e.jobsIdle(t)
}

func TestOnlyPDFsWithNotesAreReadAgainAndEachIsAskedOnce(t *testing.T) {
	e := newEnv(t, 0)
	ids := e.filedUnchecked(t, []byte("%PDF-1.4\nbroken"), pdfOf(billText),
		notedPDF(billText, "Kept for the loan"), notedPDF(billText, "Paid in cash"))
	broken, binned, noted := ids[0], ids[2], ids[3]
	title, date := "Cellar bill", "2023-05-05"
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, noted, api.PatchRequest{Title: &title}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, binned)
	e.fake.set("title", "Water bill")
	e.fake.set("date", date)

	e.reread(t)
	ocr, _, _ := e.calls()
	if !slices.Equal(ocr, []int{1}) {
		t.Fatalf("pages per OCR call %v, want the one noted paper outside the Trash", ocr)
	}
	got := e.str(t, `SELECT title || '|' || doc_date || '|' || status FROM documents WHERE id = ?`, noted)
	if want := title + "|" + date + "|ready"; got != want {
		t.Errorf("after reading again %q, want %q", got, want)
	}
	if left := e.str(t, `SELECT group_concat(document_id) FROM notes_unchecked`); left != fmt.Sprint(binned) {
		t.Errorf("still owed a look: %s, want only the one in the Trash, not the broken %d", left, broken)
	}

	// After a restart, with the paper put back.
	e.restore(t, binned)
	e.reread(t)
	if ocr, _, _ := e.calls(); len(ocr) != 2 {
		t.Errorf("pages per OCR call %v, want one more, for the paper put back", ocr)
	}
}

func TestNotesAreNotReadWithoutAnAIOrWhilePapersAreFiled(t *testing.T) {
	e := newEnv(t, 0)
	id := e.filedUnchecked(t, notedPDF(billText, "Paid in cash"))[0]
	next := func(want bool) {
		t.Helper()
		if _, asked, err := e.p.rereadNext(context.Background()); err != nil || asked != want {
			t.Fatalf("looked at a file: %v, %v; want %v", asked, err, want)
		}
	}
	e.noKey.Store(true)
	next(false)
	e.noKey.Store(false)
	e.exec(t, `INSERT INTO jobs (document_id, kind, payload, state, created_at, updated_at) VALUES (?, 'embed', '{}', 'running', 1, 1)`, id)
	next(false)
	if got := e.str(t, `SELECT (SELECT COUNT(*) FROM notes_unchecked) || ' ' || status FROM documents WHERE id = ?`, id); got != "1 ready" {
		t.Fatalf("%q, want the paper still owed a look and untouched", got)
	}
	e.exec(t, `DELETE FROM jobs WHERE state = 'running'`)
	next(true)
	e.jobsIdle(t)
	if ocr, _, _ := e.calls(); len(ocr) != 1 {
		t.Errorf("OCR calls %v", ocr)
	}
}

func TestAFailedRereadLeavesThePaperAsItWas(t *testing.T) {
	for name, fail := range map[string]func(e *env){
		"reading": func(e *env) { e.fake.status = 400 },
		"filing":  func(e *env) { e.fake.refuse = func(string) bool { return true } },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.filedUnchecked(t, notedPDF(billText, "Paid in cash"))[0]
			e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Two tags fit.' WHERE id = ?`, id)
			e.exec(t, `UPDATE documents SET doubt = 1 WHERE id = ?`, id)
			before := func() string {
				return e.str(t, `SELECT concat_ws('|', status, step, reason, doubt, title, ai_blocked) FROM documents WHERE id = ?`, id)
			}
			was := before()
			e.fake.mu.Lock()
			fail(e)
			e.fake.mu.Unlock()
			e.reread(t)
			if got := before(); got != was {
				t.Errorf("after a failed reading %q, was %q", got, was)
			}
			// The history says the pages were read again only where they were.
			want := "0"
			if name == "filing" {
				want = "1"
			}
			if got := e.str(t, `SELECT COUNT(*) FROM history WHERE document_id = ? AND field = 'reread'`, id); got != want {
				t.Errorf("%s entries of reading again, want %s", got, want)
			}
		})
	}
}

