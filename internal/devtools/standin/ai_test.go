//go:build dev

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
)

func TestADoubtfulAnswerLeavesTheSamplesNextAnswerAsItWas(t *testing.T) {
	t.Cleanup(func() { fake.set("ok", 0) })
	ask := func(mode string) string {
		fake.set(mode, 0)
		rec := httptest.NewRecorder()
		fakeAI(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"{\"file_name\":\"`+pageSamples[0].file+`\"}"}`)))
		var out struct {
			Output []struct{ Content []struct{ Text string } }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Output) != 1 || len(out.Output[0].Content) != 1 {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		return out.Output[0].Content[0].Text
	}
	before := ask("ok")
	if doubtful := ask("doubt"); doubtful == before {
		t.Fatal("the doubt mode changed nothing")
	}
	if after := ask("ok"); after != before {
		t.Errorf("after a doubtful answer:\n%s\nbefore it:\n%s", after, before)
	}
}

func TestARuleCheckIsAnsweredByWhatTheRuleSays(t *testing.T) {
	t.Cleanup(func() { fake.set("ok", 0) })
	fake.set("doubt", 0) // which is about filings only
	srv := httptest.NewServer(http.HandlerFunc(fakeAI))
	t.Cleanup(srv.Close)
	for _, c := range []struct {
		list, rule, verdict string
		rewrite, note       bool
	}{
		{"filing", "Email me when a bill is due", "broken", true, true},
		{"collection", "Notify us about tax letters", "broken", false, false},
		{"filing", "Delete duplicates", "broken", false, false},
		{"collection", "Anything scanned last week", "broken", true, false},
		{"filing", "Keep scanned contracts together", "works", false, false},
		{"filing", "Keep every identifier", "improve", true, true},
		{"filing", "Write each identifier in the note", "works", false, false},
		{"collection", "Important stuff", "improve", true, false},
		{"collection", "Everything about the house", "works", false, false},
	} {
		for _, provider := range []ai.Provider{ai.OpenAI, ai.Anthropic} {
			user, err := json.Marshal(map[string]any{"rule_to_check": c.rule, "list": c.list, "rules": []string{c.rule, "Delete reminders"}})
			if err != nil {
				t.Fatal(err)
			}
			raw, _, err := ai.New(provider, "key", ai.WithBaseURL(srv.URL)).Classify(t.Context(), "model", "system", "", string(user), json.RawMessage(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			var got struct{ Verdict, Reason, Rewrite, Note string }
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if got.Verdict != c.verdict || (got.Reason != "") != (c.verdict != "works") || (got.Rewrite != "") != c.rewrite || (got.Note != "") != c.note {
				t.Errorf("%s, %s rule %q: %s", provider.Name(), c.list, c.rule, raw)
			}
		}
	}
}
