package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// secondScan adds a scan of Alex's document that waits, with the open question
// 7 about the two.
func (e *docsEnv) secondScan(t *testing.T) int64 {
	t.Helper()
	id := e.addDoc(t, e.Alex, e.AlexCol, "scan.pdf", "application/pdf", strings.Repeat("c", 64))
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'copy', held = 1 WHERE id = ?`, id)
	e.exec(t, `INSERT INTO copy_pairs (id, old_id, new_id, asks_id, state, look, created_at) VALUES (7, ?1, ?2, ?2, 'open', '{}', 1)`, e.AlexDoc, id)
	return id
}

// answerPair answers the pair and gives the status and the body.
func (e *docsEnv) answerPair(user, pair int64, answer string) (int, string) {
	return e.send(user, "POST", fmt.Sprintf("/api/copies/%d/answer", pair), fmt.Sprintf(`{"answer":%q}`, answer))
}

func (e *docsEnv) copyLines(t *testing.T, user int64) []api.ChangeLine {
	t.Helper()
	var out []api.ChangeLine
	for _, entry := range e.latelyAnswer(t, user, "?show=changes").Entries {
		if entry.Line != nil {
			out = append(out, *entry.Line)
		}
	}
	return out
}

func TestACopyQuestionNobodyElseMayAnswerIsAsMissing(t *testing.T) {
	e := newDocsEnv(t)
	id := e.secondScan(t)
	// Sam sees the new scan and not the old one.
	e.exec(t, `UPDATE documents SET collection_id = ? WHERE id = ?`, e.SamCol, id)
	for _, answer := range []string{"new", "none"} {
		code, body := e.answerPair(e.Sam, 7, answer)
		missingCode, missingBody := e.answerPair(e.Sam, missingID, answer)
		if code != http.StatusNotFound || code != missingCode || body != missingBody {
			t.Errorf("%s: %d %s, a missing one %d %s", answer, code, body, missingCode, missingBody)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d papers in Trash", n)
	}
}

func TestAnAnswerToACopyQuestionIsRefusedInWords(t *testing.T) {
	e := newDocsEnv(t)
	e.secondScan(t)
	check := func(answer string, want int, words string) {
		t.Helper()
		if code, body := e.answerPair(e.Alex, 7, answer); code != want || !strings.Contains(body, words) {
			t.Errorf("%s: %d %s", answer, code, body)
		}
	}
	check("neither", http.StatusBadRequest, "answer must be")
	e.exec(t, `UPDATE documents SET status = 'processing' WHERE id = ?`, e.AlexDoc)
	check("new", http.StatusConflict, "Archive is still reading one of them.")
	e.exec(t, `UPDATE copy_pairs SET state = 'gone'`)
	check("old", http.StatusConflict, "This question has gone")
}

func TestAnAnswerIsOneLineInActivityAndItsUndoTakesItBack(t *testing.T) {
	for answer, want := range map[string]string{"new": "Kept the new scan of ", "old": "Kept the old scan of ", "both": "Kept both scans of "} {
		e := newDocsEnv(t)
		id := e.secondScan(t)
		rec := e.call(e.Alex, "POST", "/api/copies/7/answer", strings.NewReader(`{"answer":"`+answer+`"}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", answer, rec.Code, rec.Body)
		}
		out := decodeInto[api.CopyAnswerResponse](t, rec)
		lines := e.copyLines(t, e.Alex)
		if len(lines) != 1 || !strings.HasPrefix(lines[0].What, want+"‘") || lines[0].Undo != fmt.Sprintf("/api/history/%d/undo", out.Entry) || lines[0].See {
			t.Fatalf("%s: lines %+v, entry %d", answer, lines, out.Entry)
		}
		if got := e.activityAnswer(t, e.Alex, "").Changed; len(got) != 1 || got[0].What != lines[0].What {
			t.Errorf("%s: on the desk %+v", answer, got)
		}
		at := "/api/changes/" + lines[0].ID + "/" + lines[0].First
		if code := e.call(e.Alex, "GET", at, nil).Code; code != http.StatusNotFound {
			t.Errorf("%s: a sheet of it answers %d", answer, code)
		}
		if code := e.call(e.Alex, "POST", at+"/undo", strings.NewReader(`{"can":1}`)).Code; code != http.StatusNotFound {
			t.Errorf("%s: taken back as a line it answers %d", answer, code)
		}
		if rec := e.call(e.Alex, "POST", lines[0].Undo, nil); rec.Code != http.StatusOK {
			t.Fatalf("%s: undo %d %s", answer, rec.Code, rec.Body)
		}
		if n := e.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NULL AND id IN (?, ?)`, e.AlexDoc, id); n != 2 {
			t.Errorf("%s: %d of the two papers are out of the Trash", answer, n)
		}
		if after := e.copyLines(t, e.Alex); len(after) != 1 || !after[0].Undone || after[0].Undo != "" {
			t.Errorf("%s: after undo %+v", answer, after)
		}
	}
}

func TestAnAnswerIsNoLineForWhoDoesNotSeeBothScans(t *testing.T) {
	for _, seen := range []string{"the kept scan", "the dropped scan"} {
		e := newDocsEnv(t)
		id := e.secondScan(t)
		if code, body := e.answerPair(e.Alex, 7, "new"); code != http.StatusOK {
			t.Fatalf("%d %s", code, body)
		}
		if seen == "the dropped scan" {
			id = e.AlexDoc
		}
		e.exec(t, `UPDATE documents SET collection_id = ? WHERE id = ?`, e.SamCol, id)
		if lines := e.copyLines(t, e.Sam); len(lines) != 0 {
			t.Errorf("who sees %s alone: %+v", seen, lines)
		}
	}
}

func TestAHeldPaperIsBusyToWhoMayNotAnswer(t *testing.T) {
	e := newDocsEnv(t)
	id := e.secondScan(t)
	e.exec(t, `UPDATE groups SET perms = ? WHERE name = 'Robin group'`, int64(authz.View|authz.Edit))
	queued := e.addDoc(t, e.Alex, e.AlexCol, "queued.pdf", "application/pdf", strings.Repeat("e", 64))
	e.exec(t, `UPDATE documents SET status = 'processing' WHERE id = ?`, queued)
	code, body := e.send(e.Robin, "POST", docPath(id, "/rerun"), `{"what":"classify"}`)
	wantCode, wantBody := e.send(e.Robin, "POST", docPath(queued, "/rerun"), `{"what":"classify"}`)
	if code != http.StatusConflict || code != wantCode || body != wantBody {
		t.Errorf("held %d %s, queued %d %s", code, body, wantCode, wantBody)
	}
}
