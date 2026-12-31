package pipeline

import (
	"context"
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/store"
)

func TestTheAccountShownOnOneBillIsReadThereOnTheSendersOthers(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	const point = "70012233"
	// The model doubts between the two numbers, and names the supply point first.
	bills := 0
	bill := func(customer string) int64 {
		bills++ // each is another paper
		e.fake.set("account", idAnswer(point, customer))
		return e.file(t, fmt.Sprintf("Bill %d. Supply point %s Your customer number %s", bills, point, customer))
	}
	first, second := bill("512340981"), bill("836227104")
	for _, id := range []int64{first, second} {
		e.status(t, id, "needs_look")
	}

	number := "512340981"
	st := store.New(e.db)
	got, err := st.Edit(context.Background(), e.alex, first,
		api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &number}}, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.FiledAlong == nil || got.FiledAlong.Others != 1 {
		t.Errorf("filed_along = %+v", got.FiledAlong)
	}
	filed := func(id int64, want string) {
		t.Helper()
		e.status(t, id, "ready")
		if held := e.held(t, id, "account"); held != want {
			t.Errorf("document %d is on %q, want %q", id, held, want)
		}
	}
	filed(second, "836227104")
	filed(bill("512340981"), "512340981")
	filed(bill("499000127"), "499000127")

	// Nor does a doubt of the model's own about it ask.
	e.fake.set("doubts", []any{anID{"field": "account", "why": "Two numbers could be it", "printed": "", "others": []any{anID{"value": "640118253", "printed": "640118253"}}}})
	filed(bill("640118253"), "640118253")
	e.fake.set("doubts", []any{anID{"field": "account", "why": "Two numbers could be it", "printed": "", "others": []any{anID{"value": "730226418", "printed": "730226418"}}},
		anID{"field": "type", "why": "It may be a notice", "printed": "", "others": []any{anID{"value": "Notice", "printed": ""}}}})
	both := bill("730226418")
	e.status(t, both, "needs_look")
	if d := e.review(t, both).Doubts; len(d) != 1 || d[0].Field != "type" {
		t.Errorf("asked %+v, want only the type", d)
	}
	// Nor where that is all that made the reading low, on a new account or one there already.
	e.fake.set("confidence", "low")
	e.fake.set("reason", "Two numbers could be it")
	for _, number := range []string{"294417360", "512340981"} {
		e.fake.set("doubts", []any{anID{"field": "account", "why": "Two numbers could be it", "printed": "", "others": []any{anID{"value": number, "printed": number}}}})
		filed(bill(number), number)
	}

	// What else is wrong with the reading still does.
	e.fake.set("confidence", "low")
	e.fake.set("reason", "Most of the page is unreadable")
	e.fake.set("date", "")
	e.fake.set("doubts", []any{anID{"field": "account", "why": "Two numbers could be it", "printed": "", "others": []any{anID{"value": "381940275", "printed": "381940275"}}}})
	dim := bill("381940275")
	e.status(t, dim, "needs_look")
	if r := e.review(t, dim); r.Reason != "Most of the page is unreadable" || len(r.Doubts) != 0 || e.held(t, dim, "account") != "381940275" {
		t.Errorf("it waits with %q, asking %+v, on %q", r.Reason, r.Doubts, e.held(t, dim, "account"))
	}
	e.fake.set("confidence", "high")
	e.fake.set("reason", "")
	e.fake.set("date", "2026-02-03")
	e.fake.set("doubts", []any{})

	// One that a person takes back stays theirs when it is read again.
	doc, err := st.Get(context.Background(), e.alex, second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Undo(context.Background(), e.alex, doc.History[0].ID); err != nil {
		t.Fatal(err)
	}
	e.fake.set("account", idAnswer(point, "836227104"))
	if _, _, err := e.p.Rerun(context.Background(), e.alex, []int64{second}, "classify", 1); err != nil {
		t.Fatal(err)
	}
	e.jobsIdle(t)
	e.status(t, second, "needs_look")

	// Another sender may print anything there.
	e.fake.set("sender", "Northern Gas")
	e.status(t, bill("275118364"), "needs_look")
}
