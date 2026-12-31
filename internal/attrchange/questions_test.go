package attrchange_test

import (
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

const unread = "Page 2 could not be read"

// unreadWaits leaves a document as a kept scan that asks about a page it could
// not read and, beside it, what is doubted.
func (w *world) unreadWaits(doubts string) {
	w.exec(`UPDATE documents SET missed_pages = '[2]' WHERE id = 1`)
	w.waits(1, "retry", unread, doubts, 1)
}

func TestAnAttributeTurnedOffLeavesUnreadPagesAsked(t *testing.T) {
	for name, c := range map[string]struct{ doubts, while string }{
		"beside its question":  {`[{"field":"type","why":"Two types fit."}]`, "needs_look|retry|" + unread + "|0"},
		"beside two questions": {`[{"field":"type","why":"Two types fit."},{"field":"sender","why":"Two names."}]`, "needs_look|retry|" + unread + "|1"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.unreadWaits(c.doubts)
			was, asked := w.rows(state), len(w.review(1).Doubts)
			w.patch("type", on(false))
			w.want(state, c.while)
			if got := w.review(1); got.Cause != "unread_pages" || len(got.Doubts) != asked-1 {
				t.Errorf("while off it asks %+v", got)
			}
			w.patch("type", on(true))
			w.want(state, was)
			if got := w.review(1); len(got.Doubts) != asked {
				t.Errorf("back on it asks %+v", got.Doubts)
			}
			w.want(`SELECT COUNT(*) FROM held_questions`, "0")
		})
	}
	t.Run("beside the sender the old scan waited for", func(t *testing.T) {
		w := newWorld(t)
		w.twoScans()
		w.on("sender")
		w.waits(1, "sender", "No sender is named.", ``, 0)
		w.exec(`UPDATE documents SET held = 1, status = 'needs_look', step = 'copy', missed_pages = '[2]' WHERE id = 2`)
		w.patch("sender", on(false))
		w.keepNew()
		w.patch("sender", on(true))
		w.want(`SELECT status, step, reason, doubt FROM documents WHERE id = 2`, "needs_look|retry|"+unread+"|1")
		if got := w.review(2); got.Cause != "unread_pages" || !slices.ContainsFunc(got.Doubts, func(d api.Doubt) bool { return d.Field == "sender" }) {
			t.Errorf("asks %+v", got)
		}
	})
}

func TestAQuestionBroughtBackDoesNotAskAgainAboutAcceptedPages(t *testing.T) {
	w := newWorld(t)
	w.unreadWaits(`[{"field":"type","why":"Two types fit."},{"field":"sender","why":"Two names."}]`)
	w.patch("type", on(false))
	w.patch("sender", on(false))
	if _, err := w.store.Confirm(ctx, admin, 1); err != nil {
		t.Fatal(err)
	}
	w.patch("type", on(true))
	w.want(state, "needs_look|retry|Two types fit.|1")
	w.patch("sender", on(true))
	w.want(state, "needs_look|retry|Two types fit.|1")
}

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

// Nobody has looked at what the paper waits for.
func TestTurningAnAttributeOffDoesNotFileAPaperHardToRead(t *testing.T) {
	for name, c := range map[string]struct{ reason, off string }{
		"its question's reason": {"Two types fit.", "ready|||0"},
		"no reason of its own":  {"The details may be wrong", "ready|||0"},
		"another reason":        {"Most of the page is illegible", "needs_look|retry|Most of the page is illegible|1"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.waits(1, "retry", c.reason, `[{"field":"type","why":"Two types fit."}]`, 1)
			was := w.rows(state)
			w.patch("type", on(false))
			w.want(state, c.off)
			w.patch("type", on(true))
			w.want(state, was)
			if got := w.review(1); len(got.Doubts) != 1 {
				t.Errorf("back on it asks %+v", got.Doubts)
			}
		})
	}
}
