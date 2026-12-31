package pipeline

import (
	"context"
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
	bill := func(customer string) int64 {
		e.fake.set("account", idAnswer(point, customer))
		return e.file(t, "Supply point "+point+" Your customer number "+customer)
	}
	first, second := bill("512340981"), bill("836227104")
	for _, id := range []int64{first, second} {
		e.status(t, id, "needs_look")
	}

	number := "512340981"
	got, err := store.New(e.db).Edit(context.Background(), e.alex, first,
		api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &number}}, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.FiledAlong == nil || got.FiledAlong.Others != 1 {
		t.Errorf("filed_along = %+v", got.FiledAlong)
	}
	for _, c := range []struct {
		id   int64
		want string
	}{{second, "836227104"}, {bill("512340981"), "512340981"}, {bill("499000127"), "499000127"}} {
		e.status(t, c.id, "ready")
		if held := e.held(t, c.id, "account"); held != c.want {
			t.Errorf("document %d is on %q, want %q", c.id, held, c.want)
		}
	}

	// Another sender may print anything there.
	e.fake.set("sender", "Northern Gas")
	e.status(t, bill("275118364"), "needs_look")
}
