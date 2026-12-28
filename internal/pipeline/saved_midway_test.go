package pipeline

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/settings"
)

func TestACallRefusedWhileTheSettingsWereSavedIsTriedAgain(t *testing.T) {
	for name, save := range map[string]func(*env, *atomic.Value){
		"a new key": func(_ *env, key *atomic.Value) { key.Store("new-key") },
		"a new model": func(e *env, _ *atomic.Value) {
			choice := settings.AIChoice{Provider: "openai", Model: "other-model"}
			_ = e.set.Put(context.Background(), settings.KeyAI, settings.AI{OCR: choice, Classify: choice})
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 0)
			var key atomic.Value
			key.Store("old-key")
			var refused atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if refused.CompareAndSwap(false, true) {
					save(e, &key)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				e.fake.serve(w, r)
			}))
			t.Cleanup(srv.Close)
			e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
				return ai.New(ai.OpenAI, key.Load().(string), ai.WithBaseURL(srv.URL)), nil
			}
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.until(t, `SELECT state || ' ' || (last_error <> '') FROM jobs WHERE document_id = ? AND kind = 'classify'`, []any{id}, "queued 1")
			e.wake(t)
			e.status(t, id, "ready")
		})
	}
}
