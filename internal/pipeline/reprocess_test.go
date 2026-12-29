package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/store"
)

// held is a run's record of one document's write.
type held struct {
	stopped  bool
	outcomes []reprocess.Outcome
}

func (h *held) Go(*sql.Tx) (bool, error) { return !h.stopped, nil }

func (h *held) End(_ *sql.Tx, o reprocess.Outcome) error {
	h.outcomes = append(h.outcomes, o)
	return nil
}

// run is a run over the details, of the attribute with key or else of an
// instruction, stored so that its batch can be undone.
func (e *env) run(t *testing.T, way, key string, text bool, details ...string) reprocess.Run {
	t.Helper()
	r := reprocess.Run{Way: way, Key: key, Scope: reprocess.Scope{Details: details, Text: text},
		Rules: []string{"Write it so."}, Provider: ai.OpenAI, Model: "fake-model"}
	r.Batch = "batch-" + e.str(t, `SELECT COUNT(*) FROM reprocess_runs`)
	if key != "" {
		r.Rules = []string{"The rule.", key}
		if _, err := fmt.Sscan(e.str(t, `SELECT id FROM attributes WHERE key = ?`, key), &r.AttributeID); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(t, `INSERT OR IGNORE INTO reprocess_runs (batch, way, name, scope, rate, state, started_at)
		VALUES (?, 'redo', 'x', '{}', 'half', 'ended', 1)`, r.Batch)
	return r
}

func (e *env) sent(t *testing.T, r reprocess.Run, doc int64) []byte {
	t.Helper()
	_, hash, need, err := e.p.Ask(context.Background(), r, doc)
	if err != nil || need != reprocess.Send {
		t.Fatalf("ask: need %v, %v", need, err)
	}
	return hash
}

// answerTo is an answer to a redo: the details named in change, with values by
// the name the form gives them.
func answerTo(values map[string]any, change ...string) json.RawMessage {
	m := map[string]any{"change": change, "unsure": []string{}}
	for k, v := range values {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return b
}

func (e *env) use(t *testing.T, r reprocess.Run, doc int64, hash []byte, raw json.RawMessage) reprocess.Outcome {
	t.Helper()
	h := &held{}
	if err := e.p.Use(context.Background(), r, doc, hash, raw, h); err != nil {
		t.Fatal(err)
	}
	if len(h.outcomes) != 1 {
		t.Fatalf("recorded %v, want one outcome", h.outcomes)
	}
	return h.outcomes[0]
}

// filedAs is every value and mark of a document, to compare before and after.
func (e *env) filedAs(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT json_object('title', title, 'date', doc_date, 'note', note,
		'sender', (SELECT name FROM senders WHERE id = d.sender_id), 'type', (SELECT name FROM types WHERE id = d.type_id),
		'tags', (SELECT group_concat(name) FROM (SELECT v.name FROM document_tags j JOIN tags v ON v.id = j.tag_id WHERE j.document_id = d.id ORDER BY v.name)),
		'people', (SELECT group_concat(name) FROM (SELECT v.name FROM document_people j JOIN people v ON v.id = j.person_id WHERE j.document_id = d.id ORDER BY v.name)),
		'values', (SELECT group_concat(x) FROM (SELECT a.key || '=' || v.name AS x FROM document_values j JOIN attribute_values v ON v.id = j.value_id
			JOIN attributes a ON a.id = j.attribute_id WHERE j.document_id = d.id ORDER BY a.key, v.name)),
		'details', (SELECT group_concat(x) FROM (SELECT a.key || '=' || COALESCE(j.text, j.amount || j.currency) AS x FROM document_details j
			JOIN attributes a ON a.id = j.attribute_id WHERE j.document_id = d.id ORDER BY a.key)),
		'rest', collection_id || status || step || reason || doubts || doubt || set_by_person)
		FROM documents d WHERE id = ?`, id)
}

func TestARedoChangesAndEmptiesEveryKindAndUndoPutsItAllBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account", "amount", "due", "about", "number")
	one := e.own(t, "Project", "one", false)
	several := e.own(t, "Topics", "several", false)
	e.fake.set("note", "A first note")
	e.fake.set("account", idAnswer("AC-12345678"))
	e.fake.set("amount", anID{"figure": "25.00", "currency": "EUR"})
	e.fake.set("due", "2026-04-01")
	e.fake.set("about", "The flat")
	e.fake.set("number", "INV-77")
	e.fake.set(one, "Roof")
	e.fake.set(several, []string{"Water", "Heat"})
	doc := e.file(t, "Account AC-12345678 and AC-99887766 invoice INV-77 total 25.00 EUR or 40.00 EUR")

	// A second account, so that the model may move the document to it.
	e.fake.set("account", idAnswer("AC-99887766"))
	e.fake.set("sender", "Globex")
	e.file(t, "Account AC-99887766 alone")

	keys := []string{"title", "date", "sender", "type", "person", "tag", "note", "account", "amount", "due", "about", "number", one, several}
	prop := map[string]string{"person": "people", "tag": "tags"}
	name := func(k string) string {
		if p, ok := prop[k]; ok {
			return p
		}
		return k
	}
	redoTo := func(values map[string]any) string {
		t.Helper()
		r := e.run(t, "redo", "", true, keys...)
		props := map[string]any{}
		for _, k := range keys {
			v, ok := values[k]
			if !ok {
				t.Fatalf("no value for %s", k)
			}
			props[name(k)] = v
		}
		before := e.filedAs(t, doc)
		if o := e.use(t, r, doc, e.sent(t, r, doc), answerTo(props, keys...)); o != reprocess.Changed {
			t.Fatalf("outcome %v", o)
		}
		if n := e.str(t, `SELECT COUNT(*) FROM history WHERE batch = ? AND was_set = 0 AND user_id IS NULL`, r.Batch); n == "0" {
			t.Error("no history under the run's batch")
		}
		after := e.filedAs(t, doc)
		if _, left, err := store.New(e.db).UndoRun(context.Background(), e.alex, r.Batch); err != nil || len(left) > 0 {
			t.Fatalf("undo left %v, %v", left, err)
		}
		if got := e.filedAs(t, doc); got != before {
			t.Errorf("after undo\n%s\nwant\n%s", got, before)
		}
		return after
	}

	changed := redoTo(map[string]any{"title": "Water centre", "date": "2025-01-02", "sender": "Globex", "type": "Letter",
		"person": []string{"Sam"}, "tag": []string{"water"}, "note": "Another note", "account": idAnswer("AC-99887766"),
		"amount": anID{"figure": "40.00", "currency": "EUR"}, "due": "2026-05-05", "about": "The car", "number": "AC-99887766",
		one: "Garden", several: []string{"Light"}})
	for _, want := range []string{"Water centre", "2025-01-02", "Globex", "Letter", `"people":"Sam"`, `"tags":"water"`, "Another note",
		"account=AC-99887766", "40000EUR", "2026-05-05", "The car", "number=AC-99887766", "=Garden", "=Light"} {
		if !strings.Contains(changed, want) {
			t.Errorf("no %s in %s", want, changed)
		}
	}

	empty := redoTo(map[string]any{"title": "", "date": "", "sender": "", "type": "", "person": []string{}, "tag": []string{}, "note": "",
		"account": idAnswer(""), "amount": anID{"figure": "", "currency": ""}, "due": "", "about": "", "number": "", one: "", several: []string{}})
	for _, want := range []string{`"sender":null`, `"type":null`, `"tags":null`, `"people":null`, `"note":""`, `"values":null`, `"details":null`,
		`"title":"Electricity bill"`, `"date":"2024-03-01"`} {
		if !strings.Contains(empty, want) {
			t.Errorf("no %s in %s", want, empty)
		}
	}
}

func TestARedoChangesOnlyWhatIsInScopeAndSurelyNamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	doc := e.file(t, "Fitness center membership")
	e.fake.set("tags", []string{"Fitness center"})
	r := e.run(t, "redo", "", true, "title", "date", "tag")
	raw := json.RawMessage(`{"change":["title","date","tag","sender"],"unsure":["date"],"title":"Fitness centre","date":"2020-01-01",
		"tags":["Fitness centre"],"sender":"Globex"}`)
	before := e.filedAs(t, doc)
	e.use(t, r, doc, e.sent(t, r, doc), raw)
	got := e.filedAs(t, doc)
	for _, want := range []string{`"title":"Fitness centre"`, `"tags":"Fitness centre"`, `"date":"2024-03-01"`, `"sender":"Acme Energy"`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
	if rest := func(s string) string { return s[strings.Index(s, `"rest"`):] }; rest(got) != rest(before) {
		t.Errorf("status, collection or marks changed:\n%s\n%s", before, got)
	}
	if e.str(t, `SELECT COUNT(*) FROM tags WHERE name = 'utilities'`) != "1" {
		t.Error("the old name left the list")
	}
}

func TestARedoLeavesWhatWasSetByHand(t *testing.T) {
	t.Parallel()
	own := `INSERT INTO document_by_hand (document_id, attribute_id) SELECT %d, id FROM attributes WHERE key = 'due'`
	for _, c := range []struct{ name, mark, key string }{
		{"title", fmt.Sprintf(`UPDATE documents SET set_by_person = %d WHERE id = %%d`, classify.FieldTitle), "title"},
		{"tags", fmt.Sprintf(`UPDATE documents SET set_by_person = %d WHERE id = %%d`, classify.FieldTags), "tag"},
		{"date in the history alone", `INSERT INTO history (document_id, at, user_id, field, new) SELECT %d, 1, id, 'date', '"2024-03-01"' FROM users`, "date"},
		{"added attribute", own, "due"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "due")
			e.fake.set("due", "2026-04-01")
			doc := e.file(t, "A bill due soon")
			r := e.run(t, "redo", "", true, "title", "date", "tag", "due", "note")
			hash := e.sent(t, r, doc)
			// Confirmed as it stands while the model worked: only the mark says so.
			e.exec(t, fmt.Sprintf(c.mark, doc))
			values := map[string]any{"title": "New title", "date": "2020-02-02", "tags": []string{"other"}, "due": "2027-01-01", "note": "New note"}
			e.use(t, r, doc, hash, answerTo(values, "title", "date", "tag", "due", "note"))
			if got := e.str(t, `SELECT note FROM documents WHERE id = ?`, doc); got != "New note" {
				t.Errorf("note %q: the rest was not written", got)
			}
			field := map[string]string{"tag": "tags"}[c.key]
			if field == "" {
				field = c.key
			}
			if n := e.str(t, `SELECT COUNT(*) FROM history WHERE batch = ? AND field = ?`, r.Batch, field); n != "0" {
				t.Errorf("%s was written over a mark: %s", c.key, e.filedAs(t, doc))
			}
			// Nor is it sent from now on.
			ask, _, need, err := e.p.Ask(context.Background(), r, doc)
			if err != nil || need != reprocess.Send {
				t.Fatal(need, err)
			}
			if strings.Contains(ask.User, `"`+c.key+`":`) {
				t.Errorf("%s sent though set by hand: %s", c.key, ask.User)
			}
		})
	}
}

func TestARedoWritesNothingOverAValueChangedSinceItWasSent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	doc := e.file(t, "A bill")
	title := "Mine"
	r := e.run(t, "redo", "", true, "title", "note")
	hash := e.sent(t, r, doc)
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, doc, api.PatchRequest{Title: &title}); err != nil {
		t.Fatal(err)
	}
	before := e.filedAs(t, doc)
	if o := e.use(t, r, doc, hash, answerTo(map[string]any{"title": "Theirs", "note": "n"}, "title", "note")); o != reprocess.Again {
		t.Errorf("outcome %v, want asked again", o)
	}
	if got := e.filedAs(t, doc); got != before {
		t.Errorf("changed:\n%s\n%s", before, got)
	}

	// The second of two runs on one detail finds it changed by the first.
	a, b := e.run(t, "redo", "", true, "note"), e.run(t, "redo", "", true, "note", "sender")
	first, second := e.sent(t, a, doc), e.sent(t, b, doc)
	e.use(t, a, doc, first, answerTo(map[string]any{"note": "from a"}, "note"))
	if o := e.use(t, b, doc, second, answerTo(map[string]any{"note": "from b", "sender": "x"}, "note")); o != reprocess.Again {
		t.Errorf("outcome %v, want asked again", o)
	}
	if got := e.str(t, `SELECT note FROM documents WHERE id = ?`, doc); got != "from a" {
		t.Errorf("note %q", got)
	}
}

func TestARedoLeavesADetailADocumentAsksAbout(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	doc := e.file(t, "A bill")
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'sender', doubts = '[{"field":"title","why":"?"}]' WHERE id = ?`, doc)
	r := e.run(t, "redo", "", true, "title", "sender", "note")
	e.use(t, r, doc, e.sent(t, r, doc), answerTo(map[string]any{"title": "T", "sender": "S", "note": "n"}, "title", "sender", "note"))
	got := e.filedAs(t, doc)
	for _, want := range []string{`"title":"Electricity bill"`, `"sender":"Acme Energy"`, `"note":"n"`, "needs_look"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
}

func TestARedoWritesNothingToTheTrashOrOnceTheRunNoLongerRuns(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	doc := e.file(t, "A bill")
	r := e.run(t, "redo", "", true, "note")
	hash := e.sent(t, r, doc)
	raw := answerTo(map[string]any{"note": "n"}, "note")
	before := e.filedAs(t, doc)

	stopped := &held{stopped: true}
	if err := e.p.Use(context.Background(), r, doc, hash, raw, stopped); err != nil || len(stopped.outcomes) != 0 {
		t.Fatal(stopped.outcomes, err)
	}
	e.exec(t, `UPDATE documents SET status = 'processing' WHERE id = ?`, doc)
	if o := e.use(t, r, doc, hash, raw); o != reprocess.Again || e.str(t, `SELECT note FROM documents WHERE id = ?`, doc) != "" {
		t.Errorf("while read: outcome %v", o)
	}
	e.exec(t, `UPDATE documents SET status = 'ready' WHERE id = ?`, doc)
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, doc)
	if o := e.use(t, r, doc, hash, raw); o != reprocess.Same {
		t.Errorf("outcome %v", o)
	}
	if got := e.filedAs(t, doc); got != before {
		t.Errorf("changed:\n%s\n%s", before, got)
	}
	if _, _, need, err := e.p.Ask(context.Background(), r, doc); need != reprocess.Gone || err != nil {
		t.Errorf("need %v, %v", need, err)
	}
}

func TestARedoAsksNothingWhereNothingCanChangeAndGivesUpOnABadAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	doc := e.file(t, "A bill")
	// Without the text, empty values cannot be judged.
	if _, _, need, err := e.p.Ask(context.Background(), e.run(t, "redo", "", false, "note"), doc); need != reprocess.Nothing || err != nil {
		t.Errorf("an empty note: need %v, %v", need, err)
	}
	// Due is off.
	if _, _, need, err := e.p.Ask(context.Background(), e.run(t, "redo", "", true, "due"), doc); need != reprocess.Nothing || err != nil {
		t.Errorf("only details that are off: need %v, %v", need, err)
	}
	r := e.run(t, "redo", "", true, "title")
	if o := e.use(t, r, doc, e.sent(t, r, doc), json.RawMessage(`{"title":"x"}`)); o != reprocess.Unusable {
		t.Errorf("outcome %v", o)
	}
	e.exec(t, `UPDATE documents SET status = 'processing' WHERE id = ?`, doc)
	if _, _, need, err := e.p.Ask(context.Background(), r, doc); need != reprocess.Later || err != nil {
		t.Errorf("while read: need %v, %v", need, err)
	}
}

func TestAReprocessFillAsksForOneValueAndChangesNothingElse(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	doc := e.file(t, "Passport of Alex")
	unsure := e.file(t, "A smudged ticket")
	hand := e.file(t, "Warranty")
	e.on(t, "expires")
	e.exec(t, `INSERT INTO document_by_hand (document_id, attribute_id) SELECT ?, id FROM attributes WHERE key = 'expires'`, hand)
	r := e.run(t, "fill", "expires", true, "expires")
	answer := func(value, confidence string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"expires":%q,"confidence":%q,"doubts":[],"title":"Another","sender":"Globex"}`, value, confidence))
	}
	row := func(id int64) string {
		return strings.ReplaceAll(e.filedAs(t, id), `"expires=2031-05-05"`, "null")
	}

	before := row(doc)
	if o := e.use(t, r, doc, e.sent(t, r, doc), answer("2031-05-05", "high")); o != reprocess.Changed {
		t.Errorf("outcome %v", o)
	}
	if got := e.held(t, doc, "expires"); got != "2031-05-05" || row(doc) != before {
		t.Errorf("expires %q; the row:\n%s\n%s", got, before, row(doc))
	}
	if o := e.use(t, r, unsure, e.sent(t, r, unsure), answer("2031-05-05", "low")); o != reprocess.Empty || e.held(t, unsure, "expires") != "" {
		t.Errorf("an unsure answer: outcome %v", o)
	}
	for _, id := range []int64{doc, hand} {
		if _, _, need, err := e.p.Ask(context.Background(), r, id); need != reprocess.Gone || err != nil {
			t.Errorf("document %d: need %v, %v", id, need, err)
		}
	}
}

func TestAReprocessRunChoosesAndSizesTheDocumentsItCanChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	free := e.file(t, "Passport of Alex")
	full := e.file(t, "Warranty")
	hand := e.file(t, "Ticket")
	trashed := e.file(t, "Old ticket")
	read := e.file(t, "Being read")
	e.on(t, "expires")
	e.exec(t, `INSERT INTO document_details (document_id, attribute_id, text) SELECT ?, id, '2030-01-01' FROM attributes WHERE key = 'expires'`, full)
	e.exec(t, `INSERT INTO document_by_hand (document_id, attribute_id) SELECT ?, id FROM attributes WHERE key = 'expires'`, hand)
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, trashed)
	e.jobsIdle(t)
	e.exec(t, `UPDATE documents SET status = 'processing' WHERE id = ?`, read)

	for _, c := range []struct {
		way, key string
		want     []int64
	}{
		{"fill", "expires", []int64{free}},
		{"redo", "expires", []int64{free, full}},
		{"redo", "", []int64{free, full, hand}},
	} {
		r := e.run(t, c.way, c.key, true, "title")
		if err := e.db.Write(context.Background(), func(tx *sql.Tx) error {
			res, err := tx.Exec(`INSERT INTO reprocess_runs (batch, way, name, scope, rate, state, started_at) VALUES ('c', 'redo', 'x', '{}', 'half', 'running', 1)`)
			if err != nil {
				return err
			}
			r.ID, _ = res.LastInsertId()
			n, err := e.p.Choose(context.Background(), tx, r)
			if n != len(c.want) {
				t.Errorf("%s %q chose %d, want %d", c.way, c.key, n, len(c.want))
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		got := e.str(t, `SELECT json_group_array(document_id) FROM (SELECT document_id FROM reprocess_documents WHERE run_id = ? ORDER BY 1)`, r.ID)
		want, _ := json.Marshal(c.want)
		if got != string(want) {
			t.Errorf("%s %q chose %s, want %s", c.way, c.key, got, want)
		}
	}

	seen := e.alex
	seen.AllCollections, seen.Collections, seen.UserID = false, nil, seen.UserID+1
	s := reprocess.Subject{Rules: []string{"r"}, Way: "redo"}
	with, err := e.p.Size(context.Background(), seen, s, reprocess.Scope{Details: []string{"title"}, Text: true})
	if err != nil {
		t.Fatal(err)
	}
	without, err := e.p.Size(context.Background(), e.alex, s, reprocess.Scope{Details: []string{"title"}})
	if err != nil {
		t.Fatal(err)
	}
	text := 0
	if _, err := fmt.Sscan(e.str(t, `SELECT sum(length(CAST(text AS BLOB))) FROM pages WHERE document_id IN (?, ?, ?)`, free, full, hand), &text); err != nil {
		t.Fatal(err)
	}
	if with.Documents != 3 || with.Seen != 0 || without.Seen != 3 {
		t.Errorf("sizes %+v %+v", with, without)
	}
	// Each request holds its static part; without the text, not the pages.
	if with.Bytes <= int64(text) || without.Bytes < 3*sizeWithoutText || (without.Bytes%3) != 0 {
		t.Errorf("bytes %d and %d for %d of text", with.Bytes, without.Bytes, text)
	}
	draft, err := e.p.Size(context.Background(), e.alex, reprocess.Subject{Way: "fill", Draft: &reprocess.Draft{Name: "Country", Kind: "one", Rule: "Of issue."}}, reprocess.Scope{Text: true})
	if err != nil || draft.Documents != 3 || draft.Bytes <= int64(text) {
		t.Errorf("a draft: %+v, %v", draft, err)
	}
}

func TestReprocessCallsAreRecordedForTheEstimate(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.fake.mu.Lock()
	e.fake.usage = true
	e.fake.mu.Unlock()
	doc := e.file(t, "A bill")
	r := e.run(t, "redo", "", true, "title")
	ask, _, _, err := e.p.Ask(context.Background(), r, doc)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.p.Client(context.Background(), ai.OpenAI)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.p.Call(context.Background(), r, doc, c, ask); err != nil {
		t.Fatal(err)
	}
	got := e.str(t, `SELECT group_concat(way || ':' || calls || ':' || input_tokens) FROM (SELECT * FROM ai_use ORDER BY way)`)
	if got != "filing:1:100,redo:1:100" {
		t.Errorf("recorded %s", got)
	}
}

func TestWhatARedoCanChangeIsAskedOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.fake.set("details", []string{"title", "tag"})
	e.fake.set("needs_text", false)
	for range 2 {
		sc, err := e.p.Scope(context.Background(), []string{"Always write in British English."})
		if err != nil || !slices.Equal(sc.Details, []string{"title", "tag"}) || sc.Text {
			t.Fatalf("scope %+v, %v", sc, err)
		}
	}
	if n := e.asked(); n != 1 {
		t.Errorf("asked %d times", n)
	}
}

func TestWhatARedoCanChangeIsAskedThoughReadingHoldsEverySlot(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.fake.set("details", []string{"title"})
	e.fake.set("needs_text", false)
	e.p.Limiter.SetLimit(1)
	if err := e.p.Limiter.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := e.p.Scope(ctx, []string{"Always write in British English."}); err != nil {
		t.Errorf("a person's question waited for a slot: %v", err)
	}
}

func TestNoKeyWorksForReprocessingOnceTheProviderRefusesIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	ready := func() bool {
		t.Helper()
		_, _, ok, err := e.p.Ready(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !ready() {
		t.Error("not ready with a key")
	}
	// An outage passes by itself; a refused key or an empty account does not.
	e.health.Set(health.AIOpenAI, false, "down")
	if !ready() {
		t.Error("not ready during an outage")
	}
	for _, fault := range []string{health.FaultKey, health.FaultBilling} {
		e.health.SetFailed(health.AIOpenAI, fault, "no", "no")
		if ready() {
			t.Errorf("ready with a %s fault", fault)
		}
	}
	e.health.Forget(health.AIOpenAI)
	e.noKey.Store(true)
	if ready() {
		t.Error("ready with no key")
	}
}

// stored is run with the id of its row, as Choose and Ask find it.
func (e *env) stored(t *testing.T, r reprocess.Run) reprocess.Run {
	t.Helper()
	if _, err := fmt.Sscan(e.str(t, `SELECT id FROM reprocess_runs WHERE batch = ?`, r.Batch), &r.ID); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestARunOfAnAttributeTakesOverWhatWasStillQueuedToFill(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"fill", "redo"} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.file(t, "Passport of Alex")
			e.on(t, "expires", "due")
			e.queueFill(t, "expires")
			e.queueFill(t, "due")
			r := e.stored(t, e.run(t, way, "expires", true, "expires"))
			if err := e.db.Write(context.Background(), func(tx *sql.Tx) error {
				_, err := e.p.Choose(context.Background(), tx, r)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if got := e.str(t, `SELECT group_concat(a.key) FROM attribute_fills f JOIN attributes a ON a.id = f.attribute_id`); got != "due" {
				t.Errorf("still queued for %q, want only due", got)
			}
		})
	}
}

func TestAReprocessRunWaitsForTheFillThatIsAskingForTheDocument(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	doc := e.file(t, "Passport of Alex")
	e.on(t, "expires")
	e.fake.set("expires", "2031-05-05")
	e.queueFill(t, "expires")
	e.jobsIdle(t)
	r, redo := e.run(t, "fill", "expires", true, "expires"), e.run(t, "redo", "expires", true, "expires")
	need := func(r reprocess.Run) reprocess.Need {
		_, _, n, err := e.p.Ask(context.Background(), r, doc)
		if err != nil {
			t.Error(err)
		}
		return n
	}
	during, redoing := reprocess.Need(-1), reprocess.Need(-1)
	e.fake.mu.Lock()
	e.fake.duringClassify = func() { during, redoing = need(r), need(redo) }
	e.fake.mu.Unlock()
	e.fillAll(t)
	if during != reprocess.Later || redoing != reprocess.Later {
		t.Errorf("while it was out: need %v and %v, want later", during, redoing)
	}
	if after := need(r); after != reprocess.Gone {
		t.Errorf("once it was filled: need %v, want gone", after)
	}
}

func TestADocumentARunStillHoldsIsNotQueuedToFill(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		way, run, document, queued string
	}{
		"waiting":             {"fill", "running", "waiting", "0"},
		"out, though stopped": {"fill", "stopped", "sent", "0"},
		"not sent, stopped":   {"fill", "stopped", "waiting", "1"},
		"done with":           {"fill", "running", "done", "1"},
		"of an ended run":     {"fill", "ended", "sent", "1"},
		"of a redo":           {"redo", "running", "waiting", "0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			doc := e.file(t, "Passport of Alex")
			e.on(t, "expires")
			r := e.stored(t, e.run(t, "fill", "expires", true, "expires"))
			e.exec(t, `UPDATE reprocess_runs SET way = ?, attribute_id = ?, state = ? WHERE id = ?`, c.way, r.AttributeID, c.run, r.ID)
			e.exec(t, `INSERT INTO reprocess_documents (run_id, document_id, state) VALUES (?, ?, ?)`, r.ID, doc, c.document)
			d, ok, err := e.p.load(context.Background(), doc)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			set, err := attributes.Load(context.Background(), e.db.R)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.p.applyClassification(context.Background(), d, collections.Set{}, set, classify.Result{Title: "Passport"}, false, true); err != nil {
				t.Fatal(err)
			}
			if got := e.str(t, `SELECT COUNT(*) FROM attribute_fills WHERE attribute_id = ?`, r.AttributeID); got != c.queued {
				t.Errorf("%s queued, want %s", got, c.queued)
			}
		})
	}
}
