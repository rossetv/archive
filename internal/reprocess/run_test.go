package reprocess

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

func slicesHas(s []string, v string) bool { return slices.Contains(s, v) }

func TestAStartIsHeldToWhatWasAgreed(t *testing.T) {
	for name, c := range map[string]struct {
		model    string
		change   func(*world)
		accepted bool
	}{
		"the same":       {change: func(*world) {}, accepted: true},
		"a quarter more": {change: func(w *world) { w.f.bytes = docBytes * 5 / 4 }, accepted: true},
		"much more":      {change: func(w *world) { w.f.bytes = docBytes * 3 / 2 }},
		"another model":  {change: func(w *world) { w.f.model = "gpt-6.1-terra"; w.f.bytes = 1 }},
		"another rate": {change: func(w *world) {
			w.exec(`INSERT INTO no_half_price VALUES ('openai', 'gpt-6-luna', ?)`, noon.Unix())
			w.f.bytes = 1
		}},
		"no price, the same tokens":     {model: "some-model", change: func(*world) {}, accepted: true},
		"no price, many more tokens":    {model: "some-model", change: func(w *world) { w.f.bytes = docBytes * 3 / 2 }},
		"no key any more":               {change: func(w *world) { w.f.noKey = true }},
		"the instruction has been lost": {change: func(w *world) { w.exec(`DELETE FROM classification_rules`) }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if c.model != "" {
				w.f.model = c.model
			}
			agreed := w.estimate(redoBritish).Agreed
			c.change(w)
			_, err := w.s.Start(ctx, boss, []Subject{redoBritish}, agreed)
			if started := err == nil; started != c.accepted {
				t.Fatalf("start: %v", err)
			}
			if n := w.count(`SELECT count(*) FROM reprocess_runs`) + w.count(`SELECT count(*) FROM reprocess_documents`); (n > 0) != c.accepted {
				t.Errorf("%d rows written", n)
			}
		})
	}
}

func TestAnAgreementHoldsOnlyForWhatItWasFor(t *testing.T) {
	draft := &Draft{Name: "Country", Kind: "text", Rule: "Where it was issued "}
	for name, c := range map[string]struct {
		estimated, started []Subject
		accepted           bool
	}{
		"another instruction":       {[]Subject{redoBritish}, []Subject{{Rules: []string{short}}}, false},
		"one instruction more":      {[]Subject{redoBritish}, []Subject{{Rules: []string{british, short}}}, false},
		"the same in another order": {[]Subject{{Rules: []string{short, british}}}, []Subject{{Rules: []string{british, short}}}, true},
		"filling, then redoing":     {[]Subject{fillCountry}, []Subject{{Key: "country", Way: "redo"}}, false},
		"an attribute, then rules":  {[]Subject{fillCountry}, []Subject{redoBritish}, false},
		"a draft, once stored":      {[]Subject{{Draft: draft}}, []Subject{fillCountry}, true},
		"a changed rule, once stored": {
			[]Subject{{Key: "country", Way: "redo", Draft: draft}}, []Subject{{Key: "country", Way: "redo"}}, true,
		},
		"another rule than the draft's": {[]Subject{{Draft: &Draft{Name: "Country", Kind: "text", Rule: "Its colour"}}}, []Subject{fillCountry}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			_, err := w.s.Start(ctx, boss, c.started, w.estimate(c.estimated...).Agreed)
			var changed *EstimateChanged
			if c.accepted && err != nil || !c.accepted && !errors.As(err, &changed) {
				t.Errorf("start: %v", err)
			}
		})
	}
}

func TestAStartWithNothingAgreedIsRefusedWithTheEstimate(t *testing.T) {
	w := newWorld(t)
	for _, agreed := range []string{"", "nonsense", "e30"} {
		_, err := w.s.Start(ctx, boss, []Subject{fillCountry}, agreed)
		var changed *EstimateChanged
		if !errors.As(err, &changed) || changed.Estimate.Cost != "$0.30" {
			t.Errorf("agreed %q: %v", agreed, err)
		}
	}
	if w.count(`SELECT count(*) FROM reprocess_runs`) != 0 {
		t.Error("a run was written")
	}
}

func TestOnlyWhatIsStoredAsGivenCanStart(t *testing.T) {
	w := newWorld(t)
	draft := Subject{Draft: &Draft{Name: "Colour", Kind: "text", Rule: "Its colour"}}
	for name, sub := range map[string]Subject{
		"a draft":                          draft,
		"an instruction not in the list":   {Rules: []string{"Write in French"}},
		"an attribute that is off":         {Key: "origin", Way: "fill"},
		"an attribute without its way":     {Key: "country"},
		"an instruction and one not there": {Rules: []string{british, "Write in French"}},
	} {
		e, _ := w.s.Estimate(ctx, boss, []Subject{sub}) // none for a subject that cannot be worked out
		if _, err := w.s.Start(ctx, boss, []Subject{sub}, e.Agreed); !errors.Is(err, ErrNotStored) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if w.count(`SELECT count(*) FROM reprocess_runs`) != 0 {
		t.Error("a run was written")
	}
}

func TestOnePressMakesOneBatchAndSharesTheAgreedSum(t *testing.T) {
	w := newWorld(t)
	runs := w.start(fillCountry, redoBritish)
	a, b := w.run(runs[0].ID), w.run(runs[1].ID)
	if len(runs) != 2 || a.Batch != b.Batch || !slices.Equal(runs[0].Together, []int64{b.ID}) {
		t.Fatalf("runs %+v", runs)
	}
	// Four documents of 1,000,000 input tokens at half price, rounded up.
	if a.Estimate != 210_000 || b.Estimate != 210_000 || a.Tokens != 4_000_000 {
		t.Errorf("agreed %d and %d, %d tokens", a.Estimate, b.Estimate, a.Tokens)
	}
	if next := w.start(Subject{Rules: []string{short}}); w.run(next[0].ID).Batch == a.Batch {
		t.Error("another press shares the batch")
	}
}

func TestOneRuleHasOneRunGoing(t *testing.T) {
	w := newWorld(t)
	first := w.start(fillCountry)[0].ID
	rules := w.start(Subject{Rules: []string{british, short}})[0].ID
	for _, sub := range []Subject{{Key: "country", Way: "redo"}, {Rules: []string{short}}} {
		agreed := w.estimate(sub).Agreed
		if _, err := w.s.Start(ctx, boss, []Subject{sub}, agreed); !errors.Is(err, ErrAlreadyRunning) {
			t.Errorf("%+v: %v", sub, err)
		}
	}
	w.stop(first)
	w.stop(rules)
	w.start(fillCountry)
	w.start(Subject{Rules: []string{short}})
	for _, id := range []int64{first, rules} {
		if r := w.run(id); r.State != "ended" || r.Why != "replaced" {
			t.Errorf("run %d is %s (%s)", id, r.State, r.Why)
		}
	}
	// A run replaced cannot be taken up beside the new one.
	_, _, err := w.s.CarryOn(ctx, boss, first, "")
	var changed *RunChanged
	if !errors.As(err, &changed) {
		t.Errorf("carry on: %v", err)
	}
}

func TestLimitedSightCountsOnlyWhatIsSeenAndCostsTheWhole(t *testing.T) {
	w := newWorld(t)
	e, err := w.s.Estimate(ctx, mine, []Subject{fillCountry})
	if err != nil {
		t.Fatal(err)
	}
	if e.Documents != 3 || !e.Unseen || e.Cost != "$0.30" || e.Tokens != 4_000_000 {
		t.Errorf("estimate %+v", e)
	}
	id := w.start(fillCountry)[0].ID
	w.answered(id, 50_000, 1, 2, 3, 4)
	w.exec(`UPDATE reprocess_documents SET state = 'waiting' WHERE document_id = 4`)
	w.exec(`INSERT INTO document_details (document_id, attribute_id, text) SELECT 1, id, 'Ireland' FROM attributes WHERE key = 'country'`)
	w.changed(id, 1)
	w.changed(id, 4)
	got := w.show(mine, id)
	// Done stays one short while a document they cannot see is left.
	if got.Documents != 3 || got.Done != 2 || got.Changed != 1 || got.Empty != 2 || !got.Unseen || got.Cost != "$0.20" {
		t.Errorf("limited %+v", got)
	}
	all := w.show(boss, id)
	if all.Documents != 4 || all.Done != 3 || all.Changed != 2 || all.Empty != 2 || all.Unseen || all.Cost != "$0.20" {
		t.Errorf("all %+v", all)
	}
	w.exec(`UPDATE reprocess_documents SET state = 'unanswered' WHERE document_id = 4`)
	if got := w.show(mine, id); got.Done != 3 || got.Unanswered != 0 {
		t.Errorf("when nothing is left %+v", got)
	}
}

func TestARuleThatIsNotAsItWasEndsTheRun(t *testing.T) {
	country := `UPDATE attributes SET %s WHERE key = 'country'`
	for name, c := range map[string]struct {
		subject Subject
		change  string
		why     string
	}{
		"rule edited":                 {fillCountry, `rule = 'Another'`, "rule_changed"},
		"renamed, filling":            {fillCountry, `name = 'Nation'`, "rule_changed"},
		"renamed, redoing":            {Subject{Key: "country", Way: "redo"}, `name = 'Nation'`, ""},
		"turned off":                  {fillCountry, `enabled = 0`, "rule_off"},
		"deleted":                     {fillCountry, `deleted_at = 1`, "rule_deleted"},
		"instruction edited":          {redoBritish, `UPDATE classification_rules SET text = 'Write in French' WHERE position = 1`, "rule_changed"},
		"instruction deleted":         {redoBritish, `DELETE FROM classification_rules WHERE position = 1`, "rule_changed"},
		"instruction moved":           {redoBritish, `UPDATE classification_rules SET position = 9 WHERE position = 1`, ""},
		"another instruction deleted": {redoBritish, `DELETE FROM classification_rules WHERE position = 2`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			running := w.start(c.subject)[0].ID
			if c.subject.Key != "" {
				w.exec(fmt.Sprintf(country, c.change))
			} else {
				w.exec(c.change)
			}
			var ok bool
			if err := w.d.Write(ctx, func(tx *sql.Tx) error {
				var err error
				ok, err = w.s.Guard(ctx, tx, w.run(running))
				return err
			}); err != nil {
				t.Fatal(err)
			}
			r := w.run(running)
			if ok != (c.why == "") || r.Why != c.why || (r.State == "ended") == ok {
				t.Errorf("ok %v, %s (%s)", ok, r.State, r.Why)
			}
		})
	}
}

func TestCarryingOnAfterTheRuleChangedIsRefused(t *testing.T) {
	w := newWorld(t)
	woken := 0
	w.s.Wake = func() { woken++ }
	id := w.start(fillCountry)[0].ID
	rest := w.stop(id).Rest
	w.exec(`UPDATE attributes SET rule = 'Another' WHERE key = 'country'`)
	before := woken
	_, _, err := w.s.CarryOn(ctx, boss, id, rest)
	var changed *RunChanged
	if !errors.As(err, &changed) || changed.Run.State != "ended" || changed.Run.Why != "rule_changed" {
		t.Fatalf("carry on: %v", err)
	}
	if r := w.run(id); r.State != "ended" || r.Why != "rule_changed" || woken != before {
		t.Errorf("run %s (%s), woken %d times", r.State, r.Why, woken-before)
	}
}

func TestCarryOnTakesTheFigureSeenAndAgreesTheNewSum(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	w.answered(id, 500_000, 1)
	stopped := w.stop(id)
	if stopped.State != "stopped" || stopped.Why != "person" || stopped.Rest != "$1.50" || !slicesHas(stopped.Can, "carry_on") {
		t.Fatalf("stopped %+v", stopped)
	}
	var changed *RunChanged
	if _, _, err := w.s.CarryOn(ctx, boss, id, "$0.20"); !errors.As(err, &changed) {
		t.Fatalf("another figure: %v", err)
	}
	if w.run(id).State != "stopped" {
		t.Fatal("it went on at a figure not seen")
	}
	on, _, err := w.s.CarryOn(ctx, boss, id, "$1.50")
	if err != nil {
		t.Fatal(err)
	}
	if r := w.run(id); on.State != "running" || r.Why != "" || r.EndedAt != 0 || r.Estimate != 1_900_000 || r.Tokens != 3_800_000 {
		t.Errorf("%+v", r)
	}
}

func TestSpendKeepsWithinAQuarterAndACent(t *testing.T) {
	for name, c := range map[string]struct {
		model  string
		use    func(*world, int64)
		within bool
	}{
		"before any answer": {use: func(*world, int64) {}, within: true},
		// Agreed 200,400: up to 260,500 is within.
		"a little dearer":      {use: func(w *world, id int64) { w.answered(id, 68_000, 1) }, within: true},
		"dearer by the answer": {use: func(w *world, id int64) { w.answered(id, 69_000, 1) }},
		"spent on bad answers": {use: func(w *world, id int64) {
			w.exec(`UPDATE reprocess_runs SET cost = 300000 WHERE id = ?`, id)
		}},
		// Two done, one to be asked again, one not asked yet.
		"one bad answer among a few": {use: func(w *world, id int64) {
			w.answered(id, 50_150, 1, 2)
			w.exec(`UPDATE reprocess_runs SET cost = cost + 50150, input_tokens = input_tokens + 1000000, billed = billed + 1 WHERE id = ?`, id)
		}, within: true},
		"no price, one bad answer among a few": {model: "some-model", use: func(w *world, id int64) {
			w.answered(id, 0, 1, 2)
			w.exec(`UPDATE reprocess_runs SET input_tokens = input_tokens + 1000000, billed = billed + 1 WHERE id = ?`, id)
		}, within: true},
		"no price, as many tokens": {model: "some-model", use: func(w *world, id int64) { w.answered(id, 0, 1) }, within: true},
		"no price, more tokens": {model: "some-model", use: func(w *world, id int64) {
			w.answered(id, 0, 1)
			w.exec(`UPDATE reprocess_runs SET input_tokens = 1300000 WHERE id = ?`, id)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if c.model != "" {
				w.f.model = c.model
			}
			id := w.start(fillCountry)[0].ID
			c.use(w, id)
			got, err := w.s.Spend(ctx, w.run(id))
			if err != nil {
				t.Fatal(err)
			}
			if got.Within != c.within {
				t.Errorf("%+v", got)
			}
		})
	}
}

func TestARunSendsAFewFirstWhateverEarlierOnesUsed(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	most := func() int {
		t.Helper()
		got, err := w.s.Spend(ctx, w.run(id))
		if err != nil {
			t.Fatal(err)
		}
		return got.Most
	}
	if got := most(); got != 25 {
		t.Errorf("at first %d", got)
	}
	w.exec(`UPDATE reprocess_documents SET state = 'sent' WHERE document_id < 3`)
	if got := most(); got != 23 {
		t.Errorf("with two out %d", got)
	}
	w.exec(`INSERT INTO ai_use VALUES ('openai', 'gpt-6-luna', 'fill', 25, 100, 10, 10)`)
	if got := most(); got != 23 {
		t.Errorf("after earlier runs %d", got)
	}
	w.answered(id, 100, 3)
	if got := most(); got != 22 {
		t.Errorf("with one answer of its own %d", got)
	}
	w.exec(`UPDATE reprocess_runs SET billed = 13`)
	if got := most(); got != 10 {
		t.Errorf("with most billed and two still out %d", got)
	}
	w.exec(`UPDATE reprocess_runs SET billed = 25`)
	if got := most(); got != 500 {
		t.Errorf("with its own answers %d", got)
	}
}

func TestAHaltedRunGoesOnOnlyByCarryOn(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	w.answered(id, 100_000, 1)
	if err := w.s.Halt(ctx, id); err != nil {
		t.Fatal(err)
	}
	got := w.show(boss, id)
	if got.State != "stopped" || got.Why != "over_estimate" || got.Rest != "$0.30" {
		t.Fatalf("%+v", got)
	}
	if _, _, err := w.s.CarryOn(ctx, boss, id, got.Rest); err != nil {
		t.Fatal(err)
	}
	spend, err := w.s.Spend(ctx, w.run(id))
	if err != nil || !spend.Within {
		t.Errorf("after carry on %+v, %v", spend, err)
	}
}

func TestTryingAgainAsksOnlyWhatGotNoAnswer(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	w.answered(id, 100_000, 1, 2, 3)
	w.exec(`UPDATE reprocess_documents SET state = 'unanswered', tries = 3 WHERE document_id = 4`)
	w.exec(`UPDATE reprocess_runs SET state = 'ended', ended_at = ? WHERE id = ?`, noon.Unix(), id)
	batch := w.run(id).Batch
	got := w.show(boss, id)
	if !slicesHas(got.Can, "retry") || got.Rest != "$0.10" || got.Unanswered != 1 {
		t.Fatalf("%+v", got)
	}
	again, _, err := w.s.Retry(ctx, boss, id, got.Rest)
	if err != nil {
		t.Fatal(err)
	}
	if again.State != "running" || w.run(id).Batch != batch ||
		w.count(`SELECT count(*) FROM reprocess_documents WHERE state = 'waiting' AND tries = 0`) != 1 ||
		w.count(`SELECT count(*) FROM reprocess_documents WHERE state = 'done'`) != 3 {
		t.Errorf("%+v", again)
	}
}

func TestUndoWaitsForEveryRunOfThePressAndWorksOnce(t *testing.T) {
	w := newWorld(t)
	runs := w.start(fillCountry, redoBritish)
	a, b := runs[0].ID, runs[1].ID
	for _, doc := range []int64{1, 2, 4} {
		w.changed(a, doc)
	}
	w.stop(a)
	if _, err := w.s.Undo(ctx, boss, a); !errors.Is(err, ErrRunning) {
		t.Fatalf("with the other run going: %v", err)
	}
	if slicesHas(w.show(boss, a).Can, "undo") {
		t.Error("undo is offered while the other run goes on")
	}
	w.stop(b)
	if !slicesHas(w.show(boss, a).Can, "undo") {
		t.Error("undo is not offered")
	}

	w.skipped = append(w.skipped, api.SkippedDocument{ID: 2, Why: "x"}, api.SkippedDocument{ID: 4, Why: "x"})
	got, err := w.s.Undo(ctx, mine, b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Count != 1 || !got.Unseen || len(got.Skipped) != 1 || got.Skipped[0].ID != 2 {
		t.Errorf("%+v", got)
	}
	if !w.undoer.AllCollections || !w.undoer.Has(authz.Edit) || w.undoer.UserID != mine.UserID {
		t.Errorf("undone as %+v", w.undoer)
	}
	for _, id := range []int64{a, b} {
		r := w.show(boss, id)
		if !r.Undone || r.Why != "undone" || r.State != "ended" || len(r.Can) != 0 {
			t.Errorf("%+v", r)
		}
	}
	if _, err := w.s.Undo(ctx, boss, a); !errors.Is(err, ErrUndone) {
		t.Errorf("again: %v", err)
	}
	var changed *RunChanged
	if _, _, err := w.s.Retry(ctx, boss, a, ""); !errors.As(err, &changed) {
		t.Errorf("retry: %v", err)
	}
}

func TestARunIsNotTakenUpBesideAnotherOfItsRule(t *testing.T) {
	w := newWorld(t)
	first := w.start(fillCountry)[0].ID
	w.start(Subject{Rules: []string{short}})
	rest := w.stop(first).Rest
	w.start(fillCountry)
	// Starting replaced it; put it back as it was.
	w.exec(`UPDATE reprocess_runs SET state = 'stopped', why = 'person' WHERE id = ?`, first)
	if _, _, err := w.s.CarryOn(ctx, boss, first, rest); !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("carry on: %v", err)
	}
	if w.run(first).State != "stopped" {
		t.Error("it went on")
	}
}

func TestAnUndoneRunIsNotTriedAgain(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	w.exec(`UPDATE reprocess_documents SET state = 'unanswered' WHERE run_id = ?`, id)
	w.exec(`UPDATE reprocess_runs SET state = 'ended', why = 'undone', ended_at = ? WHERE id = ?`, noon.Unix(), id)
	var changed *RunChanged
	if _, _, err := w.s.Retry(ctx, boss, id, "$0.30"); !errors.As(err, &changed) {
		t.Errorf("retry: %v", err)
	}
	if w.run(id).State != "ended" {
		t.Error("it went on")
	}
}

func TestWhatWasAgreedIsStoredNotTheFreshFigure(t *testing.T) {
	w := newWorld(t)
	agreed := w.estimate(fillCountry).Agreed
	w.f.bytes = docBytes * 6 / 5
	runs, err := w.s.Start(ctx, boss, []Subject{fillCountry}, agreed)
	if err != nil {
		t.Fatal(err)
	}
	if r := w.run(runs[0].ID); r.Estimate != 210_000 || r.Tokens != 4_000_000 || r.FirstEstimate != 210_000 || r.FirstTokens != 4_000_000 {
		t.Errorf("%+v", r)
	}
}

func TestADraftCannotStartEvenWithAKey(t *testing.T) {
	w := newWorld(t)
	both := Subject{Key: "country", Way: "fill", Draft: &Draft{Name: "Country", Kind: "text", Rule: "Where it was issued"}}
	if _, err := w.s.Start(ctx, boss, []Subject{both}, w.estimate(fillCountry).Agreed); !errors.Is(err, ErrNotStored) {
		t.Errorf("start: %v", err)
	}
}

func TestAnUndoCutOffCanBeFinished(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	w.changed(id, 1)
	w.exec(`UPDATE reprocess_runs SET state = 'ended', why = 'undone', ended_at = ? WHERE id = ?`, noon.Unix(), id)
	got, err := w.s.Undo(ctx, boss, id)
	if err != nil || got.Count != 1 || !w.show(boss, id).Undone {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestAnUndoCutOffIsStillOffered(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	w.changed(id, 1)
	w.exec(`UPDATE reprocess_runs SET state = 'ended', why = 'undone', ended_at = ? WHERE id = ?`, noon.Unix(), id)
	w.exec(`UPDATE history SET undone_at = 1`)
	if got := w.show(boss, id); !slicesHas(got.Can, "undo") || got.Undone {
		t.Errorf("%+v", got)
	}
}

func TestPruneKeepsAnUndoThatWasCutOff(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	w.exec(`UPDATE reprocess_runs SET state = 'ended', why = 'undone', ended_at = ? WHERE id = ?`, noon.Unix(), id)
	w.clock = noon.Add(keptFor + time.Hour)
	if err := w.s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	w.run(id)
}

func TestOldRunsEndAndGo(t *testing.T) {
	w := newWorld(t)
	stopped := w.start(fillCountry)[0].ID
	ended := w.start(redoBritish)[0].ID
	out := w.start(Subject{Rules: []string{short}})[0].ID
	w.changed(ended, 1)
	w.stop(stopped)
	w.exec(`UPDATE reprocess_runs SET state = 'ended', ended_at = ? WHERE id IN (?, ?)`, noon.Unix(), ended, out)
	w.exec(`INSERT INTO reprocess_batches (run_id, token, documents, state, sent_at, look_at) VALUES (?, 't', 1, 'cancelling', 1, 1)`, out)
	prune := func(after time.Duration) {
		t.Helper()
		w.clock = noon.Add(after)
		if err := w.s.Prune(ctx); err != nil {
			t.Fatal(err)
		}
	}
	prune(29 * 24 * time.Hour)
	if w.run(stopped).State != "stopped" || w.run(ended).State != "ended" {
		t.Fatal("too soon")
	}
	prune(31 * 24 * time.Hour)
	if r := w.run(stopped); r.State != "ended" || r.Why != "old" {
		t.Errorf("stopped run %s (%s)", r.State, r.Why)
	}
	if _, err := Get(ctx, w.d.R, ended); !errors.Is(err, ErrNotFound) {
		t.Errorf("ended run: %v", err)
	}
	w.run(out) // its batch is still to be deleted at the provider
	if w.count(`SELECT count(*) FROM history`) != 1 {
		t.Error("history went with the run")
	}
}

func TestTheListHoldsThirtyDays(t *testing.T) {
	w := newWorld(t)
	old := w.start(fillCountry)[0].ID
	now := w.start(redoBritish)[0].ID
	w.exec(`UPDATE reprocess_runs SET state = 'ended', ended_at = ? WHERE id = ?`, noon.Add(-keptFor-time.Hour).Unix(), old)
	list, err := w.s.List(ctx, boss)
	if err != nil || len(list) != 1 || list[0].ID != now {
		t.Errorf("%+v, %v", list, err)
	}
}

func TestWhatWasSpentWithNoAnswerIsNotTakenOffTheRest(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	w.exec(`UPDATE reprocess_documents SET state = 'unanswered' WHERE run_id = ?`, id)
	w.exec(`UPDATE reprocess_runs SET state = 'ended', ended_at = ?, cost = 200600, input_tokens = 4000000 WHERE id = ?`, noon.Unix(), id)
	if got := w.show(boss, id); got.Rest != "$0.30" {
		t.Fatalf("rest %q", got.Rest)
	}
	var changed *RunChanged
	if _, _, err := w.s.Retry(ctx, boss, id, ""); !errors.As(err, &changed) {
		t.Fatalf("a figure never shown: %v", err)
	}
	if _, _, err := w.s.Retry(ctx, boss, id, "$0.30"); err != nil {
		t.Fatal(err)
	}
	if r := w.run(id); r.Estimate != 370_480 {
		t.Errorf("agreed %d", r.Estimate)
	}
}

func TestWithNoPriceTheTokensStillToSendAreShownAndAgreed(t *testing.T) {
	w := newWorld(t)
	w.f.model = "some-model"
	id := w.start(fillCountry)[0].ID
	w.answered(id, 0, 1)
	w.exec(`UPDATE reprocess_runs SET input_tokens = 50000001 WHERE id = ?`, id)
	got := w.stop(id)
	if got.Rest != "160,000,000 tokens" || got.Known {
		t.Fatalf("%+v", got)
	}
	var changed *RunChanged
	if _, _, err := w.s.CarryOn(ctx, boss, id, ""); !errors.As(err, &changed) {
		t.Fatalf("tokens not seen: %v", err)
	}
	if _, _, err := w.s.CarryOn(ctx, boss, id, got.Rest); err != nil {
		t.Fatal(err)
	}
	if r := w.run(id); r.Tokens != 190_000_004 {
		t.Errorf("agreed %d tokens", r.Tokens)
	}
}

func TestStoppingBeforeAnyAnswerDoesNotLowerTheFigure(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	// Two documents had nothing to ask.
	w.exec(`UPDATE reprocess_documents SET state = 'done' WHERE run_id = ? AND document_id < 3`, id)
	for range 3 {
		got := w.stop(id)
		if got.Rest != "$0.20" {
			t.Fatalf("rest %q", got.Rest)
		}
		if _, _, err := w.s.CarryOn(ctx, boss, id, got.Rest); err != nil {
			t.Fatal(err)
		}
		if r := w.run(id); r.Estimate != 105_000 || r.Tokens != 2_000_000 {
			t.Fatalf("agreed %d, %d tokens", r.Estimate, r.Tokens)
		}
	}
}

func TestOnlyWhoManagesSettingsGetsIn(t *testing.T) {
	w := newWorld(t)
	id := w.start(fillCountry)[0].ID
	for name, call := range map[string]func() error{
		"estimate": func() error { _, err := w.s.Estimate(ctx, other, []Subject{fillCountry}); return err },
		"start":    func() error { _, err := w.s.Start(ctx, other, []Subject{redoBritish}, ""); return err },
		"list":     func() error { _, err := w.s.List(ctx, other); return err },
		"stop":     func() error { _, _, err := w.s.Stop(ctx, other, id); return err },
		"carry on": func() error { _, _, err := w.s.CarryOn(ctx, other, id, ""); return err },
		"retry":    func() error { _, _, err := w.s.Retry(ctx, other, id, ""); return err },
		"changes":  func() error { _, err := w.s.Changes(ctx, other, id, 0, 0); return err },
		"undo":     func() error { _, err := w.s.Undo(ctx, other, id); return err },
	} {
		if err := call(); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A document filed while a run was not going was queued to be filled, and the
// run taken up again asks for it itself.
func TestARunTakenUpTakesOverWhatWasQueuedSince(t *testing.T) {
	for name, c := range map[string]struct {
		state string // of the run, and of documents 1 to 3
		do    func(*world, int64) error
	}{
		"carried on": {`state = 'stopped', why = 'person'`, func(w *world, id int64) error {
			_, _, err := w.s.CarryOn(ctx, boss, id, w.show(boss, id).Rest)
			return err
		}},
		"tried again": {`state = 'ended'`, func(w *world, id int64) error {
			_, _, err := w.s.Retry(ctx, boss, id, w.show(boss, id).Rest)
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			id := w.start(fillCountry)[0].ID
			if name == "tried again" {
				w.exec(`UPDATE reprocess_documents SET state = 'unanswered' WHERE run_id = ?`, id)
			}
			w.exec(`UPDATE reprocess_documents SET state = 'done' WHERE run_id = ? AND document_id = 4`, id)
			w.exec(`UPDATE reprocess_runs SET ended_at = ?, `+c.state+` WHERE id = ?`, noon.Unix(), id)
			w.exec(`INSERT INTO attribute_fills (attribute_id, document_id) SELECT a.id, d.id FROM attributes a, documents d WHERE a.key = 'country'`)
			if err := c.do(w, id); err != nil {
				t.Fatal(err)
			}
			// Document 4 is done with and 5 was never in the run.
			if n := w.count(`SELECT count(*) FROM attribute_fills WHERE document_id IN (4, 5)`); n != 2 {
				t.Errorf("%d of the others still queued", n)
			}
			if n := w.count(`SELECT count(*) FROM attribute_fills`); n != 2 {
				t.Errorf("%d queued", n)
			}
		})
	}
}

func TestCarryingOnAllowsTheQuarterOnTheRestOnly(t *testing.T) {
	// One of four documents answered: the other three are expected to take three times as much.
	for name, c := range map[string]struct {
		model, spent    string
		within, outside int64
	}{
		"in dollars": {spent: "cost", within: 120_000, outside: 125_000},
		"in tokens":  {model: "some-model", spent: "input_tokens", within: 1_150_000, outside: 1_200_000},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if c.model != "" {
				w.f.model = c.model
			}
			id := w.start(fillCountry)[0].ID
			w.answered(id, 100_000, 1)
			// Twice over: the quarters do not add up.
			for range 2 {
				if _, _, err := w.s.CarryOn(ctx, boss, id, w.stop(id).Rest); err != nil {
					t.Fatal(err)
				}
			}
			for spent, within := range map[int64]bool{c.within: true, c.outside: false} {
				w.exec(`UPDATE reprocess_runs SET `+c.spent+` = ? WHERE id = ?`, spent, id)
				got, err := w.s.Spend(ctx, w.run(id))
				if err != nil {
					t.Fatal(err)
				}
				if got.Within != within {
					t.Errorf("at %d: %+v", spent, got)
				}
			}
		})
	}
}
