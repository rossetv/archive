package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/limits"
)

// tryEnv is a settings area whose provider answers real calls, or refuses them all with refuse.
type tryEnv struct {
	*settingsEnv
	calls  []string
	refuse int
	why    string
}

func newTryEnv(t *testing.T) *tryEnv {
	t.Helper()
	e := &tryEnv{settingsEnv: newSettingsEnv(t)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"model-a"}]}`))
			return
		}
		e.calls = append(e.calls, r.URL.Path)
		if e.refuse != 0 {
			w.WriteHeader(e.refuse)
			_, _ = w.Write([]byte(`{"error":{"message":"` + e.why + `"}}`))
			return
		}
		answer := `{"ok":true}`
		if strings.Contains(string(body), "image") {
			answer = `{"pages":[{"page":1,"text":""}]}`
		}
		text, _ := json.Marshal(answer)
		switch r.URL.Path {
		case "/v1/messages":
			_, _ = w.Write([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":` + string(text) + `}]}`))
		case "/v1/responses":
			_, _ = w.Write([]byte(`{"output":[{"content":[{"type":"output_text","text":` + string(text) + `}]}]}`))
		case "/v1/embeddings":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": make([]float32, limits.EmbedDims)}}})
		}
	}))
	t.Cleanup(srv.Close)
	e.deps.NewAI = func(p ai.Provider, k string) *ai.Client { return ai.New(p, k, ai.WithBaseURL(srv.URL)) }
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"anthropic_key":"sk-one","openai_key":"sk-two"}`)
	return e
}

func (e *tryEnv) post(t *testing.T, path, body string) api.TestResult {
	t.Helper()
	var res api.TestResult
	if err := json.Unmarshal([]byte(e.ok(t, 200, "POST", path, body)), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func (e *tryEnv) fault(part string) (health.Status, bool) {
	for _, st := range e.health.Snapshot() {
		if st.Part == part {
			return st, true
		}
	}
	return health.Status{}, false
}

func TestTryingAModelMakesOneRealCallForItsStep(t *testing.T) {
	e := newTryEnv(t)
	for _, c := range []struct{ step, provider, path string }{
		{"read", "anthropic", "/v1/messages"},
		{"read", "openai", "/v1/responses"},
		{"classify", "openai", "/v1/responses"},
		{"embed", "openai", "/v1/embeddings"},
	} {
		e.calls = nil
		res := e.post(t, "/api/settings/ai/try", `{"step":"`+c.step+`","provider":"`+c.provider+`","model":"m"}`)
		if !res.OK || len(e.calls) != 1 || e.calls[0] != c.path {
			t.Errorf("%s with %s: %+v, calls %v", c.step, c.provider, res, e.calls)
		}
	}
	e.ok(t, 400, "POST", "/api/settings/ai/try", `{"step":"file","provider":"openai","model":"m"}`)
	e.ok(t, 400, "POST", "/api/settings/ai/try", `{"step":"read","provider":"openai","model":" "}`)
}

func TestARefusedTryShowsTheReasonAndOnlyAKeyProblemMarksTheProvider(t *testing.T) {
	e := newTryEnv(t)
	const body = `{"step":"classify","provider":"openai","model":"m"}`
	e.refuse, e.why = http.StatusBadRequest, "no such model"
	if res := e.post(t, "/api/settings/ai/try", body); res.OK || !strings.Contains(res.Message, "no such model") {
		t.Errorf("bad model: %+v", res)
	}
	if st, ok := e.fault(health.AIOpenAI); ok && !st.OK {
		t.Errorf("a wrong model marked the provider broken: %+v", st)
	}
	e.refuse = http.StatusForbidden
	e.post(t, "/api/settings/ai/try", body)
	if st, ok := e.fault(health.AIOpenAI); ok && !st.OK {
		t.Errorf("one model refused to the key marked the provider broken: %+v", st)
	}
	e.refuse = http.StatusUnauthorized
	e.post(t, "/api/settings/ai/try", body)
	st, _ := e.fault(health.AIOpenAI)
	if st.OK || !strings.Contains(st.Message, "replace it") || !strings.HasPrefix(st.Detail, st.Message) {
		t.Errorf("a refused key: the banner and the AI page must say one sentence: %+v", st)
	}
}

func TestTestAndTryStartTheStoppedDocumentsOnlyOnceTheProviderTakesARequest(t *testing.T) {
	e := newTryEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":{"provider":"anthropic","model":"m"},"classify":{"provider":"anthropic","model":"m"}}`)
	const try, test = `{"step":"classify","provider":"anthropic","model":"m"}`, `{"provider":"anthropic"}`
	billing := func(when string, want bool, restarts int) {
		t.Helper()
		if st, _ := e.fault(health.AIAnthropic); (st.Fault == health.FaultBilling) != want || e.restarts != restarts {
			t.Errorf("%s: health %+v, %d restarts", when, st, e.restarts)
		}
	}
	e.restarts = 0
	e.refuse, e.why = http.StatusBadRequest, "Your credit balance is too low"
	e.post(t, "/api/settings/ai/try", try)
	billing("after a call refused for credit", true, 0)
	if res := e.post(t, "/api/settings/ai/test", test); res.OK || !strings.Contains(res.Message, "out of credit") {
		t.Errorf("key test while out of credit: %+v", res)
	}
	billing("after a key test with no credit", true, 0)
	e.refuse = 0
	if res := e.post(t, "/api/settings/ai/test", test); !res.OK {
		t.Errorf("key test once topped up: %+v", res)
	}
	billing("after a key test with credit", false, 1)
	e.post(t, "/api/settings/ai/try", try)
	billing("after a try that worked", false, 2)
}

func TestANewKeyForgetsTheOldKeysFailure(t *testing.T) {
	e := newTryEnv(t)
	e.health.Set(health.AIOpenAI, false, "OpenAI key was refused")
	out := e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-three"}`)
	if strings.Contains(out, "refused") {
		t.Errorf("the replaced key's failure is still shown: %s", out)
	}
}

func TestATestMakesOnePaidCallTheCheapestTheProviderIsUsedFor(t *testing.T) {
	e := newTryEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":{"provider":"openai","model":"m"},"classify":{"provider":"openai","model":"m"},"embed":{"provider":"openai","model":"m"}}`)
	for range 2 {
		e.calls = nil
		if res := e.post(t, "/api/settings/ai/test", `{"provider":"openai"}`); !res.OK || len(e.calls) != 1 || e.calls[0] != "/v1/embeddings" {
			t.Errorf("openai: %+v, calls %v", res, e.calls)
		}
	}
	e.calls = nil
	if res := e.post(t, "/api/settings/ai/test", `{"provider":"anthropic"}`); !res.OK || len(e.calls) != 0 {
		t.Errorf("a provider no step uses: %+v, calls %v", res, e.calls)
	}
}

func TestOnlyATryOfTheSavedChoiceStartsStoppedDocuments(t *testing.T) {
	e := newTryEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":{"provider":"openai","model":"m"},"classify":{"provider":"openai","model":"m"}}`)
	e.restarts = 0
	for _, body := range []string{
		`{"step":"classify","provider":"openai","model":"other"}`,
		`{"step":"classify","provider":"anthropic","model":"m"}`,
		`{"step":"embed","provider":"openai","model":"m"}`,
	} {
		if res := e.post(t, "/api/settings/ai/try", body); !res.OK || e.restarts != 0 {
			t.Errorf("%s: %+v, %d restarts", body, res, e.restarts)
		}
	}
	e.post(t, "/api/settings/ai/try", `{"step":"classify","provider":"openai","model":"m"}`)
	if e.restarts != 1 {
		t.Errorf("the saved choice restarted %d times", e.restarts)
	}
}

func TestSomeoneAskingABusyProviderIsToldToAskAgain(t *testing.T) {
	e := newTryEnv(t)
	e.refuse = http.StatusTooManyRequests
	res := e.post(t, "/api/settings/ai/try", `{"step":"classify","provider":"openai","model":"m"}`)
	if res.OK || strings.Contains(res.Message, "by itself") || !strings.Contains(res.Message, "try again") {
		t.Errorf("%+v", res)
	}
}

func TestATestClearsOnlyTheModelRefusalItsCallDisproves(t *testing.T) {
	e := newTryEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":{"provider":"openai","model":"m"},"classify":{"provider":"openai","model":"m"},"embed":{"provider":"openai","model":"other"}}`)
	e.health.SetFailed(health.AIOpenAI, health.FaultModel, "refused", "")
	e.calls = nil
	if res := e.post(t, "/api/settings/ai/test", `{"provider":"openai"}`); !res.OK || len(e.calls) != 1 {
		t.Fatalf("%+v, calls %v", res, e.calls)
	}
	if st, _ := e.fault(health.AIOpenAI); st.Fault != health.FaultModel {
		t.Errorf("an embedding cleared a model's refusal: %+v", st)
	}
}

func TestABusyProviderIsOnlySaidToBeTriedAgainWhenSomethingWaits(t *testing.T) {
	e := newTryEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":{"provider":"openai","model":"m"},"classify":{"provider":"openai","model":"m"}}`)
	e.refuse = http.StatusTooManyRequests
	test := func() health.Status {
		t.Helper()
		e.post(t, "/api/settings/ai/test", `{"provider":"openai"}`)
		st, _ := e.fault(health.AIOpenAI)
		return st
	}
	if st := test(); strings.Contains(st.Message+st.Detail, "by itself") {
		t.Errorf("nothing waits: %+v", st)
	}
	if _, err := e.f.DB.W.Exec(`UPDATE documents SET ai_blocked = 1, reason = 'AI provider unavailable, will retry' WHERE id = ?`, e.f.AlexDoc); err != nil {
		t.Fatal(err)
	}
	if st := test(); !strings.Contains(st.Message, "by itself") {
		t.Errorf("a document waits: %+v", st)
	}
}

func TestASuccessfulTestOrTryEndsARunOfRefusals(t *testing.T) {
	e := newTryEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":{"provider":"openai","model":"m"},"classify":{"provider":"openai","model":"m"},"embed":{"provider":"openai","model":"other"}}`)
	for name, post := range map[string][2]string{
		"test":                 {"/api/settings/ai/test", `{"provider":"openai"}`},
		"try of another model": {"/api/settings/ai/try", `{"step":"classify","provider":"openai","model":"x"}`},
	} {
		// The banner already blames a model, which neither call may clear.
		e.health.SetFailed(health.AIOpenAI, health.FaultModel, "refused", "")
		e.health.Refused(health.AIOpenAI, 1)
		e.health.Refused(health.AIOpenAI, 2)
		e.post(t, post[0], post[1])
		if n := e.health.Refused(health.AIOpenAI, 3); n != 1 {
			t.Errorf("%s: %d refused in a row", name, n)
		}
		e.health.Proved(health.AIOpenAI)
	}
}
