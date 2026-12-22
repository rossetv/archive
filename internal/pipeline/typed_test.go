package pipeline

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

const footer = "Acme Energy Limited, registered in Exampleland."

// footedScan is a typed page followed by a picture that carries a typed footer.
func footedScan() []byte {
	draw := "BT /F1 12 Tf 50 700 Td (" + footer + ") Tj ET"
	return bytes.Replace(mixedPDF(billText, footer), []byte(draw), []byte(draw+" q 600 0 0 700 0 0 cm /Im1 Do Q"), 1)
}

func (e *env) pageTwo(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT COALESCE((SELECT text FROM pages WHERE document_id = ? AND page = 2), '')`, id)
}

func TestARefusedReadingKeepsTheTypedTextAndRetryReadsThePage(t *testing.T) {
	e := newEnv(t, 0)
	refuseCalls(e, t, func(call, _ int) bool { return call == 0 })
	id := e.upload(t, "letter.pdf", footedScan())
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.pageTwo(t, id); got != footer {
		t.Errorf("page 2 text %q, want the typed footer", got)
	}
	if got := e.stoppedAs(t, id); got != "0|Page 2 could not be read" {
		t.Errorf("document %q", got)
	}
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 1 {
		t.Errorf("%d pages read on retry, want the refused one", n)
	}
}

func TestABlankReadingKeepsTheTypedText(t *testing.T) {
	e := newEnv(t, 0)
	e.onReading(t, func(w http.ResponseWriter, _, _ int) bool {
		text, _ := json.Marshal(map[string]any{"pages": []any{map[string]any{"page": 1, "text": " "}}})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
			"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}})
		return true
	})
	id := e.upload(t, "letter.pdf", footedScan())
	e.status(t, id, "ready")
	if got := e.pageTwo(t, id); got != footer {
		t.Errorf("page 2 text %q, want the typed footer", got)
	}
}

func TestWithoutAKeyTheTypedTextIsStoredAndTheScanReadOnceOneIsSet(t *testing.T) {
	e := newEnv(t, 0)
	e.set.OnChange = e.p.SettingsChanged
	e.noKey.Store(true)
	id := e.upload(t, "letter.pdf", footedScan())
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	if got := e.pageTwo(t, id); got != footer {
		t.Errorf("page 2 text %q, want the typed footer", got)
	}
	e.noKey.Store(false)
	e.tested(t)
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 1 {
		t.Errorf("%d pages read once the key was set, want the scanned one", n)
	}
}

// answerPages makes the reading model give these texts to every call, one per
// image, a call with fewer images getting the last of them.
func answerPages(e *env, t *testing.T, texts ...string) {
	t.Helper()
	e.onReading(t, func(w http.ResponseWriter, _, images int) bool {
		pages := make([]map[string]any, images)
		for i := range pages {
			pages[i] = map[string]any{"page": i + 1, "text": texts[len(texts)-images+i]}
		}
		text, _ := json.Marshal(map[string]any{"pages": pages})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
			"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}})
		return true
	})
}

func TestASecondBlankReadingStillKeepsTheTypedText(t *testing.T) {
	e := newEnv(t, 0)
	answerPages(e, t, "Words", " ")
	id := e.upload(t, "letter.pdf", footedScan())
	e.status(t, id, "ready")
	e.rerun(t, id, "text")
	e.status(t, id, "ready")
	e.jobsIdle(t)
	if got := e.pageTwo(t, id); got != footer {
		t.Errorf("page 2 text %q, want the typed footer", got)
	}
}
