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

// Two new IDs on document 9, the way a person tries each answer in turn.
func TestBothNewIDsAreOneAccountAfterEachWasTriedAndUndone(t *testing.T) {
	both := set("account", api.AttributeChange{IDs: []string{"1111 2222", "AE-20417"}})
	for name, tc := range map[string]struct {
		hide  string // of document 3, which has the first ID too, as 2 has the second
		apart bool
	}{
		"tried and undone":             {},
		"one is on a hidden document":  {hide: "UPDATE documents SET collection_id = 2 WHERE id = 3", apart: true},
		"one is on a trashed document": {hide: "UPDATE documents SET trashed_at = 1 WHERE id = 3", apart: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			ticking(s)
			run(t, s, "INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, '1111 2222 or AE-20417', 'ai')")
			for i, id := range []string{"1111 2222", "AE-20417"} {
				do(t, s, 9, typedID(id))
				if tc.apart {
					file(t, s, int64(3-i), typedID(id))
				}
				undo(t, s, entry(t, s, 9, "account"))
			}
			if tc.hide != "" {
				run(t, s, tc.hide)
			}
			inReview(t, s, 9, `[{"field":"account","why":"two","accounts":[{"ids":["1111 2222"]},{"ids":["AE-20417"]}]}]`)
			review, err := s.Review(context.Background(), filer, 9)
			if err != nil {
				t.Fatal(err)
			}
			if got := review.Doubts[0].Apart; got != tc.apart {
				t.Errorf("apart = %v, want %v", got, tc.apart)
			}
			_, err = s.Edit(context.Background(), filer, 9, both)
			if tc.apart {
				refused(t, err, "different accounts")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if n := one[int](t, s, "SELECT COUNT(DISTINCT value_id) * 10 + COUNT(*) FROM attribute_ids"); n != 12 {
				t.Errorf("accounts and IDs %d, want 1 and 2", n)
			}
			undo(t, s, entry(t, s, 9, "account"))
			if n := one[int](t, s, "SELECT COUNT(*) FROM attribute_values WHERE name IN ('1111 2222', 'AE-20417')"); n != 0 {
				t.Errorf("%d accounts are left by answers that were all undone", n)
			}
		})
	}
}

func TestUndoingAnAnswerKeepsAnAccountThatSomethingElseNeeds(t *testing.T) {
	ctx := context.Background()
	const id = "1111 2222"
	claude := boss
	claude.ViaClaude = true
	for name, tc := range map[string]struct {
		between func(*testing.T, *Store)
		after   func(*testing.T, *Store) // what still has to work
	}{
		"a name a person gave it": {between: func(t *testing.T, s *Store) {
			run(t, s, "UPDATE attribute_values SET own_name = 'Flat' WHERE name = ?", id)
		}},
		"an ID a person gave it": {between: func(t *testing.T, s *Store) {
			run(t, s, "INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) SELECT attribute_id, '99', id, '99' FROM attribute_values WHERE name = ?", id)
		}},
		"an edit of another document leads back to it": {
			between: func(t *testing.T, s *Store) {
				file(t, s, 3, typedID(id))
				file(t, s, 3, typedID("AE-20417"))
			},
			after: func(t *testing.T, s *Store) {
				undo := func(hid int64) {
					if _, err := s.Undo(ctx, filer, hid); err != nil {
						t.Fatal(err)
					}
				}
				last := entry(t, s, 3, "account")
				undo(last)
				holds(t, s, 3, "account", id)
				undo(one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = 3 AND field = 'account' AND undone_at IS NULL"))
				if n := idsOf(t, s); n != 0 {
					t.Errorf("%d IDs are left once every edit was undone", n)
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := attrStore(t)
			ticking(s)
			do(t, s, 9, typedID(id))
			answer, account := entry(t, s, 9, "account"), accountValue(t, s, id)
			tc.between(t, s)
			undo(t, s, answer)
			if got := accountValue(t, s, id); got != account {
				t.Errorf("the ID is on account %d, was on %d", got, account)
			}
			if tc.after != nil {
				tc.after(t, s)
			}
		})
	}

	t.Run("Claude's undo of the answer", func(t *testing.T) {
		t.Parallel()
		s := attrStore(t)
		ticking(s)
		do(t, s, 9, typedID("AE-20417"))
		do(t, s, 9, typedID(id))
		account := accountValue(t, s, id)
		if _, _, err := s.UndoAsOne(ctx, claude, entry(t, s, 9, "account")); err != nil {
			t.Fatal(err)
		}
		if got := accountValue(t, s, id); got != account {
			t.Errorf("the ID is on account %d, was on %d", got, account)
		}
		undo(t, s, entry(t, s, 9, "account"))
		holds(t, s, 9, "account", id)
	})
}
