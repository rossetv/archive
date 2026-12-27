package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type reply struct {
	status int
	body   string
}

// fakeAPI answers by "METHOD path", or "METHOD path?query" for one page of a
// list, and keeps what it was sent.
type fakeAPI struct {
	mu     sync.Mutex
	routes map[string]reply
	calls  []string
	sent   map[string][]byte
	types  map[string]string
}

func fake(t *testing.T, p Provider, routes map[string]reply) (*Client, *fakeAPI) {
	t.Helper()
	f := &fakeAPI{routes: routes, sent: map[string][]byte{}, types: map[string]string{}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		f.mu.Lock()
		f.calls = append(f.calls, key)
		f.sent[key], f.types[key] = b, r.Header.Get("Content-Type")
		a, ok := f.routes[key+"?"+r.URL.RawQuery]
		if !ok {
			a, ok = f.routes[key]
		}
		f.mu.Unlock()
		if !ok {
			a = reply{404, `{"error":{"message":"not here"}}`}
		}
		if a.status == 0 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(a.status)
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(s.Close)
	return New(p, fakeKey, WithBaseURL(s.URL)), f
}

func ok(body string) reply { return reply{200, body} }

func (f *fakeAPI) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

var theItems = []Item{
	{ID: "tok-1", Ask: Ask{System: "sys", Rules: "rules", User: "one", Schema: json.RawMessage(`{"type":"object"}`)}},
	{ID: "tok-2", Ask: Ask{User: "two", Schema: json.RawMessage(`{}`)}},
}

func jsonl(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func answers(t *testing.T, c *Client, s Sent) map[string]Answer {
	t.Helper()
	got := map[string]Answer{}
	if err := c.BatchAnswers(context.Background(), s, func(a Answer) error { got[a.ID] = a; return nil }); err != nil {
		t.Fatal(err)
	}
	return got
}

func asError(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("not an *Error: %v", err)
	}
	return e
}

// checkOutcomes holds for both providers' batches of an answered, a refused
// model, a refused request, a cancelled and an expired item.
func checkOutcomes(t *testing.T, got map[string]Answer, usage Usage) {
	t.Helper()
	if a := got["tok-1"]; a.Err != nil || string(a.Raw) != `{"k":1}` || !a.Sent || a.Usage != usage {
		t.Errorf("answered: %+v", a)
	}
	if e := asError(t, got["tok-model"].Err); !e.NoModel || e.Kind != Permanent || got["tok-model"].Sent {
		t.Errorf("refused model: %#v", e)
	}
	if e := asError(t, got["tok-bad"].Err); e.NoModel || !e.BadRequest || e.Kind != Permanent {
		t.Errorf("refused request: %#v", e)
	}
	for _, id := range []string{"tok-cancelled", "tok-expired"} {
		if a := got[id]; a.Sent || KindOf(a.Err) != Temporary || a.Err == nil {
			t.Errorf("%s: %+v", id, a)
		}
	}
}

func TestOpenAIBatchIsSentAndRead(t *testing.T) {
	line := func(id string, status int, body string) string {
		return `{"custom_id":"` + id + `","response":{"status_code":` + map[int]string{200: "200", 400: "400"}[status] + `,"body":` + body + `},"error":null}`
	}
	good := `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"k\":1}"}]}],"usage":{"input_tokens":100,"output_tokens":6,"input_tokens_details":{"cached_tokens":30,"cache_write_tokens":20}}}`
	c, f := fake(t, OpenAI, map[string]reply{
		"POST /v1/files":     ok(`{"id":"file-in"}`),
		"POST /v1/batches":   ok(`{"id":"batch-1","status":"validating"}`),
		"GET /v1/batches/b0": ok(`{"id":"b0","status":"in_progress"}`),
		"GET /v1/batches/batch-1": ok(`{"id":"batch-1","status":"completed","input_file_id":"file-in",
			"output_file_id":"file-out","error_file_id":"file-err","metadata":{"token":"tok","model":"gpt-6-luna","limit":"32000"}}`),
		"GET /v1/files/file-out/content": ok(jsonl(line("tok-1", 200, good))),
		"GET /v1/files/file-err/content": ok(jsonl(
			line("tok-model", 400, `{"error":{"code":"model_not_found","message":"no"}}`),
			line("tok-bad", 400, `{"error":{"param":"input","message":"unreadable"}}`),
			`{"custom_id":"tok-cancelled","response":null,"error":{"code":"batch_cancelled"}}`,
			`{"custom_id":"tok-expired","response":null,"error":{"code":"batch_expired"}}`,
		)),
	})
	s, err := c.SendBatch(context.Background(), "gpt-6-luna", "tok", theItems)
	if err != nil || s.ID != "batch-1" || !slices.Equal(s.Files, []string{"file-in"}) {
		t.Fatalf("%+v, %v", s, err)
	}

	upload := string(f.sent["POST /v1/files"])
	for _, want := range []string{`name="purpose"` + "\r\n\r\nbatch", `name="expires_after[anchor]"` + "\r\n\r\ncreated_at",
		`name="expires_after[seconds]"` + "\r\n\r\n259200", `filename="tok.jsonl"`} {
		if !strings.Contains(upload, want) {
			t.Errorf("upload without %q", want)
		}
	}
	var lines []map[string]any
	for _, l := range strings.Split(upload, "\n") {
		if strings.HasPrefix(l, `{"`) {
			var v map[string]any
			if err := json.Unmarshal([]byte(l), &v); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, v)
		}
	}
	if len(lines) != 2 || lines[0]["custom_id"] != "tok-1" || lines[0]["url"] != "/v1/responses" || lines[0]["method"] != "POST" {
		t.Fatalf("lines %v", lines)
	}
	for _, l := range lines {
		body := l["body"].(map[string]any)
		cache, _ := body["prompt_cache_options"].(map[string]any)
		if body["store"] != false || cache["mode"] != "explicit" || body["model"] != "gpt-6-luna" {
			t.Errorf("body %v", body)
		}
	}
	if strings.Contains(upload, "prompt_cache_breakpoint") {
		t.Error("a breakpoint would have a cache write billed")
	}
	var made map[string]any
	_ = json.Unmarshal(f.sent["POST /v1/batches"], &made)
	expires, _ := made["output_expires_after"].(map[string]any)
	if made["input_file_id"] != "file-in" || made["endpoint"] != "/v1/responses" || made["completion_window"] != "24h" ||
		made["metadata"].(map[string]any)["token"] != "tok" || expires["seconds"] != 259200.0 || expires["anchor"] != "created_at" {
		t.Errorf("batch %v", made)
	}

	if l, err := c.LookBatch(context.Background(), Sent{ID: "b0"}); err != nil || l.Ended {
		t.Errorf("still going: %+v, %v", l, err)
	}
	if err := c.BatchAnswers(context.Background(), Sent{ID: "b0"}, nil); err == nil || KindOf(err) != Temporary {
		t.Errorf("answers of a batch still going: %v", err)
	}
	l, err := c.LookBatch(context.Background(), s)
	if err != nil || !l.Ended || l.TooMany || l.Failed != nil || !slices.Equal(l.Sent.Files, []string{"file-in", "file-out", "file-err"}) {
		t.Fatalf("%+v, %v", l, err)
	}
	checkOutcomes(t, answers(t, c, l.Sent), Usage{100, 6, 30, 20})
}

func TestAnthropicBatchIsSentAndRead(t *testing.T) {
	result := func(id, result string) string { return `{"custom_id":"` + id + `","result":` + result + `}` }
	errored := func(kind string) string {
		return `{"type":"errored","error":{"type":"error","error":{"type":"` + kind + `","message":"no"}}}`
	}
	c, f := fake(t, Anthropic, map[string]reply{
		"POST /v1/messages/batches":    ok(`{"id":"msgbatch_1","processing_status":"in_progress"}`),
		"GET /v1/messages/batches/m0":  ok(`{"id":"m0","processing_status":"canceling"}`),
		"GET /v1/messages/batches/msg": ok(`{"id":"msg","processing_status":"ended"}`),
		"GET /v1/messages/batches/msg/results": ok(jsonl(
			result("tok-expired", `{"type":"expired"}`),
			result("tok-1", `{"type":"succeeded","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"{\"k\":1}"}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":7,"cache_creation_input_tokens":3}}}`),
			result("tok-model", errored("not_found_error")),
			result("tok-bad", errored("invalid_request_error")),
			result("tok-cancelled", `{"type":"canceled"}`),
		)),
	})
	s, err := c.SendBatch(context.Background(), "claude-haiku-4-5", "tok", theItems)
	if err != nil || s.ID != "msgbatch_1" {
		t.Fatalf("%+v, %v", s, err)
	}
	var req struct {
		Requests []struct {
			ID     string         `json:"custom_id"`
			Params map[string]any `json:"params"`
		} `json:"requests"`
	}
	_ = json.Unmarshal(f.sent["POST /v1/messages/batches"], &req)
	if len(req.Requests) != 2 || req.Requests[0].ID != "tok-1" || req.Requests[0].Params["model"] != "claude-haiku-4-5" {
		t.Fatalf("requests %+v", req.Requests)
	}
	sys := req.Requests[0].Params["system"].([]any)
	if len(sys) != 2 || sys[1].(map[string]any)["cache_control"] == nil {
		t.Errorf("rules not cached: %v", sys)
	}
	if l, err := c.LookBatch(context.Background(), Sent{ID: "m0"}); err != nil || l.Ended {
		t.Errorf("still going: %+v, %v", l, err)
	}
	if l, err := c.LookBatch(context.Background(), Sent{ID: "msg"}); err != nil || !l.Ended {
		t.Errorf("%+v, %v", l, err)
	}
	checkOutcomes(t, answers(t, c, Sent{ID: "msg"}), Usage{20, 5, 7, 3})
}

func TestOnlyAKnownModelIsToldNotToCache(t *testing.T) {
	c, f := fake(t, OpenAI, map[string]reply{"POST /v1/files": ok(`{"id":"f"}`), "POST /v1/batches": ok(`{"id":"b"}`)})
	if _, err := c.SendBatch(context.Background(), "gpt-of-tomorrow", "tok", theItems); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(f.sent["POST /v1/files"]), "prompt_cache_options") {
		t.Error("an unknown model may refuse the field")
	}
}

func TestItemsThatCouldNotBeToldApartAreNotSent(t *testing.T) {
	c, f := fake(t, OpenAI, nil)
	for name, items := range map[string][]Item{
		"none":               nil,
		"another's token":    {{ID: "tokk-1"}},
		"the same id twice":  {{ID: "tok-1"}, {ID: "tok-1"}},
		"a letter too many":  {{ID: "tok-" + strings.Repeat("a", 61)}},
		"a letter not taken": {{ID: "tok-a.b"}},
	} {
		if _, err := c.SendBatch(context.Background(), "m", "tok", items); err == nil || !asError(t, err).Unsent {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls %v", f.calls)
	}
}

func TestTheFileStaysOnlyWhereItsBatchMayHaveBeenMade(t *testing.T) {
	for name, tc := range map[string]struct {
		create reply
		kept   bool
	}{
		"refused":         {reply{400, `{}`}, false},
		"the reply lost":  {reply{}, true},
		"a server fault":  {reply{502, `{}`}, true},
		"an answer of no": {ok(`not json`), true},
	} {
		c, f := fake(t, OpenAI, map[string]reply{"POST /v1/files": ok(`{"id":"f"}`), "POST /v1/batches": tc.create,
			"DELETE /v1/files/f": ok(`{}`)})
		_, err := c.SendBatch(context.Background(), "m", "tok", theItems)
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
		if e := asError(t, err); tc.kept != (e.Kind == Temporary && !e.Unsent) {
			t.Errorf("%s: the caller would not know whether to look: %#v", name, e)
		}
		if kept := f.count("DELETE /v1/files/f") == 0; kept != tc.kept {
			t.Errorf("%s: file kept = %v", name, kept)
		}
	}
}

func TestALostOpenAIBatchIsFoundByItsToken(t *testing.T) {
	after := time.Unix(1_800_000_000, 0)
	c, f := fake(t, OpenAI, map[string]reply{
		"GET /v1/batches?limit=100":          ok(`{"data":[{"id":"b9","created_at":1800000100,"metadata":{"token":"other"}}],"has_more":true,"last_id":"b9"}`),
		"GET /v1/batches?limit=100&after=b9": ok(`{"data":[{"id":"b1","created_at":1800000001,"input_file_id":"f1","metadata":{"token":"tok"}}],"has_more":false}`),
	})
	m, found, err := c.FindBatch(context.Background(), "tok", after, 2)
	if err != nil || !found || !m.Proved || m.Sent.ID != "b1" || !slices.Equal(m.Sent.Files, []string{"f1"}) {
		t.Fatalf("%+v %v %v", m, found, err)
	}
	if f.count("GET /v1/files") != 0 {
		t.Error("looked for a file to delete beside its batch")
	}
}

func TestAnOpenAIFileWithoutItsBatchIsDeleted(t *testing.T) {
	c, f := fake(t, OpenAI, map[string]reply{
		// The older batch ends the search, so the page after it is not asked for.
		"GET /v1/batches":         ok(`{"data":[{"id":"b9","created_at":1700000000}],"has_more":true,"last_id":"b9"}`),
		"GET /v1/files":           ok(`{"data":[{"id":"f-other","filename":"other.jsonl"},{"id":"f-mine","filename":"tok.jsonl"}],"has_more":false}`),
		"DELETE /v1/files/f-mine": ok(`{}`),
	})
	_, found, err := c.FindBatch(context.Background(), "tok", time.Unix(1_750_000_000, 0), 2)
	if err != nil || found {
		t.Fatalf("%v %v", found, err)
	}
	if f.count("DELETE /v1/files/f-mine") != 1 || f.count("DELETE /v1/files/f-other") != 0 || f.count("GET /v1/batches") != 1 {
		t.Errorf("calls %v", f.calls)
	}
}

func TestAnAnthropicBatchIsProvedOnlyByItsIDs(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	batch := func(id, status string, created time.Time, n string) string {
		return `{"id":"` + id + `","processing_status":"` + status + `","created_at":"` + created.Format(time.RFC3339) +
			`","results_url":"https://elsewhere.invalid/r","request_counts":{"processing":0,"succeeded":` + n + `}}`
	}
	results := func(id string) reply { return ok(jsonl(`{"custom_id":"` + id + `","result":{"type":"expired"}}`)) }
	for name, tc := range map[string]struct {
		list  []string
		id    string
		proof bool
	}{
		"still going is a candidate":   {[]string{batch("going", "in_progress", at, "2")}, "going", false},
		"ended with our ids":           {[]string{batch("going", "in_progress", at, "2"), batch("ours", "ended", at, "2")}, "ours", true},
		"ended with another's ids":     {[]string{batch("theirs", "ended", at, "2")}, "", false},
		"another count":                {[]string{batch("going", "in_progress", at, "3")}, "", false},
		"our clock runs fast":          {[]string{batch("going", "in_progress", at.Add(-23*time.Hour), "2")}, "going", false},
		"our clock runs slow":          {[]string{batch("going", "in_progress", at.Add(23*time.Hour), "2")}, "going", false},
		"made long before it was sent": {[]string{batch("going", "in_progress", at.Add(-25*time.Hour), "2")}, "", false},
		"made long after":              {[]string{batch("going", "in_progress", at.Add(25*time.Hour), "2")}, "", false},
	} {
		c, f := fake(t, Anthropic, map[string]reply{
			"GET /v1/messages/batches":                ok(`{"data":[` + strings.Join(tc.list, ",") + `],"has_more":false}`),
			"GET /v1/messages/batches/ours/results":   results("tok-1"),
			"GET /v1/messages/batches/theirs/results": results("tokk-1"),
		})
		m, found, err := c.FindBatch(context.Background(), "tok", at, 2)
		if err != nil || found != (tc.id != "") || m.Sent.ID != tc.id || m.Proved != tc.proof {
			t.Errorf("%s: %+v %v %v", name, m, found, err)
		}
		for _, call := range f.calls {
			if !strings.HasPrefix(call, "GET ") {
				t.Errorf("%s: %s", name, call)
			}
		}
	}
}

func TestABatchJustSentIsNotCalledMissing(t *testing.T) {
	for _, p := range []Provider{Anthropic, OpenAI} {
		c, f := fake(t, p, map[string]reply{
			"GET /v1/messages/batches": ok(`{"data":[],"has_more":false}`),
			"GET /v1/batches":          ok(`{"data":[],"has_more":false}`),
			"GET /v1/files":            ok(`{"data":[{"id":"f","filename":"tok.jsonl"}],"has_more":false}`),
			"DELETE /v1/files/f":       ok(`{}`),
		})
		_, found, err := c.FindBatch(context.Background(), "tok", time.Now().Add(-time.Minute), 2)
		if found || err == nil || KindOf(err) != Temporary {
			t.Errorf("%s: %v %v", p, found, err)
		}
		if f.count("DELETE /v1/files/f") != 0 {
			t.Errorf("%s: deleted the file of a batch that may be about to run", p)
		}
	}
}

func TestABatchThatCannotBeLookedForIsNotCalledMissing(t *testing.T) {
	c, _ := fake(t, Anthropic, map[string]reply{"GET /v1/messages/batches": {500, `{}`}})
	if _, found, err := c.FindBatch(context.Background(), "tok", time.Now(), 2); found || err == nil {
		t.Fatalf("%v %v", found, err)
	}
}

func TestAFailedBatchSaysWhetherItWasTooMuchOrTheModel(t *testing.T) {
	for name, tc := range map[string]struct {
		errors  string
		tooMany bool
		noModel bool
		code    string
	}{
		"by its code":         {`[{"code":"Token_Limit_exceeded","message":"x"}]`, true, false, "Token_Limit_exceeded"},
		"by its message":      {`[{"code":"x","message":"Enqueued Token limit reached for the model"}]`, true, false, "x"},
		"a later entry":       {`[{"code":"a","message":"b"},{"code":"token_limit_exceeded"}]`, true, false, "token_limit_exceeded"},
		"no such model":       {`[{"code":"model_not_found","message":"gone"}]`, false, true, "model_not_found"},
		"one nobody knows of": {`[{"code":"new_rule","message":"words of theirs"}]`, false, false, "new_rule"},
		"nothing said":        {`[]`, false, false, ""},
	} {
		c, _ := fake(t, OpenAI, map[string]reply{"GET /v1/batches/b": ok(`{"id":"b","status":"failed","errors":{"data":` + tc.errors + `}}`)})
		l, err := c.LookBatch(context.Background(), Sent{ID: "b"})
		if err != nil || !l.Ended || l.Failed == nil {
			t.Fatalf("%s: %+v %v", name, l, err)
		}
		e := asError(t, l.Failed)
		if l.TooMany != tc.tooMany || e.NoModel != tc.noModel || e.Code != tc.code || tc.tooMany != (e.Kind == Temporary) || e.BadRequest {
			t.Errorf("%s: %+v %#v", name, l, e)
		}
		if tc.code == "new_rule" && (!strings.Contains(e.Message, "new_rule") || !strings.Contains(e.Message, "words of theirs")) {
			t.Errorf("%s: %v", name, e)
		}
	}
}

func TestARefusedCreateSaysWhetherItWasTooMuchOrTheModel(t *testing.T) {
	said := func(kind string) string {
		return `{"type":"error","error":{"type":"` + kind + `","message":"words of theirs"}}`
	}
	for name, tc := range map[string]struct {
		provider Provider
		status   int
		kind     string
		tooMany  bool
		noModel  bool
	}{
		"anthropic, too much":         {Anthropic, 429, "rate_limit_error", true, false},
		"anthropic, no such model":    {Anthropic, 404, "not_found_error", false, true},
		"anthropic, one nobody knows": {Anthropic, 400, "new_rule", false, false},
		"openai, too much":            {OpenAI, 400, "token_limit_exceeded", true, false},
		"openai, too many requests":   {OpenAI, 429, "rate_limit_error", false, false},
		"openai, something not there": {OpenAI, 404, "not_found_error", false, false},
		"openai, one nobody knows of": {OpenAI, 400, "new_rule", false, false},
	} {
		refusal := reply{tc.status, said(tc.kind)}
		c, f := fake(t, tc.provider, map[string]reply{"POST /v1/messages/batches": refusal,
			"POST /v1/files": ok(`{"id":"f"}`), "POST /v1/batches": refusal, "DELETE /v1/files/f": ok(`{}`)})
		_, err := c.SendBatch(context.Background(), "m", "tok", theItems)
		e := asError(t, err)
		if e.TooMany != tc.tooMany || e.NoModel != tc.noModel || e.Code != tc.kind {
			t.Errorf("%s: %#v", name, e)
		}
		if tc.kind == "new_rule" && (e.Kind != Permanent || !strings.Contains(e.Message, "new_rule") || !strings.Contains(e.Message, "words of theirs")) {
			t.Errorf("%s: %v", name, e)
		}
		// Being asked to wait is not a refusal of the batch.
		if tc.status == 429 && !tc.tooMany && (e.Kind != Temporary || strings.Contains(e.Message, "refused the batch")) {
			t.Errorf("%s: %v", name, e)
		}
		if tc.provider == OpenAI && tc.tooMany && f.count("DELETE /v1/files/f") != 1 {
			t.Errorf("%s: its file was kept", name)
		}
	}
}

func TestAnAnswerRefusedForItsLengthIsAskedShorterNextTime(t *testing.T) {
	routes := map[string]reply{
		"POST /v1/files":          ok(`{"id":"f"}`),
		"POST /v1/batches":        ok(`{"id":"b"}`),
		"GET /v1/files/o/content": ok(jsonl(`{"custom_id":"tok-1","response":{"status_code":400,"body":{"error":{"param":"max_output_tokens"}}}}`)),
	}
	ended := func(limit string) reply {
		return ok(`{"id":"b","status":"completed","output_file_id":"o","metadata":{"model":"brief","limit":"` + limit + `"}}`)
	}
	routes["GET /v1/batches/b"] = ended("32000")
	c, f := fake(t, OpenAI, routes)
	if got := answers(t, c, Sent{ID: "b"}); got["tok-1"].Err == nil || KindOf(got["tok-1"].Err) != Temporary {
		t.Fatalf("%+v", got)
	}
	if _, err := c.SendBatch(context.Background(), "brief", "tok", theItems); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(f.sent["POST /v1/files"]), `"max_output_tokens":16000`) {
		t.Error("asked for the long answer again")
	}
	f.mu.Lock()
	f.routes["GET /v1/batches/b"] = ended("16000")
	f.mu.Unlock()
	if got := answers(t, c, Sent{ID: "b"}); KindOf(got["tok-1"].Err) != Permanent {
		t.Errorf("refused at the shorter length too: %+v", got)
	}
}

func TestAnswersBiggerThanOneReplyMayBeAreRead(t *testing.T) {
	line := `{"custom_id":"tok-1","result":{"type":"succeeded","message":{"content":[{"type":"text","text":"{\"k\":\"` +
		strings.Repeat("x", 1<<20) + `\"}"}]}}}`
	c, _ := fake(t, Anthropic, map[string]reply{"GET /v1/messages/batches/m/results": ok(strings.Repeat(line+"\n", 20))})
	n := 0
	err := c.BatchAnswers(context.Background(), Sent{ID: "m"}, func(a Answer) error {
		if a.Err == nil {
			n++
		}
		return nil
	})
	if err != nil || n != 20 {
		t.Fatalf("%d answers, %v", n, err)
	}
}

func TestAHalfLineOfAnswersIsAFailureToTryAgain(t *testing.T) {
	c, _ := fake(t, Anthropic, map[string]reply{"GET /v1/messages/batches/m/results": ok(`{"custom_id":"tok-1","resu`)})
	err := c.BatchAnswers(context.Background(), Sent{ID: "m"}, func(Answer) error { return nil })
	if KindOf(err) != Temporary || err == nil {
		t.Fatal(err)
	}
}

func TestDeletingABatchRemovesEveryFileAndAllowsOneGone(t *testing.T) {
	c, f := fake(t, OpenAI, map[string]reply{
		"GET /v1/batches/b":    ok(`{"id":"b","status":"cancelled","input_file_id":"in","output_file_id":"out","error_file_id":"err"}`),
		"DELETE /v1/files/in":  ok(`{}`),
		"DELETE /v1/files/err": ok(`{}`),
		// "out" is gone: the fake answers 404.
	})
	if err := c.DeleteBatch(context.Background(), Sent{ID: "b", Files: []string{"in"}}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"in", "out", "err"} {
		if n := f.count("DELETE /v1/files/" + file); n != 1 {
			t.Errorf("%s deleted %d times", file, n)
		}
	}
}

func TestAFileThatCouldNotBeDeletedIsReported(t *testing.T) {
	c, f := fake(t, OpenAI, map[string]reply{"DELETE /v1/files/a": {500, `{}`}, "DELETE /v1/files/z": ok(`{}`)})
	err := c.DeleteBatch(context.Background(), Sent{ID: "gone", Files: []string{"a", "z"}})
	if err == nil || f.count("DELETE /v1/files/z") != 1 {
		t.Fatalf("%v, calls %v", err, f.calls)
	}
}

func TestABatchStillGoingKeepsItsFiles(t *testing.T) {
	c, f := fake(t, OpenAI, map[string]reply{"GET /v1/batches/b": ok(`{"id":"b","status":"cancelling","input_file_id":"in"}`)})
	if err := c.DeleteBatch(context.Background(), Sent{ID: "b"}); err == nil || f.count("DELETE /v1/files/in") != 0 {
		t.Fatalf("%v, calls %v", err, f.calls)
	}
}

func TestAnAnthropicBatchAlreadyDeletedIsNoError(t *testing.T) {
	c, f := fake(t, Anthropic, map[string]reply{"DELETE /v1/messages/batches/m": ok(`{}`)})
	for _, id := range []string{"m", "gone"} {
		if err := c.DeleteBatch(context.Background(), Sent{ID: id}); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	if f.count("DELETE /v1/messages/batches/m") != 1 {
		t.Errorf("calls %v", f.calls)
	}
	_, err := c.LookBatch(context.Background(), Sent{ID: "gone"})
	if e := asError(t, err); !e.Gone || e.NoModel {
		t.Errorf("a batch that is gone reads as %#v", e)
	}
}

func TestCancellingAnEndedBatchIsNoError(t *testing.T) {
	c, _ := fake(t, Anthropic, map[string]reply{
		"POST /v1/messages/batches/done/cancel": {409, `{}`},
		"GET /v1/messages/batches/done":         ok(`{"processing_status":"ended"}`),
		"POST /v1/messages/batches/busy/cancel": {500, `{}`},
		"GET /v1/messages/batches/busy":         ok(`{"processing_status":"in_progress"}`),
		"POST /v1/messages/batches/go/cancel":   ok(`{}`),
	})
	for id, fails := range map[string]bool{"done": false, "busy": true, "go": false} {
		if err := c.CancelBatch(context.Background(), Sent{ID: id}); (err != nil) != fails {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func TestTheKeyIsInNoBatchError(t *testing.T) {
	said := `{"error":{"message":"bad key ` + fakeKey + `"}}`
	c, _ := fake(t, OpenAI, map[string]reply{
		"POST /v1/files":          {400, said},
		"GET /v1/batches/b":       ok(`{"id":"b","status":"failed","errors":{"data":[{"message":"key ` + fakeKey + `"}]}}`),
		"GET /v1/batches/c":       ok(`{"id":"c","status":"completed","output_file_id":"o"}`),
		"GET /v1/files/o/content": ok(jsonl(`{"custom_id":"tok-1","response":{"status_code":400,"body":` + said + `}}`)),
	})
	_, sendErr := c.SendBatch(context.Background(), "m", "tok", theItems)
	l, err := c.LookBatch(context.Background(), Sent{ID: "b"})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{sendErr, l.Failed, answers(t, c, Sent{ID: "c"})["tok-1"].Err} {
		if err == nil || strings.Contains(err.Error(), fakeKey) {
			t.Errorf("%v", err)
		}
	}
}

func TestACostIsTakenFromTheWholeInputAtEitherRate(t *testing.T) {
	p, known := Price(Anthropic, "claude-sonnet-5-6")
	// 1,000 plain at 2, 2,000 read at 0.10, 4,000 written at 2.50, 500 out at 10.
	u := Usage{InputTokens: 7000, OutputTokens: 500, CacheRead: 2000, CacheWrite: 4000}
	if !known || p.Cost(u, false) != 17200 || p.Cost(u, true) != 8600 {
		t.Fatalf("%v %d %d", known, p.Cost(u, false), p.Cost(u, true))
	}
}

func TestADatedNameHasItsModelsPriceAndNoOtherIsGuessed(t *testing.T) {
	want, _ := Price(Anthropic, "claude-haiku-5-5")
	if got, known := Price(Anthropic, "claude-haiku-5-5-20260901"); !known || got != want {
		t.Errorf("%v %v", got, known)
	}
	if _, known := Price(OpenAI, "gpt-6-luna-2026-09-01"); !known {
		t.Error("a dated OpenAI name")
	}
	for _, m := range []string{"claude-haiku-6", "claude-haiku-5-5-latest", "gpt-6-luna-mini", "claude-haiku-5"} {
		for _, p := range []Provider{Anthropic, OpenAI} {
			if _, known := Price(p, m); known {
				t.Errorf("%s priced", m)
			}
		}
	}
	if _, known := Price(OpenAI, "claude-haiku-5-5"); known {
		t.Error("priced under the wrong provider")
	}
}
