package store

import (
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
)

// asked puts document 9 in Review, unsure of its account or, with step, for want
// of that.
func asked(t *testing.T, s *Store, step string) {
	t.Helper()
	inReview(t, s, 9, `[{"field":"account","why":"two","accounts":[{"ids":["AE-20417"]}]}]`)
	if step != "" {
		run(t, s, "UPDATE documents SET step = ?, doubt = 0 WHERE id = 9", step)
	}
}

// ticking gives the store a clock that moves on a second at each reading.
func ticking(s *Store) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time {
		at = at.Add(time.Second)
		return at
	}
}

func TestUndoingAnAnswerTakesOffOnlyTheMarkItPutOnAValueLeftAsItWas(t *testing.T) {
	none := set("account", api.AttributeChange{Clear: true})
	answer := none
	answer.Confirm = true
	title := "Water bill"
	titled := answer
	titled.Title = &title
	claude := boss
	claude.ViaClaude = true
	act := func(r api.PatchRequest) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) { do(t, s, 9, r) }
	}
	take := func(field string) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) {
			undo(t, s, one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = 9 AND field = ? AND undone_at IS NULL", field))
		}
	}
	byClaude := func(field string) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) {
			if _, _, err := s.UndoAsOne(context.Background(), claude, entry(t, s, 9, field)); err != nil {
				t.Fatal(err)
			}
		}
	}
	ask := func(step string) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) { asked(t, s, step) }
	}
	for name, tc := range map[string]struct {
		steps  []func(*testing.T, *Store)
		marked bool
	}{
		"the answer's own": {steps: []func(*testing.T, *Store){ask(""), act(answer), take("confirmed")}},
		"typed and emptied before": {marked: true, steps: []func(*testing.T, *Store){
			act(typedID("1234 5678")), act(none), ask(""), act(answer), take("confirmed")}},
		"typed since": {marked: true, steps: []func(*testing.T, *Store){
			ask("sender"), act(answer), act(typedID("1234 5678")), take("confirmed")}},
		"typed since and undone after": {steps: []func(*testing.T, *Store){
			ask("sender"), act(answer), act(typedID("1234 5678")), take("confirmed"), take("account")}},
		"typed since and undone before": {steps: []func(*testing.T, *Store){
			ask("sender"), act(answer), act(typedID("1234 5678")), take("account"), take("confirmed")}},
		"typed since, undone by Claude": {steps: []func(*testing.T, *Store){
			ask("sender"), act(answer), act(typedID("1234 5678")), byClaude("account"), take("confirmed")}},
		"typed since, undone by Claude and put back": {marked: true, steps: []func(*testing.T, *Store){
			ask("sender"), act(answer), act(typedID("1234 5678")), byClaude("account"), take("confirmed"), take("account")}},
		"typed since, undone by Claude and put back before": {marked: true, steps: []func(*testing.T, *Store){
			ask("sender"), act(answer), act(typedID("1234 5678")), byClaude("account"), take("account"), take("confirmed")}},
		"given again after an undo": {marked: true, steps: []func(*testing.T, *Store){
			ask(""), act(answer), take("confirmed"), act(answer)}},
		"given twice and undone twice": {steps: []func(*testing.T, *Store){
			ask(""), act(answer), take("confirmed"), act(answer), take("confirmed")}},
		"with another detail corrected": {steps: []func(*testing.T, *Store){ask(""), act(titled), take("title")}},
		"with another detail corrected, Claude's undo of that put back": {marked: true, steps: []func(*testing.T, *Store){
			ask(""), act(titled), byClaude("title"), take("title")}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			ticking(s)
			for _, step := range tc.steps {
				step(t, s)
			}
			if _, byHand := value(t, s, 9, "account"); byHand != tc.marked {
				t.Errorf("marked = %v, want %v", byHand, tc.marked)
			}
		})
	}
}
