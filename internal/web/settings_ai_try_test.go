package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/secrets"
)

// tryEnv is a settings area whose provider answers real calls, or refuses them all with refuse.
type tryEnv struct {
	*settingsEnv
	calls  []string
	keys   []string // the key of every request made to the provider
	refuse int
	why    string
}

func newTryEnv(t *testing.T) *tryEnv {
	t.Helper()
	e := &tryEnv{settingsEnv: newSettingsEnv(t)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		key := r.Header.Get("x-api-key") + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		e.keys = append(e.keys, key)
		if r.URL.Path == "/v1/models" {
			// A key says by its name how its listing is answered; the reason echoes it.
			for word, status := range map[string]int{"revoked": http.StatusUnauthorized, "forbidden": http.StatusForbidden, "unpaid": http.StatusPaymentRequired} {
				if strings.Contains(key, word) {
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"error":{"message":"no entry for ` + key + `"}}`))
					return
				}
			}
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

// savedState is all a test of a typed key must leave as it was.
func (e *tryEnv) savedState(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	var out []any
	for _, name := range []string{secrets.AnthropicKey, secrets.OpenAIKey} {
		st, err := e.deps.Secrets.Status(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, st)
	}
	entries, _, err := e.deps.Log.List(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%+v, health %+v, %d restarts, %d log lines", out, e.health.Snapshot(), e.restarts, len(entries))
}

func TestATypedKeyIsTriedInPlaceOfTheSavedOneAndChangesNothing(t *testing.T) {
	e := newTryEnv(t)
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"read":{"provider":"openai","model":"m"},"classify":{"provider":"openai","model":"m"}}`)
	e.health.SetFailed(health.AIOpenAI, health.FaultKey, "the saved key was refused", "")
	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })
	state := e.savedState(t)
	for _, c := range []struct {
		key     string
		refuse  int
		ok      bool
		refused bool
		says    string
	}{
		{key: "typed-good", ok: true, says: "The key works."},
		{key: "typed-revoked", refused: true, says: "OpenAI refused the key; check that all of it was copied. Any saved key is unchanged."},
		{key: "typed-forbidden", refused: true, says: "refused this key access"},
		{key: "typed-unpaid", says: "out of credit"},
		{key: "typed-good", refuse: http.StatusUnauthorized, says: "refused the key"},
		{key: "typed-good", refuse: http.StatusTooManyRequests, says: "try again"},
	} {
		e.keys, e.refuse = nil, c.refuse
		out := e.ok(t, 200, "POST", "/api/settings/ai/test", `{"provider":"openai","key":" `+c.key+` "}`)
		var res api.TestResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatal(err)
		}
		if res.OK != c.ok || res.Refused != c.refused || !strings.Contains(res.Message, c.says) || res.Restarted != nil {
			t.Errorf("%s with %d: %+v", c.key, c.refuse, res)
		}
		if strings.Contains(out, c.key) {
			t.Errorf("the typed key is in the answer: %s", out)
		}
		if len(e.keys) == 0 || slices.ContainsFunc(e.keys, func(k string) bool { return k != c.key }) {
			t.Errorf("%s: the provider was asked with %v", c.key, e.keys)
		}
		if got := e.savedState(t); got != state {
			t.Errorf("%s with %d changed\n%s\nto\n%s", c.key, c.refuse, state, got)
		}
	}
	if saved, err := e.deps.Secrets.Use(context.Background(), secrets.OpenAIKey, secrets.OpenAIHost); err != nil || saved != "sk-two" {
		t.Errorf("the saved key is now %q (%v)", saved, err)
	}
	if strings.Contains(logged.String(), "typed-") {
		t.Errorf("a typed key is logged: %s", logged.String())
	}
}

func TestATestWithABlankOrNullKeyIsNotATestOfTheSavedOne(t *testing.T) {
	e := newTryEnv(t)
	e.keys = nil
	for _, key := range []string{`""`, `"  "`, `null`} {
		e.ok(t, 400, "POST", "/api/settings/ai/test", `{"provider":"openai","key":`+key+`}`)
	}
	e.ok(t, 400, "POST", "/api/settings/ai/test", `{"provider":"nobody","key":"typed-good"}`)
	if len(e.keys) != 0 {
		t.Errorf("the provider was asked with %v", e.keys)
	}
}

func TestRefusedIsSaidExactlyWhereSavingTheKeyIsRefused(t *testing.T) {
	e := newTryEnv(t)
	for key, refused := range map[string]bool{"typed-good": false, "typed-revoked": true, "typed-forbidden": true, "typed-unpaid": false} {
		res := e.post(t, "/api/settings/ai/test", `{"provider":"openai","key":"`+key+`"}`)
		saving := e.do(e.f.Alex, "PUT", "/api/settings/ai", `{"openai_key":"`+key+`"}`).Code
		if res.Refused != refused || (saving == 400) != refused {
			t.Errorf("%s: refused %v, saving answers %d", key, res.Refused, saving)
		}
	}
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"sk-good"}`)
	if err := e.deps.Secrets.Set(context.Background(), secrets.OpenAIKey, secrets.OpenAIHost, "sk-revoked"); err != nil {
		t.Fatal(err)
	}
	if res := e.post(t, "/api/settings/ai/test", `{"provider":"openai"}`); res.OK || !res.Refused {
		t.Errorf("a saved key that is refused: %+v", res)
	}
}
