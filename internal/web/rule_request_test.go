package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
)

func TestARuleRequestIsAnsweredRefusedAndLimited(t *testing.T) {
	e := newSettingsEnv(t)
	var mu sync.Mutex
	var sent []string
	var down bool
	var release chan struct{}
	entered := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"model-a"}]}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, string(body))
		fail, hold := down, release
		mu.Unlock()
		if hold != nil {
			entered <- struct{}{}
			<-hold
		}
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		answer := `{"cannot":"","question":"","answers":[],"attribute":{"do":"add","key":"","name":"Country","kind":"one","rule":"Where it is from."},"instruction":""}`
		_, _ = io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":`+strconv.Quote(answer)+`}]}`)
	}))
	t.Cleanup(srv.Close)
	e.deps.NewAI = func(p ai.Provider, k string) *ai.Client { return ai.New(p, k, ai.WithBaseURL(srv.URL)) }
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	e.putRules(t, 200, newRules("Keep titles short")...)
	ask := func(status int, body string) string {
		t.Helper()
		return e.ok(t, status, "POST", "/api/rule-request", body)
	}

	if body := ask(409, `{"text":"a country"}`); !strings.Contains(body, `"not_ready":true`) {
		t.Errorf("without AI: %s", body)
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-one","read":{"provider":"anthropic","model":"model-a"},"classify":{"provider":"anthropic","model":"model-a"}}`)
	var got api.Suggestion
	if err := json.Unmarshal([]byte(ask(200, `{"text":"a country","asked":[{"question":"Which?","answer":"Where from"}]}`)), &got); err != nil ||
		got.Attribute == nil || got.Attribute.Name != "Country" || got.Failed {
		t.Fatalf("%+v %v", got, err)
	}
	mu.Lock()
	last := sent[len(sent)-1]
	mu.Unlock()
	for _, want := range []string{"a country", "Where from", "Keep titles short", `\"key\":\"origin\"`} {
		if !strings.Contains(last, want) {
			t.Errorf("the AI was not told %q", want)
		}
	}
	long := strings.Repeat("y", maxRuleText+1)
	for _, body := range []string{`{"text":""}`, `{"text":"` + long + `"}`, `{"text":"x","asked":[{"question":"a","answer":"` + long + `"}]}`,
		`{"text":"x","asked":[{"question":"a","answer":"b"},{"question":"a","answer":"b"},{"question":"a","answer":"b"},{"question":"a","answer":"b"}]}`} {
		ask(400, body)
	}

	mu.Lock()
	down = true
	mu.Unlock()
	if body := ask(200, `{"text":"a country"}`); !strings.Contains(body, `"failed":true`) || !strings.Contains(body, `"fault":"unreachable"`) {
		t.Errorf("down: %s", body)
	}

	hold := make(chan struct{})
	mu.Lock()
	down, release = false, hold
	mu.Unlock()
	var wg sync.WaitGroup
	for i := range maxRuleChecks {
		wg.Go(func() { ask(200, fmt.Sprintf(`{"text":"thing %d"}`, i)) })
	}
	for range maxRuleChecks {
		<-entered
	}
	if body := ask(429, `{"text":"one more"}`); !strings.Contains(body, `"busy":true`) {
		t.Errorf("busy: %s", body)
	}
	close(hold)
	wg.Wait()
}
