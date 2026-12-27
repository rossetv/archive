//go:build dev

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"hash/fnv"
	"io"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/devtools/redoai"
	"github.com/rossetv/archive/internal/limits"
)

var refRe = regexp.MustCompile(`REF-(\d{4})`)

type aiState struct {
	mu      sync.Mutex
	mode    string
	delay   time.Duration
	changed chan struct{} // closed on every change, releasing waiting requests
}

var fake = &aiState{mode: "ok", changed: make(chan struct{})}

func (s *aiState) set(mode string, delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode, s.delay = mode, delay
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *aiState) get() (string, time.Duration, chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode, s.delay, s.changed
}

// wait holds a request as the mode says and returns the mode to answer in.
func (s *aiState) wait(ctx context.Context, slowable bool) (string, bool) {
	mode, delay, changed := s.get()
	var after <-chan time.Time
	switch {
	case mode == "hang":
	case slowable && delay > 0:
		after = time.After(delay)
	default:
		return mode, true
	}
	select {
	case <-after:
		return mode, true
	case <-changed:
		mode, _, _ = s.get()
		return mode, mode != "hang"
	case <-ctx.Done():
		return mode, false
	}
}

// images collects the base64 page pictures of a request, in order.
func images(v any, out *[]string) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			images(e, out)
		}
	case map[string]any:
		if u, ok := x["image_url"].(string); ok {
			_, d, _ := strings.Cut(u, "base64,")
			*out = append(*out, d)
			return
		}
		if d, ok := x["data"].(string); ok && x["media_type"] == "image/jpeg" {
			*out = append(*out, d)
			return
		}
		for _, k := range []string{"content", "source"} {
			images(x[k], out)
		}
	}
}

func fakeAI(w http.ResponseWriter, r *http.Request) {
	// The batch routes read their own bodies, one of which is a form upload.
	var raw []byte
	if !half.Serves(r.URL.Path) {
		raw, _ = io.ReadAll(r.Body)
	}
	var body struct {
		Input json.RawMessage `json:"input"`
	}
	_ = json.Unmarshal(raw, &body)
	anthropic := r.Header.Get("x-api-key") != ""
	mode, ok := fake.wait(r.Context(), r.URL.Path == "/v1/responses" || r.URL.Path == "/v1/messages")
	if !ok {
		panic(http.ErrAbortHandler)
	}
	key := r.Header.Get("x-api-key") + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if strings.Contains(key, "bad") {
		mode = "badkey"
	}
	log.Printf("fake ai %s %s", mode, r.URL.Path)
	refuse := func(code int, msg string) { refuseAI(w, code, msg) }
	switch mode {
	case "error500":
		refuse(500, "stand-in: the provider is broken")
		return
	case "error400":
		refuse(400, "stand-in: this request is refused on purpose")
		return
	case "badkey":
		refuse(401, "stand-in: bad key")
		return
	}
	if half.Serves(r.URL.Path) {
		half.ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/v1/models":
		list := openAIModels
		if anthropic {
			list = anthropicModels
		}
		data := []map[string]string{}
		for _, id := range list {
			m := map[string]string{"id": id[0]}
			if id[1] != "" {
				m["display_name"] = id[1]
			}
			data = append(data, m)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		return
	case "/v1/embeddings":
		var in []string
		_ = json.Unmarshal(body.Input, &in)
		data := []map[string]any{}
		for i := range in {
			v := make([]float32, limits.EmbedDims)
			v[i%limits.EmbedDims] = 1
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": 1}})
		return
	}
	reply(w, anthropic, mode, raw)
}

func refuseAI(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": msg}})
}

// half fakes the half-price route; each of its items is answered as a single call is.
var half = redoai.New(func(path string, raw []byte) (int, []byte) {
	mode, _, _ := fake.get()
	rec := httptest.NewRecorder()
	reply(rec, path == "/v1/messages", mode, raw)
	return rec.Code, rec.Body.Bytes()
})

// reply answers one structured request.
func reply(w http.ResponseWriter, anthropic bool, mode string, raw []byte) {
	var body struct {
		Input    json.RawMessage `json:"input"`
		Messages json.RawMessage `json:"messages"`
	}
	_ = json.Unmarshal(raw, &body)
	content := body.Input
	if anthropic {
		content = body.Messages
	}
	var parsed any
	_ = json.Unmarshal(content, &parsed)
	var pics []string
	images(parsed, &pics)
	var answer any
	a, ours := redoai.Answer(raw)
	if ours {
		answer = a
	} else if check, ok := checkRule(content); ok {
		answer = check
	} else if len(pics) > 0 {
		pages := []map[string]any{}
		for i, p := range pics {
			jpg, _ := base64.StdEncoding.DecodeString(p)
			n, total, page, marked := readMark(jpg)
			if !marked { // someone's own picture: a made-up paper chosen by its bytes
				h := fnv.New32()
				_, _ = h.Write(jpg)
				n, total, page = 9100+int(h.Sum32()%800), 1, 1
			}
			pages = append(pages, map[string]any{"page": i + 1, "text": makePaper(n, max(total, 1)).text(max(page, 1))})
		}
		answer = map[string]any{"pages": pages}
	} else {
		if i := slices.IndexFunc(pageSamples, func(s pageSample) bool { return bytes.Contains(content, []byte(`\"file_name\":\"`+s.file+`\"`)) }); i >= 0 {
			answer = maps.Clone(pageSamples[i].filing)
		} else if i := slices.IndexFunc(householdPapers, func(k kept) bool { return bytes.Contains(content, []byte(`\"file_name\":\"`+k.file+`\"`)) }); i >= 0 {
			answer = maps.Clone(householdPapers[i].answer)
		} else if i := slices.IndexFunc(americanPapers, func(a american) bool { return bytes.Contains(content, []byte(`\"file_name\":\"`+a.file+`\"`)) }); i >= 0 {
			answer = americanPapers[i].filing()
		} else if m := refRe.FindSubmatch(bytes.TrimSpace(content)); m != nil {
			n, _ := strconv.Atoi(string(m[1]))
			if n >= 100 && n < 9000 && n%19 == 0 {
				refuseAI(w, 400, "stand-in: this document is refused on purpose")
				return
			}
			answer = makePaper(n, 1).filing()
		} else {
			answer = paper{Title: "Uploaded letter", Sender: "Unknown sender", Kind: "Letter", Tags: []string{}}.filing()
		}
	}
	if f, ok := answer.(map[string]any); ok && len(pics) == 0 {
		fillForm(f, formOf(raw), printedLines(content))
	}
	if f, ok := answer.(map[string]any); ok && mode == "doubt" && len(pics) == 0 && !ours {
		field, why, others := "sender", "Someone else may have sent it", []any{}
		// Several people named: the doubt is about them, so that Review can offer each.
		if people, _ := f["people"].([]string); len(people) > 1 {
			field, why = "person", "It may be about someone else"
			others = append(others, map[string]any{"value": "Tamsin Verrin", "printed": ""})
		}
		f["confidence"], f["reason"] = "low", why
		f["doubts"] = []map[string]any{{"field": field, "why": why, "printed": "", "others": others}}
	}
	text, _ := json.Marshal(answer)
	// Roughly a token to a few bytes, so that costs worked out from real use come near the estimates.
	usage := map[string]int{"input_tokens": len(raw) / 5, "output_tokens": len(text) / 4}
	if anthropic {
		_ = json.NewEncoder(w).Encode(map[string]any{"stop_reason": "end_turn", "usage": usage, "content": []any{map[string]any{"type": "text", "text": string(text)}}})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "usage": usage, "output": []any{map[string]any{
		"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}})
}

type ruleVerdict struct {
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
	Rewrite string `json:"rewrite"`
	Note    string `json:"note"`
	// AboutAnother says the verdict rests on another rule of the list.
	AboutAnother bool `json:"about_another"`
}

var (
	remindRe    = regexp.MustCompile(`(?i)remind|e-?mail me|notify`)
	deleteRe    = regexp.MustCompile(`(?i)delete|duplicate`)
	addedRe     = regexp.MustCompile(`(?i)scanned|last week`)
	importantRe = regexp.MustCompile(`(?i)important|stuff`)
)

// checkRule answers a request to judge a rule, by the words the rule holds.
func checkRule(content []byte) (ruleVerdict, bool) {
	var turns []struct{ Content []struct{ Text string } }
	_ = json.Unmarshal(content, &turns)
	var q struct {
		Rule  *string  `json:"rule_to_check"`
		List  string   `json:"list"`
		Rules []string `json:"rules"`
		Name  string   `json:"name"`
		Holds string   `json:"what_goes_in_it"`
	}
	for _, turn := range turns {
		for _, part := range turn.Content {
			if json.Unmarshal([]byte(part.Text), &q) == nil && q.Rule != nil {
				if q.List == "attribute" {
					return judgeAttribute(q.Name, q.Holds, *q.Rule), true
				}
				other := slices.IndexFunc(q.Rules, func(r string) bool { return capitals(r, "never use capitals") })
				if capitals(*q.Rule, "in capitals") && other >= 0 {
					return ruleVerdict{Verdict: "improve", Reason: "Another rule says the opposite: “" + q.Rules[other] + "”", AboutAnother: true}, true
				}
				return judgeRule(*q.Rule, q.List == "collection"), true
			}
		}
	}
	return ruleVerdict{}, false
}

var allOfRe = regexp.MustCompile(`(?i)\ball (of )?the\b`)

// vagueRules are the attribute rules that "Could be better", by why and what for.
var vagueRules = map[string][2]string{
	"the team.": {"It doesn’t say which team, so the AI may also pick a company’s support team or a football club in the news.",
		"The sports team or school club the document is about, such as Under-12s or Chess club. Leave it empty for anything else."},
	"the trip.": {"It doesn’t say what counts as a trip, so the AI may also pick a bus fare or a drive to work.",
		"The holiday or journey the document is for, such as Lisbon in May or Ski week. Leave it empty for anything else."},
}

// judgeAttribute answers a request to judge the rule of an attribute that holds
// what holds says.
func judgeAttribute(name, holds, rule string) ruleVerdict {
	low := strings.ToLower(strings.TrimSpace(rule))
	if low == "the team or club a document is about" {
		low = "the team."
	}
	if v, ok := vagueRules[low]; ok {
		return ruleVerdict{Verdict: "improve", Reason: v[0], Rewrite: v[1]}
	}
	if strings.HasPrefix(holds, "one name") && allOfRe.MatchString(rule) {
		return ruleVerdict{Verdict: "broken",
			Reason:  "It asks for several names, but this attribute holds one name from a list. Ask for the main one. To hold several, make a new attribute for them.",
			Rewrite: "The one " + strings.ToLower(name) + " the document is mainly about. Leave it empty for anything else."}
	}
	return ruleVerdict{Verdict: "works"}
}

// capitals reports whether rule says words: two rules of a list, one asking for
// capitals and one forbidding them, collide.
func capitals(rule, words string) bool { return strings.Contains(strings.ToLower(rule), words) }

func judgeRule(rule string, collection bool) ruleVerdict {
	low := strings.ToLower(rule)
	switch {
	case remindRe.MatchString(rule):
		v := ruleVerdict{Verdict: "broken", Reason: "Archive can’t send reminders. A rule can only fill in a document’s details: its title, date, sender, type, people, tags and note."}
		if !collection {
			v.Rewrite = "Bills: When a bill shows a due date, write it in the note, such as “Due 14 March 2026”."
			v.Note = "You could then search for “due”."
		}
		return v
	case deleteRe.MatchString(rule):
		return ruleVerdict{Verdict: "broken", Reason: "Archive can’t delete or compare documents while it files one. Each document is read on its own."}
	case collection && addedRe.MatchString(rule):
		return ruleVerdict{Verdict: "broken", Reason: "The AI doesn’t see when a document was added, only what is printed on it.", Rewrite: "Documents dated in the last seven days"}
	case strings.Contains(low, "identifier") && !strings.Contains(low, "note"):
		return ruleVerdict{Verdict: "improve", Reason: "It doesn’t say where identifiers go, so they may end up in titles, which rule 5 asks to keep free of numbers.",
			Rewrite: "Identifiers: Put the main identifiers in the note, never in the title or tags, each with a label, such as “Reg 12-D-3456, Policy 998877”. Copy them exactly as printed.",
			Note:    "Notes are searchable, so you will find a document by any of them."}
	case importantRe.MatchString(rule):
		return ruleVerdict{Verdict: "improve", Reason: "“Important” means something different for every document, so the AI has to guess. Say which papers you mean.",
			Rewrite: "Passports, birth and marriage certificates, wills, and property deeds"}
	}
	return ruleVerdict{Verdict: "works"}
}

var openAIModels = [][2]string{{"gpt-5.5"}, {"gpt-5.5-pro"}, {"gpt-5"}, {"gpt-5-mini"}, {"gpt-4.1"}, {"gpt-4o-mini"}, {"o4-mini"},
	{"text-embedding-3-small"}, {"text-embedding-3-large"}, {"text-embedding-ada-002"}, {"whisper-1"}, {"dall-e-3"}}

var anthropicModels = [][2]string{{"claude-opus-4-8", "Claude Opus 4.8"}, {"claude-sonnet-5", "Claude Sonnet 5"},
	{"claude-sonnet-4-6", "Claude Sonnet 4.6"}, {"claude-haiku-4-5-20251001", "Claude Haiku 4.5"}}
