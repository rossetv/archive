package attrchange_test

import "testing"

// A document waiting on its sender keeps one reason, which may be another
// question's.
func TestASenderBroughtBackIsNotAskedWithAnotherQuestionsReason(t *testing.T) {
	w := newWorld(t)
	w.on("account")
	w.waits(1, "sender", "Two numbers are printed on it.",
		`[{"field":"account","why":"Two numbers are printed on it.","accounts":[{"value":0,"ids":["1234 5678"]}]}]`, 0)
	w.patch("sender", on(false))
	w.patch("sender", on(true))
	got := w.review(1)
	if len(got.Doubts) != 2 || got.Doubts[0].Field != "sender" || got.Doubts[0].Why != "" {
		t.Errorf("asks %+v, want the sender first, with no reason", got.Doubts)
	}
}
