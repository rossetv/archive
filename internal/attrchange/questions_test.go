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

func TestTurningAnAttributeOffDoesNotFileAHeldPaper(t *testing.T) {
	w := newWorld(t)
	w.waits(1, "retry", "Two types fit.", `[{"field":"type","why":"Two types fit."}]`, 1)
	w.exec(`UPDATE documents SET held = 1 WHERE id = 1`)
	const paper = `SELECT held, status, step, reason, doubt, doubts FROM documents WHERE id = 1`
	before := w.rows(paper)
	w.patch("type", on(false))
	w.want(paper, before)
	w.undo(w.last())
	w.want(paper, before)
	w.want(`SELECT COUNT(*) FROM held_questions`, "0")
}
