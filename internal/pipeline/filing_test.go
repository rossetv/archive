package pipeline

import (
	"context"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/store"
)

func TestADateThatCannotBeTrueIsNotStoredAndAsksForALook(t *testing.T) {
	for name, date := range map[string]string{"far future": "2062-01-01", "unreadable": "01/03/2026"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 3)
			e.fake.set("date", date)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "needs_look")
			e.jobsIdle(t)
			got := e.str(t, `SELECT coalesce(doc_date, 'none') || '|' || step || '|' || reason FROM documents WHERE id = ?`, id)
			if want := "none|date|The date on this document could not be used"; got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestADocumentWithADateThatCouldNotBeUsedWaitsUntilAPersonSaysItHasNone(t *testing.T) {
	ctx := context.Background()
	travel := anID{"field": "tag", "why": "It names a trip once", "printed": "", "others": []any{}}
	for name, c := range map[string]struct {
		doubts []any
		settle func(*store.Store, *env, int64) (api.DocumentResponse, error)
	}{
		"it has no date": {[]any{}, func(s *store.Store, e *env, id int64) (api.DocumentResponse, error) { return s.NoDate(ctx, e.alex, id) }},
		"accepted as it is, with a tag doubted": {[]any{travel}, func(s *store.Store, e *env, id int64) (api.DocumentResponse, error) {
			return s.Confirm(ctx, e.alex, id)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 3)
			e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'tag'`)
			e.fake.set("date", "31/02/2026")
			e.fake.set("tags", []string{"Travel"})
			e.fake.set("doubts", c.doubts)
			id := e.file(t, "A recipe for bread")
			r := e.review(t, id)
			if r.Cause != "no_date" || len(r.Doubts) != 1+len(c.doubts) || r.Doubts[0].Field != "date" {
				t.Fatalf("review = %+v", r)
			}
			if doc, err := c.settle(store.New(e.db), e, id); err != nil || doc.Status != "ready" {
				t.Fatalf("settled: %v, status %q", err, doc.Status)
			}
			e.fake.set("doubts", []any{})
			e.rerun(t, id, "classify")
			e.jobsIdle(t)
			if got := e.str(t, `SELECT status FROM documents WHERE id = ?`, id); got != "ready" {
				t.Errorf("read again, it is %q", got)
			}
		})
	}
}

func offeredDates(a, b string) anID {
	return anID{"field": "date", "why": "No date is printed as its own", "printed": "", "others": []any{
		map[string]any{"value": a, "printed": ""}, map[string]any{"value": b, "printed": ""},
	}}
}

func TestADocumentWithNoDateIsNotAskedForOneAndIsFiledUndated(t *testing.T) {
	t.Parallel()
	someDates := offeredDates("2024-03-01", "2024-04-01")
	for name, c := range map[string]struct {
		confidence string
		doubts     []any
	}{
		"the model is sure":              {"high", []any{}},
		"two dates offered, none chosen": {"medium", []any{someDates}},
		"low over the date alone":        {"low", []any{someDates}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 1)
			e.fake.set("date", "")
			e.fake.set("confidence", c.confidence)
			e.fake.set("reason", "The date is missing")
			e.fake.set("doubts", c.doubts)
			id := e.file(t, "A recipe for bread")
			e.status(t, id, "ready")
			if got := e.str(t, `SELECT coalesce(doc_date, 'none') || reason || doubts FROM documents WHERE id = ?`, id); got != "none" {
				t.Errorf("filed as %q", got)
			}
		})
	}
}

func TestDatesSeenButNotBelievedAreToldOnceAndUndoAsksAboutThem(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 1)
	e.fake.set("date", "")
	e.fake.set("confidence", "low")
	e.fake.set("reason", "The page names two dates and neither is its own")
	e.fake.set("doubts", []any{offeredDates("2024-01-05", "2024-02-06")})
	id := e.file(t, "A recipe for bread")
	e.fake.set("doubts", []any{offeredDates("2024-03-01", "2024-04-01")})
	e.rerun(t, id, "classify")
	e.jobsIdle(t)
	s := store.New(e.db)
	doc, err := s.Get(context.Background(), e.alex, id)
	if err != nil {
		t.Fatal(err)
	}
	var told []api.HistoryEntry
	for _, h := range doc.History {
		if h.Field == "date" {
			told = append(told, h)
		}
	}
	if len(told) != 1 || told[0].What != "Marked as having no date. No date is printed as its own. Seen on the paper: 1 Mar 2024 and 1 Apr 2024" {
		t.Fatalf("told %+v", told)
	}
	if _, err := s.Undo(context.Background(), e.alex, told[0].ID); err != nil {
		t.Fatal(err)
	}
	r := e.review(t, id)
	if r.Cause != "no_date" || len(r.Doubts) != 1 || r.Doubts[0].Field != "date" || r.Doubts[0].Why != "No date is printed as its own" ||
		len(r.Doubts[0].Others) != 2 || r.Doubts[0].Others[0].Value != "2024-03-01" {
		t.Errorf("after undo %+v", r)
	}
}

func TestADocumentTheModelIsUnsureOfWaitsWithoutBeingAskedForItsDate(t *testing.T) {
	t.Parallel()
	sender := anID{"field": "sender", "why": "The letterhead is torn", "printed": "", "others": []any{}}
	for name, c := range map[string]struct {
		doubts []any
		reason string
		asks   []string
	}{
		"nothing doubted by name": {[]any{}, "Hard to read", nil},
		"half of it unreadable":   {[]any{offeredDates("2024-03-01", "2024-04-01")}, "Hard to read", nil},
		"the sender too":          {[]any{offeredDates("2024-03-01", "2024-04-01"), sender}, "The letterhead is torn", []string{"sender"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 1)
			e.fake.set("date", "")
			e.fake.set("confidence", "low")
			e.fake.set("reason", "Hard to read")
			e.fake.set("unreadable", true)
			e.fake.set("doubts", c.doubts)
			id := e.file(t, "A recipe for bread")
			e.status(t, id, "needs_look")
			r := e.review(t, id)
			var asks []string
			for _, d := range r.Doubts {
				asks = append(asks, d.Field)
			}
			if r.Reason != c.reason || !slices.Equal(asks, c.asks) {
				t.Errorf("waits with %q, asking %v", r.Reason, asks)
			}
		})
	}
}

func TestAnOfferedDateThatCannotBeTrueStillAsks(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 1)
	e.fake.set("date", "")
	e.fake.set("confidence", "medium")
	e.fake.set("doubts", []any{offeredDates("2024-03-01", "2062-04-01")})
	id := e.file(t, "Printed 1 March 2024")
	r := e.review(t, id)
	if r.Cause != "no_date" || len(r.Doubts) != 1 || len(r.Doubts[0].Others) != 1 {
		t.Errorf("review = %+v", r)
	}

	// With a date from before there is nothing to ask.
	e.fake.set("date", "2024-03-01")
	e.fake.set("doubts", []any{})
	id = e.file(t, "A letter of 1 March 2024")
	e.fake.set("date", "")
	e.fake.set("doubts", []any{offeredDates("2024-03-01", "2062-04-01")})
	e.rerun(t, id, "classify")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT status FROM documents WHERE id = ?`, id); got != "ready" {
		t.Errorf("with a date from before it is %q", got)
	}
}

func TestACollectionHandedBackToTheRulesWhileFilingIsFiledAgainAtOnce(t *testing.T) {
	// One attempt only, so that waiting for another try would fail the document.
	e := newEnv(t, 1)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "ready")
	e.jobsIdle(t)
	bit := int64(classify.FieldCollection)
	if _, err := e.db.W.Exec(`UPDATE documents SET set_by_person = ?`, bit); err != nil {
		t.Fatal(err)
	}
	e.fake.mu.Lock()
	e.fake.duringClassify = func() {
		_, _ = e.db.W.Exec(`UPDATE documents SET set_by_person = 0`)
	}
	e.fake.mu.Unlock()
	e.rerun(t, id, "classify")
	e.jobsIdle(t)
	e.status(t, id, "ready")
	if _, classified, _ := e.calls(); classified != 3 {
		t.Errorf("%d classify calls, want one at upload and two for this run", classified)
	}
}

func TestAnImpossibleDateFromAnEarlierReadingIsCleared(t *testing.T) {
	e := newEnv(t, 3)
	e.fake.set("date", "")
	e.fake.duringClassify = func() {
		_, _ = e.db.W.Exec(`UPDATE documents SET doc_date = '2062-01-01'`)
	}
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.status(t, id, "needs_look")
	if got := e.str(t, `SELECT coalesce(doc_date, 'none') FROM documents WHERE id = ?`, id); got != "none" {
		t.Fatalf("date = %q", got)
	}
}

func TestADocumentWithAnUnreadPageIsFiledAndMarked(t *testing.T) {
	e := newEnv(t, 3)
	refuseCalls(e, t, func(int, int) bool { return true })
	id := e.upload(t, "bill.pdf", mixedPDF(billText, scanPage))
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	got := e.str(t, `SELECT title || '|' || step || '|' || reason FROM documents WHERE id = ?`, id)
	if want := "Electricity bill|retry|Page 2 could not be read"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestADateThatIsNotPrintedIsLeftEmptyWithoutAQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 1)
	e.on(t, "due", "expires")
	e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key IN ('due', 'expires')`)
	e.fake.set("due", "")
	e.fake.set("expires", "")
	e.fake.set("date", "")
	e.fake.set("confidence", "low")
	e.fake.set("doubts", []any{
		offeredDates("2024-03-01", "2024-04-01"),
		anID{"field": "due", "why": "No day to pay by is printed", "printed": "", "others": []any{}},
		anID{"field": "expires", "why": "No end is printed", "printed": "", "others": []any{}},
	})
	e.status(t, e.file(t, "A recipe for bread"), "ready")
}
