package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/reprocess"
)

func TestARunGoesThroughEveryDocumentOnceAndLeavesNothingAtTheProvider(t *testing.T) {
	w := newWorld(t, 3)
	id := w.begin()
	w.finish(id)
	w.onceEach(3)
	w.clean()
	r := w.run(id)
	if r.Why != "" || r.Cost != 3*perDoc || r.InputTokens != 300_000 || r.OutputTokens != 1800 || r.Billed != 3 {
		t.Errorf("%+v", r)
	}
	if n := w.count(`SELECT calls FROM ai_use WHERE model = ? AND way = 'redo' AND input_tokens = 300000 AND bytes > 0`, model); n != 3 {
		t.Errorf("%d calls recorded", n)
	}
}

func TestARestartAtAnyStepAsksAndPaysEachDocumentOnce(t *testing.T) {
	// stop is run with the way to end the program, and arranges when.
	for name, stop := range map[string]func(w *world, die func()){
		"before the create arrives": func(w *world, die func()) {
			w.p.on = func(route string) bool {
				if route != "create" {
					return false
				}
				die()
				return true
			}
		},
		"after the create": func(w *world, die func()) {
			w.p.lose = true
			w.p.on = func(route string) bool {
				if route == "create" {
					die()
				}
				return false
			}
		},
		"before the answers are stored": func(w *world, die func()) {
			w.p.on = func(route string) bool {
				if route != "results" {
					return false
				}
				die()
				return true
			}
		},
		"after the answers are stored": func(w *world, die func()) {
			w.p.on = func(route string) bool {
				if route != "delete" {
					return false
				}
				die()
				return true
			}
		},
		"half-way through using them": func(w *world, die func()) {
			w.f.using = func(doc int64) {
				if doc == 2 {
					die()
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 3)
			id := w.begin()
			ctx, die := context.WithCancel(context.Background())
			defer die()
			died := false
			stop(w, func() { died = true; die() })
			for range 20 {
				if ctx.Err() != nil {
					break
				}
				w.step(ctx)
			}
			if !died {
				t.Fatal("never reached the step")
			}
			w.p.set(func() { w.p.on = nil })
			w.f.using = nil
			w.restart()
			w.finish(id)
			w.onceEach(3)
			w.clean()
			if r := w.run(id); r.Cost != 3*perDoc {
				t.Errorf("cost %d", r.Cost)
			}
		})
	}
}

func TestABatchWhoseReplyWasLostIsFoundNotSentAgain(t *testing.T) {
	w := newWorld(t, 3)
	w.p.lose, w.p.hold = true, true
	id := w.begin()
	for range 5 {
		w.step(context.Background())
	}
	// It may be another's until it has ended: left alone, however long.
	w.pass(time.Hour)
	w.step(context.Background())
	if w.p.made() != 1 || w.p.cancels != 0 || w.p.undeleted() != 1 {
		t.Fatalf("%d batches, %d cancels, %s", w.p.made(), w.p.cancels, w.state())
	}
	w.p.end()
	w.finish(id)
	w.onceEach(3)
	w.clean()
}

func TestABatchNotListedYetIsNeitherSentAgainNorAnOutage(t *testing.T) {
	// The client reads the real clock to tell a batch sent just now.
	for name, start := range map[string]time.Time{"the client says too soon": time.Now(), "the client finds none": noon} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 3)
			w.clock = start
			w.p.lose, w.p.unlisted = true, true
			id := w.begin()
			for range 5 {
				w.step(context.Background())
			}
			if w.p.made() != 1 || w.docs(id, "sent") != 3 || w.run(id).Resting != "" {
				t.Fatalf("%d batches, resting %q, %s", w.p.made(), w.run(id).Resting, w.state())
			}
			w.p.set(func() { w.p.unlisted = false })
			w.finish(id)
			w.onceEach(3)
			w.clean()
		})
	}
}

// The wait for a batch nobody lists counts from when the send was given up,
// not from when it began: the send itself may have taken longer than the wait.
func TestALongSendWhoseReplyWasLostIsNotPaidTwice(t *testing.T) {
	for name, restarted := range map[string]bool{"the program goes on": false, "the program died sending": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 3)
			w.p.lose, w.p.unlisted = true, true
			w.p.on = func(route string) bool {
				if route == "create" && !restarted {
					w.pass(w.r.FindFor + time.Minute)
				}
				return false
			}
			id := w.begin()
			w.step(context.Background())
			if restarted {
				w.pass(w.r.FindFor + time.Minute)
				w.restart()
			}
			for range 3 {
				w.step(context.Background())
			}
			if w.p.made() != 1 || w.docs(id, "sent") != 3 {
				t.Fatalf("%d batches, %s", w.p.made(), w.state())
			}
			w.p.set(func() { w.p.unlisted = false })
			w.finish(id)
			w.onceEach(3)
			w.clean()
		})
	}
}

// The client deletes the input file of a batch it takes to be long unmade.
func TestTheClientCountsALongSendFromWhenItWasGivenUp(t *testing.T) {
	w := newWorld(t, 2)
	// The client reads the real clock.
	w.clock = time.Now().Add(-11 * time.Minute)
	w.r.FindFor = 0
	w.p.lose, w.p.unlisted = true, true
	w.p.on = func(route string) bool {
		if route == "create" {
			w.pass(11 * time.Minute)
		}
		return false
	}
	id := w.begin()
	for range 3 {
		w.step(context.Background())
	}
	if w.p.made() != 1 || w.docs(id, "sent") != 2 {
		t.Errorf("%d batches, %s", w.p.made(), w.state())
	}
}

func TestNoSecondBatchGoesWhileOneIsUnconfirmed(t *testing.T) {
	w := newWorld(t, 27)
	// With real usage known, nothing but the unconfirmed batch holds the rest back.
	w.exec(`INSERT INTO ai_use VALUES ('anthropic', ?, 'redo', 100, 33000000, 10000000, 60000)`, model)
	w.p.lose, w.p.unlisted = true, true
	w.f.need = map[int64]reprocess.Need{26: reprocess.Later, 27: reprocess.Later}
	id := w.begin()
	w.step(context.Background())
	w.f.mu.Lock()
	w.f.need = nil
	w.f.mu.Unlock()
	w.pass(w.r.Retry)
	for range 3 {
		w.step(context.Background())
	}
	if w.p.made() != 1 || w.docs(id, "waiting") != 2 {
		t.Errorf("%d batches, %s", w.p.made(), w.state())
	}
}

func TestABatchNobodyHeardOfIsSentOnceMoreAfterAWhile(t *testing.T) {
	w := newWorld(t, 2)
	ctx, die := context.WithCancel(context.Background())
	defer die()
	w.p.on = func(string) bool { die(); return true }
	id := w.begin()
	w.step(ctx)
	w.p.set(func() { w.p.on = nil })
	w.restart()
	w.pass(w.r.FindFor)
	w.finish(id)
	if w.p.made() != 1 {
		t.Errorf("%d batches", w.p.made())
	}
	w.onceEach(2)
}

func TestARefusalThatComesAfterStopStillEndsTheRun(t *testing.T) {
	w := newWorld(t, 2)
	w.p.hold = true
	w.p.errs = map[int64]string{1: "not_found_error", 2: "not_found_error"}
	id := w.begin()
	w.step(context.Background())
	// It finishes just before Stop.
	w.p.end()
	if _, _, err := w.s.Stop(context.Background(), boss, id); err != nil {
		t.Fatal(err)
	}
	w.finish(id)
	if r := w.run(id); r.Why != "no_half_price" {
		t.Errorf("%s", w.state())
	}
}

func TestACandidateThatIsAnothersIsLeftAlone(t *testing.T) {
	w := newWorld(t, 2)
	w.p.on = func(route string) bool { return route == "create" }
	id := w.begin()
	w.step(context.Background())
	// Another program's batch of as many, made at that time.
	other := &made{id: "theirs", docs: []int64{7, 8}, ids: []string{"x-7", "x-8"}, created: w.now()}
	w.p.set(func() { w.p.on = nil; w.p.batches = append(w.p.batches, other) })
	for range 8 {
		w.step(context.Background())
	}
	if w.p.made() != 1 || w.p.cancels != 0 || other.deleted {
		t.Fatalf("%d batches, %d cancels, %s", w.p.made(), w.p.cancels, w.state())
	}
	w.p.set(func() { other.ended = true })
	w.finish(id)
	if w.p.cancels != 0 || other.deleted || w.f.used[1] != 1 || w.f.used[2] != 1 {
		t.Errorf("theirs deleted %v, used %v", other.deleted, w.f.used)
	}
}

func TestStopKeepsAnswersChangesNothingAndCarryOnSendsOnlyTheRest(t *testing.T) {
	w := newWorld(t, 30)
	w.p.hold = true
	id := w.begin()
	w.step(context.Background())
	// The batch finishes just before Stop: its answers are paid for.
	w.p.end()
	if _, _, err := w.s.Stop(context.Background(), boss, id); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		w.step(context.Background())
	}
	if len(w.f.used) != 0 || w.p.made() != 1 || w.docs(id, "answered") != 25 || w.run(id).State != "stopped" {
		t.Fatalf("used %d, %d batches, %s", len(w.f.used), w.p.made(), w.state())
	}
	w.clean()
	if _, _, err := w.s.CarryOn(context.Background(), boss, id, w.rest(id)); err != nil {
		t.Fatal(err)
	}
	w.finish(id)
	w.onceEach(30)
	w.clean()
}

// rest is the figure the page shows for carrying on.
func (w *world) rest(id int64) string {
	w.t.Helper()
	list, err := w.s.List(context.Background(), boss)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, r := range list {
		if r.ID == id {
			return r.Rest
		}
	}
	w.t.Fatal("not listed")
	return ""
}

func TestThreeStopsLeaveNothingUnanswered(t *testing.T) {
	w := newWorld(t, 3)
	w.p.hold = true
	id := w.begin()
	for range 3 {
		w.until("sent", func() bool { return w.docs(id, "sent") == 3 })
		if _, _, err := w.s.Stop(context.Background(), boss, id); err != nil {
			t.Fatal(err)
		}
		w.until("cancelled and deleted", func() bool { return w.docs(id, "waiting") == 3 && w.p.undeleted() == 0 })
		if _, _, err := w.s.CarryOn(context.Background(), boss, id, w.rest(id)); err != nil {
			t.Fatal(err)
		}
		w.p.set(func() { w.p.hold = true })
	}
	w.p.end()
	w.finish(id)
	w.onceEach(3)
	w.clean()
}

func TestStopIsSeenBetweenDocuments(t *testing.T) {
	w := newWorld(t, 3)
	id := w.begin()
	w.f.using = func(doc int64) {
		if doc == 2 {
			if _, _, err := w.s.Stop(context.Background(), boss, id); err != nil {
				t.Error(err)
			}
		}
	}
	for range 6 {
		w.step(context.Background())
	}
	if w.f.used[1] != 1 || len(w.f.used) != 1 || w.docs(id, "answered") != 2 {
		t.Errorf("used %v, %s", w.f.used, w.state())
	}
}

func TestStopWhileTheRequestsAreBuiltSendsNothing(t *testing.T) {
	w := newWorld(t, 3)
	id := w.begin()
	w.f.asked = func(doc int64) {
		if _, _, err := w.s.Stop(context.Background(), boss, id); err != nil {
			t.Error(err)
		}
	}
	for range 4 {
		w.step(context.Background())
	}
	if w.p.made() != 0 {
		t.Errorf("sent after Stop: %s", w.state())
	}
}

func TestARuleChangedCancelsAndDeletesWhatIsOutAndSendsNoMore(t *testing.T) {
	for name, stopped := range map[string]bool{"while running": false, "while stopped": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 30)
			w.p.hold = true
			id := w.begin()
			w.step(context.Background())
			if stopped {
				if _, _, err := w.s.Stop(context.Background(), boss, id); err != nil {
					t.Fatal(err)
				}
			}
			w.exec(`DELETE FROM classification_rules WHERE position = 1`)
			w.finish(id)
			if r := w.run(id); r.Why != "rule_changed" || w.p.cancels != 1 || w.p.made() != 1 || len(w.f.used) != 0 {
				t.Errorf("%s: %d cancels, %d batches, used %d", r.Why, w.p.cancels, w.p.made(), len(w.f.used))
			}
			w.clean()
			_, _, err := w.s.CarryOn(context.Background(), boss, id, "")
			var changed *reprocess.RunChanged
			if !errors.As(err, &changed) {
				t.Errorf("carry on: %v", err)
			}
		})
	}
}

func TestARunAfterACheaperOneStillTriesAFewAndStops(t *testing.T) {
	w := newWorld(t, 40)
	w.exec(`INSERT INTO ai_use VALUES ('anthropic', ?, 'redo', 25, 25 * 330000, 25 * 100000, 25 * 600)`, model)
	w.p.input = 500_000
	id := w.begin()
	w.until("stopped", func() bool { return w.run(id).State == "stopped" })
	for range 5 {
		w.step(context.Background())
	}
	if r := w.run(id); r.Why != "over_estimate" || w.p.made() != 1 || len(w.p.paid()) != 25 {
		t.Errorf("%s: %d batches, %d paid", r.Why, w.p.made(), len(w.p.paid()))
	}
	w.clean()
}

func TestOneOfTheFirstRefusedUnbilledStillLeavesTwoBatches(t *testing.T) {
	w := newWorld(t, 40)
	w.p.errs[1] = "invalid_request_error"
	id := w.begin()
	w.finish(id)
	if w.p.made() != 2 {
		t.Errorf("%d batches: %s", w.p.made(), w.state())
	}
}

func TestAfterTheFirstAnswersNoBatchWaitsForAnother(t *testing.T) {
	w := newWorld(t, 1)
	// 540 documents: the first few, a full batch and what is left.
	w.exec(`WITH RECURSIVE n(id) AS (VALUES (2) UNION ALL SELECT id + 1 FROM n WHERE id < 540)
		INSERT INTO documents (id, collection_id, owner_id, title, status, filename, mime, sha256, size, pages, source, created_at, updated_at)
		SELECT id, 1, 1, 'Bill', 'ready', 'f.pdf', 'application/pdf', printf('%064d', id), 1, 1, 'upload', 1, 1 FROM n`)
	w.p.errs[1] = "invalid_request_error"
	w.p.hold = true
	w.begin()
	w.step(context.Background())
	w.p.end()
	w.p.set(func() { w.p.hold = true })
	for range 3 {
		w.step(context.Background())
	}
	if w.p.made() != 3 {
		t.Errorf("%d batches: %s", w.p.made(), w.state())
	}
}

func TestHalfPriceRefusedEndsTheRunWithoutSingleCalls(t *testing.T) {
	for why, models := range map[string][]string{"no_half_price": {model}, "model_gone": {"claude-other"}} {
		t.Run(why, func(t *testing.T) {
			w := newWorld(t, 3)
			w.p.models = models
			for doc := int64(1); doc <= 3; doc++ {
				w.p.errs[doc] = "not_found_error"
			}
			id := w.begin()
			w.finish(id)
			if r := w.run(id); r.Why != why || w.p.made() != 1 || len(w.f.calls) != 0 || r.Cost != 0 {
				t.Errorf("%s: %d batches, %d calls, cost %d", r.Why, w.p.made(), len(w.f.calls), r.Cost)
			}
			noted := w.count(`SELECT count(*) FROM no_half_price WHERE model = ?`, model)
			if (noted == 1) != (why == "no_half_price") {
				t.Errorf("noted %d", noted)
			}
			if n := w.count(`SELECT count(*) FROM reprocess_documents WHERE tries > 0`); n != 0 {
				t.Errorf("%d documents counted a try", n)
			}
			w.clean()
		})
	}
}

func TestDocumentsWithoutAnAnswerAreTriedAgainInTheSameRun(t *testing.T) {
	w := newWorld(t, 4)
	w.p.errs = map[int64]string{1: "api_error", 2: "refusal", 3: "broken"}
	id := w.begin()
	batch := w.run(id).Batch
	w.finish(id)
	// The failing provider gets three tries, a bad answer two, a refusal one.
	if p := w.p.paid(); p[1] != 3 || p[2] != 1 || p[3] != 2 || p[4] != 1 || w.docs(id, "unanswered") != 3 {
		t.Fatalf("paid %v, %s", p, w.state())
	}
	w.p.set(func() { w.p.errs = map[int64]string{} })
	if _, _, err := w.s.Retry(context.Background(), boss, id, w.rest(id)); err != nil {
		t.Fatal(err)
	}
	w.finish(id)
	if w.docs(id, "done") != 4 || w.run(id).Batch != batch || w.f.used[4] != 1 {
		t.Errorf("%s", w.state())
	}
	w.clean()
}

func TestAnAnswerLeftOutIsAskedAgainButNotForEver(t *testing.T) {
	w := newWorld(t, 2)
	w.p.omit[2] = true
	id := w.begin()
	w.finish(id)
	if w.docs(id, "unanswered") != 1 || w.f.used[1] != 1 || w.p.made() != 3 {
		t.Errorf("%d batches, %s", w.p.made(), w.state())
	}
}

func TestADocumentChangedMeanwhileIsAskedThreeTimes(t *testing.T) {
	w := newWorld(t, 2)
	w.f.outcome[1] = reprocess.Again
	id := w.begin()
	w.finish(id)
	if p := w.p.paid(); p[1] != 3 || p[2] != 1 || w.docs(id, "unanswered") != 1 {
		t.Errorf("paid %v, %s", p, w.state())
	}
}

func TestADocumentWithNothingToAskIsDoneOrLeftUnpaid(t *testing.T) {
	w := newWorld(t, 3)
	w.f.need = map[int64]reprocess.Need{1: reprocess.Nothing, 2: reprocess.Gone}
	id := w.begin()
	w.finish(id)
	if p := w.p.paid(); len(p) != 1 || w.docs(id, "done") != 2 || w.docs(id, "left") != 1 {
		t.Errorf("paid %v, %s", p, w.state())
	}
}

func TestABatchTooLargeForTheProviderIsHalved(t *testing.T) {
	w := newWorld(t, 8)
	w.p.most = 2
	id := w.begin()
	w.finish(id)
	w.onceEach(8)
	w.clean()
	if w.p.made() != 4 {
		t.Errorf("%d batches", w.p.made())
	}
}

func TestARateLimitIsWaitedOutBeforeABatchIsHalved(t *testing.T) {
	w := newWorld(t, 4)
	w.p.tooMany = 1
	id := w.begin()
	w.finish(id)
	if w.p.made() != 1 {
		t.Errorf("%d batches", w.p.made())
	}
}

func TestABatchRefusedBehindOthersWaitsForThemAndIsNotHalved(t *testing.T) {
	w := newWorld(t, 4)
	w.f.apart = true
	w.p.room, w.p.hold = 6, true
	runs := w.start(reprocess.Subject{Rules: []string{british}}, reprocess.Subject{Rules: []string{short}})
	for range 40 {
		w.step(context.Background())
	}
	w.p.end()
	w.finish(runs[0].ID)
	w.finish(runs[1].ID)
	if w.p.made() != 2 {
		t.Errorf("%d batches", w.p.made())
	}
}

func TestADocumentBeingReadDuringAnOriginRunIsNotCountedAsFailed(t *testing.T) {
	w := newWorld(t, 2)
	w.exec(`UPDATE attributes SET enabled = 1 WHERE builtin = 'origin'`)
	w.f.outcome[1] = reprocess.Again
	id := w.start(reprocess.Subject{Key: "origin", Way: "fill"})[0].ID
	for range 10 {
		w.step(context.Background())
	}
	if w.docs(id, "waiting") != 1 || w.count(`SELECT tries FROM reprocess_documents WHERE document_id = 1`) != 0 {
		t.Fatalf("looked %d times: %s", w.f.looked[1], w.state())
	}
	if n := w.f.looked[1]; n > 10 {
		t.Errorf("looked %d times", n)
	}
	w.f.outcome[1] = reprocess.Changed
	w.finish(id)
	if w.docs(id, "done") != 2 {
		t.Errorf("%s", w.state())
	}
}

// Our own failure shares the count of tries with the provider's, so a document
// with a paid answer can end up unanswered.
func TestTryingAgainUsesTheAnswerAlreadyPaidFor(t *testing.T) {
	w, id := full(t, 2)
	fail := true
	w.f.call = func(doc int64) error {
		switch {
		case doc == 2:
			return &ai.Error{Kind: ai.Permanent, BadRequest: true}
		case w.f.calls[1] < 3:
			return &ai.Error{Kind: ai.Temporary}
		}
		return nil
	}
	w.f.using = func(int64) {
		if fail {
			panic("boom")
		}
	}
	w.finish(id)
	if w.docs(id, "unanswered") != 2 {
		t.Fatal(w.state())
	}
	fail = false
	w.f.call = nil
	spent := w.run(id).Cost
	if _, _, err := w.s.Retry(context.Background(), boss, id, w.rest(id)); err != nil {
		t.Fatal(err)
	}
	if r := w.run(id); r.Estimate != spent-spent/5+2*perDoc {
		t.Errorf("agreed %d after %d spent: the paid answer is counted again", r.Estimate, spent)
	}
	w.finish(id)
	if w.f.calls[1] != 3 || w.f.used[1] != 1 || w.docs(id, "done") != 2 {
		t.Errorf("%v, %s", w.f.calls, w.state())
	}
}

func TestABatchTheProviderForgotIsNeverSentAgain(t *testing.T) {
	w := newWorld(t, 2)
	w.p.hold = true
	id := w.begin()
	w.step(context.Background())
	w.p.set(func() { w.p.batches[0].deleted = true })
	w.finish(id)
	if w.docs(id, "unanswered") != 2 || w.p.made() != 1 {
		t.Errorf("%d batches, %s", w.p.made(), w.state())
	}
}

func TestAFailedDeleteIsTriedAgain(t *testing.T) {
	w := newWorld(t, 2)
	w.p.failDel = 3
	id := w.begin()
	w.finish(id)
	w.clean()
}

func TestRunsOverDifferentDetailsGoSideBySide(t *testing.T) {
	w := newWorld(t, 3)
	w.f.apart = true
	runs := w.start(reprocess.Subject{Rules: []string{british}}, reprocess.Subject{Rules: []string{short}})
	w.p.hold = true
	w.step(context.Background())
	// Neither waits for the other to end.
	if w.p.made() != 2 {
		t.Fatalf("%d batches out: %s", w.p.made(), w.state())
	}
	w.p.end()
	w.finish(runs[0].ID)
	w.finish(runs[1].ID)
	w.clean()
}

func TestTwoRunsOverOneDetailSendEachDocumentOnceEach(t *testing.T) {
	w := newWorld(t, 3)
	w.p.hold = true
	runs := w.start(reprocess.Subject{Rules: []string{british}}, reprocess.Subject{Rules: []string{short}})
	for range 3 {
		w.step(context.Background())
	}
	if w.p.made() != 1 || w.run(runs[0].ID).Resting != "" || w.run(runs[1].ID).Resting != "other" {
		t.Errorf("%d batches out: %s", w.p.made(), w.state())
	}
	w.p.end()
	w.finish(runs[0].ID)
	w.finish(runs[1].ID)
	if p := w.p.paid(); p[1] != 2 || p[2] != 2 || p[3] != 2 {
		t.Errorf("paid %v", p)
	}
}

func TestARunCarriedOnWaitsForWhatAYoungerOneHasOut(t *testing.T) {
	w := newWorld(t, 3)
	w.p.hold = true
	runs := w.start(reprocess.Subject{Rules: []string{british}}, reprocess.Subject{Rules: []string{short}})
	older, younger := runs[0].ID, runs[1].ID
	w.step(context.Background())
	if _, _, err := w.s.Stop(context.Background(), boss, older); err != nil {
		t.Fatal(err)
	}
	// A stopped run blocks nobody.
	w.until("sent by the younger", func() bool { return w.docs(younger, "sent") == 3 && w.docs(older, "waiting") == 3 })
	if _, _, err := w.s.CarryOn(context.Background(), boss, older, w.rest(older)); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		w.step(context.Background())
	}
	if w.p.made() != 2 || w.run(older).Resting != "other" {
		t.Errorf("%d batches: %s", w.p.made(), w.state())
	}
	w.p.end()
	w.finish(older)
	w.finish(younger)
	if p := w.p.paid(); p[1] != 2 || p[2] != 2 || p[3] != 2 {
		t.Errorf("paid %v", p)
	}
}

func TestAProviderThatIsDownIsWaitedForLongerEachTime(t *testing.T) {
	w := newWorld(t, 2)
	id := w.begin()
	w.url = "http://127.0.0.1:1"
	var waits []time.Duration
	for range 6 {
		at := w.r.look(context.Background())
		waits = append(waits, at)
		w.pass(at)
	}
	if w.run(id).Resting != "down" || waits[0] != time.Minute || waits[1] != 2*time.Minute || waits[5] > 15*time.Minute {
		t.Errorf("%v, %s", waits, w.state())
	}
	if w.docs(id, "waiting") != 2 {
		t.Errorf("%s", w.state())
	}
}

func TestWithoutAKeyARunRestsUntilSettingsChange(t *testing.T) {
	w := newWorld(t, 2)
	id := w.begin()
	w.f.noKey = true
	w.step(context.Background())
	if w.run(id).Resting != "key" {
		t.Fatal(w.state())
	}
	w.f.noKey = false
	w.clock = noon
	w.r.look(context.Background())
	if w.p.made() != 0 {
		t.Fatal("tried before it was told to")
	}
	w.r.Wake()
	w.r.look(context.Background())
	if w.p.made() != 1 {
		t.Errorf("not tried when woken: %s", w.state())
	}
	w.finish(id)
	if w.run(id).Resting != "" {
		t.Errorf("still resting")
	}
}

func TestAnUnknownRefusalEndsWithDocumentsUnanswered(t *testing.T) {
	w := newWorld(t, 2)
	w.p.refuse = "something new"
	id := w.begin()
	w.finish(id)
	if r := w.run(id); r.Why != "" || w.docs(id, "unanswered") != 2 {
		t.Errorf("%s", w.state())
	}
}

// full is a world whose model is refused at half price.
func full(t *testing.T, docs int) (*world, int64) {
	w := newWorld(t, docs)
	w.exec(`INSERT INTO no_half_price VALUES ('anthropic', ?, ?)`, model, noon.Unix())
	id := w.begin()
	if w.run(id).Rate != "full" {
		t.Fatal("not at full price")
	}
	return w, id
}

func TestAtFullPriceADocumentAlwaysRefusedForComingTooFastLetsTheOthersGoFirst(t *testing.T) {
	w, id := full(t, 3)
	w.f.call = func(doc int64) error {
		if doc == 1 {
			return &ai.Error{Kind: ai.Temporary, Pause: true}
		}
		return nil
	}
	calls := func() (n int) {
		for _, c := range w.f.calls {
			n += c
		}
		return n
	}
	w.until("called three times", func() bool { return calls() >= 3 })
	if w.f.calls[2] != 1 || w.f.calls[3] != 1 {
		t.Errorf("calls %v: %s", w.f.calls, w.state())
	}
	if n := w.count(`SELECT tries FROM reprocess_documents WHERE run_id = ? AND document_id = 1`, id); n != 0 {
		t.Errorf("%d tries used", n)
	}
}

func TestAtFullPriceDocumentsAreCalledOneAtATimeAfterFiling(t *testing.T) {
	w, id := full(t, 3)
	w.exec(`INSERT INTO jobs (document_id, kind, state, run_after, created_at, updated_at) VALUES (1, 'classify', 'queued', 0, 0, 0)`)
	w.step(context.Background())
	if len(w.f.calls) != 0 {
		t.Fatal("called while a job was due")
	}
	// Work that is behind is not waited for.
	w.exec(`UPDATE jobs SET payload = '{"behind":true}'`)
	w.r.look(context.Background())
	if len(w.f.calls) != 1 {
		t.Fatalf("%d calls in one look", len(w.f.calls))
	}
	w.finish(id)
	if r := w.run(id); r.Cost != 3*2*perDoc || w.p.made() != 0 || w.f.used[3] != 1 || w.f.calls[3] != 1 {
		t.Errorf("cost %d, %v", r.Cost, w.f.calls)
	}
}

func TestACallCutOffByARestartIsNotSentAgain(t *testing.T) {
	w, id := full(t, 1)
	ctx, die := context.WithCancel(context.Background())
	defer die()
	w.f.call = func(int64) error { die(); return context.Canceled }
	w.r.look(ctx)
	w.f.call = nil
	w.restart()
	w.finish(id)
	if w.f.calls[1] != 1 || w.docs(id, "unanswered") != 1 {
		t.Errorf("%d calls, %s", w.f.calls[1], w.state())
	}
}

func TestAtFullPriceStopWhileTheRequestIsBuiltMakesNoCall(t *testing.T) {
	w, id := full(t, 2)
	w.f.asked = func(int64) {
		if _, _, err := w.s.Stop(context.Background(), boss, id); err != nil {
			t.Error(err)
		}
	}
	for range 4 {
		w.step(context.Background())
	}
	if len(w.f.calls) != 0 || w.docs(id, "waiting") != 2 {
		t.Errorf("%v, %s", w.f.calls, w.state())
	}
}

func TestAModelGoneAtFullPriceEndsTheRun(t *testing.T) {
	w, id := full(t, 2)
	w.f.call = func(int64) error { return &ai.Error{Kind: ai.Permanent, NoModel: true} }
	w.finish(id)
	if r := w.run(id); r.Why != "model_gone" || len(w.f.calls) != 1 {
		t.Errorf("%s: %v", r.Why, w.f.calls)
	}
}

func TestAnOriginRunLooksAtEachDocumentWithoutAProvider(t *testing.T) {
	w := newWorld(t, 3)
	w.exec(`UPDATE attributes SET enabled = 1 WHERE builtin = 'origin'`)
	w.f.noKey = true
	id := w.start(reprocess.Subject{Key: "origin", Way: "fill"})[0].ID
	w.finish(id)
	if len(w.f.looked) != 3 || w.p.made() != 0 {
		t.Errorf("%v, %s", w.f.looked, w.state())
	}
}

func TestAPanicOnOneDocumentLeavesTheOthersToBeDone(t *testing.T) {
	w := newWorld(t, 3)
	w.f.using = func(doc int64) {
		if doc == 1 {
			panic("boom")
		}
	}
	id := w.begin()
	w.finish(id)
	if w.docs(id, "unanswered") != 1 || w.f.used[2] != 1 || w.f.used[3] != 1 {
		t.Errorf("%s", w.state())
	}
}

func TestRunGoesOnUntilItIsToldToEnd(t *testing.T) {
	w := newWorld(t, 2)
	w.exec(`UPDATE attributes SET enabled = 1 WHERE builtin = 'origin'`)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.r.Run(ctx) }()
	looked := make(chan int64, 2)
	w.f.using = nil
	w.f.lookedAt = looked
	// Started after the loop, which is then only told by Wake.
	w.start(reprocess.Subject{Key: "origin", Way: "fill"})
	for range 2 {
		select {
		case <-looked:
		case <-time.After(5 * time.Second):
			t.Fatal("not woken")
		}
	}
	stop()
	<-done
}

// lost is a full-price run whose real requests all reach the provider, which
// answers each with fail: nothing that can be read.
func lost(t *testing.T, docs int, fail func(*http.Request)) (*world, int64, *atomic.Int64) {
	w, id := full(t, docs)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		requests.Add(1)
		fail(r)
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(server.Close)
	w.url = server.URL
	w.f.send = func(ctx context.Context, c *ai.Client, ask ai.Ask) (json.RawMessage, ai.Usage, error) {
		return c.Classify(ctx, model, ask.System, ask.Rules, ask.User, ask.Schema)
	}
	return w, id, &requests
}

func TestACallWhoseAnswerIsLostIsNotSentAgain(t *testing.T) {
	w, id, requests := lost(t, 4, func(*http.Request) {})
	w.r.look(context.Background())
	// The run rests, so an outage does not go through the documents at once.
	w.r.look(context.Background())
	if requests.Load() != 1 || w.run(id).Resting != "down" {
		t.Fatalf("%d requests: %s", requests.Load(), w.state())
	}
	w.finish(id)
	if requests.Load() != 4 || w.docs(id, "unanswered") != 4 {
		t.Errorf("%d requests: %s", requests.Load(), w.state())
	}
}

func TestACallCutOffByItsTimeLimitIsNotSentAgain(t *testing.T) {
	w, id, requests := lost(t, 1, func(r *http.Request) { <-r.Context().Done() })
	// The limit is the pipeline's, on each request.
	send := w.f.send
	w.f.send = func(ctx context.Context, c *ai.Client, ask ai.Ask) (json.RawMessage, ai.Usage, error) {
		ctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		return send(ctx, c, ask)
	}
	w.finish(id)
	if requests.Load() != 1 || w.docs(id, "unanswered") != 1 {
		t.Errorf("%d requests: %s", requests.Load(), w.state())
	}
}

func TestAProviderThatOnlyAsksToWaitUsesNoTryOfADocument(t *testing.T) {
	w, id := full(t, 1)
	w.f.call = func(int64) error { return &ai.Error{Kind: ai.Temporary, Pause: true} }
	// More looks than a document has tries.
	for range 5 {
		w.r.look(context.Background())
		w.pass(w.r.DownMax)
	}
	if w.docs(id, "waiting") != 1 || w.count(`SELECT tries FROM reprocess_documents`) != 0 || w.f.calls[1] < 4 {
		t.Errorf("%d calls: %s", w.f.calls[1], w.state())
	}
	// Refused for hours, it may be this request alone, and tries count.
	w.pass(7 * time.Hour)
	for range 5 {
		w.r.look(context.Background())
		w.pass(w.r.DownMax)
	}
	if w.docs(id, "unanswered") != 1 {
		t.Errorf("still waiting: %s", w.state())
	}
}

func TestADocumentTheProgramStoppedBeforeSendingOnlyWaits(t *testing.T) {
	w, id := full(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	w.f.send = func(context.Context, *ai.Client, ai.Ask) (json.RawMessage, ai.Usage, error) {
		cancel()
		return nil, ai.Usage{}, &ai.Error{Kind: ai.Temporary, Unsent: true}
	}
	w.r.look(ctx)
	if w.docs(id, "waiting") != 1 {
		t.Errorf("%s", w.state())
	}
}

func TestAnOlderRunRestingForItsKeyHoldsNoYoungerOneUp(t *testing.T) {
	w := newWorld(t, 3)
	w.p.hold = true
	older := w.start(reprocess.Subject{Rules: []string{british}})[0].ID
	w.f.noKey = true
	w.r.look(context.Background())
	w.f.noKey = false
	// Not woken, so the older one rests on.
	w.s.Wake = func() {}
	younger := w.start(reprocess.Subject{Rules: []string{short}})[0].ID
	for range 3 {
		w.r.look(context.Background())
	}
	if w.p.made() != 1 || w.docs(younger, "sent") != 3 || w.run(older).Resting != "key" {
		t.Fatalf("%d batches: %s", w.p.made(), w.state())
	}
	// The key works again, with the younger one's documents still out.
	w.pass(w.r.KeyWait)
	for range 3 {
		w.r.look(context.Background())
	}
	if w.p.made() != 1 || w.docs(older, "waiting") != 3 {
		t.Fatalf("both pay at once: %d batches: %s", w.p.made(), w.state())
	}
	w.p.end()
	w.finish(older)
	w.finish(younger)
	if p := w.p.paid(); p[1] != 2 || p[2] != 2 || p[3] != 2 {
		t.Errorf("paid %v", p)
	}
}
