package web

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestActivityAndHistorySayClaudeTookBackAnAnswerAboutPeople(t *testing.T) {
	e := newDocsEnv(t)
	ctx := context.Background()
	if _, err := e.DB.W.Exec(`UPDATE documents SET status = 'needs_look', step = 'retry', doubt = 1, reason = 'unsure' WHERE id = ?`, e.AlexDoc); err != nil {
		t.Fatal(err)
	}
	if rec := e.json(e.Alex, "PATCH", docPath(e.AlexDoc, ""), api.PatchRequest{People: &[]api.SetRef{}, Confirm: true, Seen: &api.Seen{People: &[]string{}}}); rec.Code != 200 {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body)
	}
	var answer int64
	if err := e.DB.R.QueryRow(`SELECT id FROM history WHERE field = 'person'`).Scan(&answer); err != nil {
		t.Fatal(err)
	}
	claude := claudeFor(e.Alex, e.AlexCol)
	doc, _, err := e.D.Store.UndoAsOne(ctx, claude, answer)
	if err != nil {
		t.Fatal(err)
	}
	said := func(doc api.DocumentResponse) (out []string) {
		for _, h := range doc.History {
			if h.Field == "person" {
				out = append(out, h.What)
			}
		}
		return out
	}
	if got := said(doc); len(got) != 2 || got[0] != "Took back the answer about people" || got[1] != "Said it is about nobody" {
		t.Errorf("history: %q", got)
	}
	rows := e.claudeRows(t, e.Alex)
	if len(rows) != 1 || rows[0].What != "Claude took back the answer about people on ‘"+alexTitle+"’" {
		t.Errorf("activity: %s", whats(rows))
	}
	// Undone for someone else, the taking back reads as the answer again.
	var takenBack int64
	if err := e.DB.R.QueryRow(`SELECT MAX(id) FROM history WHERE field = 'person'`).Scan(&takenBack); err != nil {
		t.Fatal(err)
	}
	if doc, _, err = e.D.Store.UndoAsOne(ctx, claudeFor(e.Robin, e.AlexCol), takenBack); err != nil {
		t.Fatal(err)
	}
	if got := said(doc); len(got) != 3 || got[0] != "Said it is about nobody" {
		t.Errorf("history after putting it back: %q", got)
	}
}
