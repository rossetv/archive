//go:build dev

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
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

// The requests here take the server's own client: the app's would read the proxy settings
// before the stand-in's wall has set them, and Go reads them once.
func TestAFilingAboutSeveralPeopleIsReadAsSeveralAndCanBeDoubted(t *testing.T) {
	t.Cleanup(func() { fake.set("ok", 0) })
	srv := httptest.NewServer(http.HandlerFunc(fakeAI))
	t.Cleanup(srv.Close)
	for _, mode := range []string{"ok", "doubt"} {
		fake.set(mode, 0)
		several := 0
		for _, s := range pageSamples {
			res, err := classify.Classify(t.Context(), ai.New(ai.OpenAI, "key", ai.WithBaseURL(srv.URL), ai.WithHTTPClient(srv.Client())), "model",
				classify.Input{Filename: s.file, Pages: []classify.Page{{Number: 1, Text: "text"}}})
			if err != nil {
				t.Fatalf("%s: %v", s.name, err)
			}
			if len(res.People) < 2 {
				continue
			}
			several++
			doubted := len(res.Doubts) == 1 && res.Doubts[0].Field == "person" && len(res.Doubts[0].Others) == 1
			if doubted != (mode == "doubt") {
				t.Errorf("%s, mode %s: doubts %+v", s.name, mode, res.Doubts)
			}
		}
		if several != 2 {
			t.Errorf("mode %s: %d papers about several people", mode, several)
		}
	}
}

// A paper about one person or nobody must still be an answer filing accepts.
func TestAMadeUpPaperIsAnAnswerFilingAccepts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(fakeAI))
	t.Cleanup(srv.Close)
	for _, text := range []string{"REF-0001", "REF-0003", "nothing to go by"} {
		if _, err := classify.Classify(t.Context(), ai.New(ai.OpenAI, "key", ai.WithBaseURL(srv.URL), ai.WithHTTPClient(srv.Client())), "model",
			classify.Input{Filename: "x.pdf", Pages: []classify.Page{{Number: 1, Text: text}}}); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
}

// Filing, a fill of one attribute and the trial of the form each send a form of
// their own, to either provider.
func TestAnyFormIsAnsweredFromWhatThePaperPrints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(fakeAI))
	t.Cleanup(srv.Close)
	set := attributes.Ready()
	for i := range set {
		set[i].Enabled = true
	}
	set = append(set, attributes.Attribute{Key: "a20", Name: "Team", Kind: attributes.One, Enabled: true})
	page := classify.Page{Number: 1, Text: "Account number: 1234 5678\nCustomer number: AE-20417\nAmount due: £132.08\nPlease pay by: 4 January 2027\nTeam: Under-12s"}
	for _, provider := range []ai.Provider{ai.OpenAI, ai.Anthropic} {
		c := ai.New(provider, "key", ai.WithBaseURL(srv.URL), ai.WithHTTPClient(srv.Client()))
		for _, only := range []string{"", "a20", "due"} {
			res, err := classify.Classify(t.Context(), c, "model", classify.Input{Filename: "x.pdf", Attributes: set, Only: only, Pages: []classify.Page{page}})
			if err != nil {
				t.Fatalf("%s, %q: %v", provider.Name(), only, err)
			}
			if only != "due" && !slices.Equal(res.Values["a20"].Names, []string{"Under-12s"}) {
				t.Errorf("%s, %q: team %+v", provider.Name(), only, res.Values["a20"])
			}
			if only != "a20" && res.Values["due"].Text != "2027-01-04" {
				t.Errorf("%s, %q: due %+v", provider.Name(), only, res.Values["due"])
			}
			if only != "" {
				continue
			}
			if a := res.Values["amount"]; a.Amount != 132080 || a.Currency != "GBP" {
				t.Errorf("%s: amount %+v", provider.Name(), a)
			}
			if ids := res.Values["account"].IDs; !slices.Equal(ids, []string{"1234 5678", "AE-20417"}) {
				t.Errorf("%s: account %v", provider.Name(), ids)
			}
			if v, ok := res.Values["about"]; ok {
				t.Errorf("%s: an About the paper does not print: %+v", provider.Name(), v)
			}
		}
		if err := classify.Try(t.Context(), c, "model", set); err != nil {
			t.Errorf("%s, the trial: %v", provider.Name(), err)
		}
	}
}

func TestAnAttributesRuleIsJudgedByWhatItSays(t *testing.T) {
	for _, c := range []struct{ holds, rule, verdict string }{
		{"one name", "The team.", "improve"},
		{"one name", "The trip.", "improve"},
		{"one name", "The team or club a document is about", "improve"},
		{"one name", "All the teams and clubs the document names.", "broken"},
		{"several names", "All the teams and clubs the document names.", "works"},
		{"one name", "The club a letter or a fee comes from", "works"},
	} {
		if got := judgeAttribute("Team", c.holds, c.rule); got.Verdict != c.verdict || (got.Rewrite != "") != (c.verdict != "works") {
			t.Errorf("%s, %q: %+v", c.holds, c.rule, got)
		}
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
			raw, _, err := ai.New(provider, "key", ai.WithBaseURL(srv.URL), ai.WithHTTPClient(srv.Client())).Classify(t.Context(), "model", "system", "", string(user), json.RawMessage(`{}`))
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
