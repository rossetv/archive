package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/limits"
)

const fakeKey = "test-key-not-real"

type captured struct {
	r    *http.Request
	body map[string]any
}

// serve answers every request with the given status/body and records the last one.
func serve(t *testing.T, status int, resp string, hdr map[string]string) (*httptest.Server, *captured) {
	t.Helper()
	cap := &captured{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		cap.r = r
		cap.body = map[string]any{}
		_ = json.Unmarshal(b, &cap.body)
		for k, v := range hdr {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, resp)
	}))
	t.Cleanup(s.Close)
	return s, cap
}

func anthropicText(input string) string {
	b, _ := json.Marshal(input)
	return `{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":""},{"type":"text","text":` + string(b) + `}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":7}}`
}

func openAIText(text string) string {
	b, _ := json.Marshal(text)
	return `{"output":[{"type":"message","content":[{"type":"output_text","text":` + string(b) + `}]}],"usage":{"input_tokens":11,"output_tokens":6,"input_tokens_details":{"cached_tokens":3}}}`
}

func TestAnthropicOCRRequestAndPages(t *testing.T) {
	s, cap := serve(t, 200, anthropicText(`{"pages":[{"page":2,"text":"two"},{"page":1,"text":"one"}]}`), nil)
	c := New(Anthropic, fakeKey, WithBaseURL(s.URL))
	out, u, err := c.OCR(context.Background(), "claude-x", [][]byte{[]byte("a"), []byte("b")})
	if err != nil {
		t.Fatal(err)
	}
	if out[0] != "one" || out[1] != "two" {
		t.Fatalf("pages = %v", out)
	}
	if u != (Usage{17, 5, 7, 0}) {
		t.Fatalf("usage = %+v", u)
	}
	if cap.r.URL.Path != "/v1/messages" || cap.r.Header.Get("x-api-key") != fakeKey || cap.r.Header.Get("anthropic-version") != "2023-06-01" {
		t.Fatalf("bad request %s %v", cap.r.URL.Path, cap.r.Header)
	}
	// Current models answer a forced tool call with a 400.
	if cap.body["tool_choice"] != nil || cap.body["tools"] != nil {
		t.Fatalf("request forces a tool: %v", cap.body["tool_choice"])
	}
	f := cap.body["output_config"].(map[string]any)["format"].(map[string]any)
	if f["type"] != "json_schema" || f["schema"].(map[string]any)["type"] != "object" {
		t.Fatalf("format = %v", f)
	}
	msgs := cap.body["messages"].([]any)[0].(map[string]any)["content"].([]any)
	img := msgs[1].(map[string]any)
	src := img["source"].(map[string]any)
	if img["type"] != "image" || src["type"] != "base64" || src["media_type"] != "image/jpeg" || src["data"] != "YQ==" {
		t.Fatalf("image block = %v", img)
	}
}

func TestOpenAIOCRRequestAndPages(t *testing.T) {
	s, cap := serve(t, 200, openAIText(`{"pages":[{"page":1,"text":"one"}]}`), nil)
	c := New(OpenAI, fakeKey, WithBaseURL(s.URL))
	out, u, err := c.OCR(context.Background(), "gpt-x", [][]byte{[]byte("a")})
	if err != nil || out[0] != "one" || u != (Usage{11, 6, 3, 0}) {
		t.Fatalf("out=%v u=%+v err=%v", out, u, err)
	}
	if cap.r.URL.Path != "/v1/responses" || cap.r.Header.Get("Authorization") != "Bearer "+fakeKey {
		t.Fatalf("bad request %s", cap.r.URL.Path)
	}
	f := cap.body["text"].(map[string]any)["format"].(map[string]any)
	if f["type"] != "json_schema" || f["strict"] != true {
		t.Fatalf("format = %v", f)
	}
	in := cap.body["input"].([]any)[0].(map[string]any)["content"].([]any)[1].(map[string]any)
	if in["type"] != "input_image" || in["image_url"] != "data:image/jpeg;base64,YQ==" {
		t.Fatalf("image = %v", in)
	}
}

func TestOCRMalformedAnswerIsPermanent(t *testing.T) {
	for name, input := range map[string]string{
		"wrong count":    `{"pages":[]}`,
		"page out range": `{"pages":[{"page":5,"text":"x"},{"page":1,"text":"y"}]}`,
		"duplicate page": `{"pages":[{"page":1,"text":"x"},{"page":1,"text":"y"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := serve(t, 200, anthropicText(input), nil)
			c := New(Anthropic, fakeKey, WithBaseURL(s.URL))
			_, _, err := c.OCR(context.Background(), "m", [][]byte{[]byte("a"), []byte("b")})
			if err == nil || KindOf(err) != Permanent || !strings.Contains(err.Error(), "format") {
				t.Fatalf("err = %v", err)
			}
		})
	}
	s, _ := serve(t, 200, openAIText("not json"), nil)
	_, _, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).OCR(context.Background(), "m", [][]byte{[]byte("a")})
	if KindOf(err) != Permanent {
		t.Fatalf("err = %v", err)
	}
}

func TestClassifyAnthropicCachesRules(t *testing.T) {
	s, cap := serve(t, 200, anthropicText(`{"k":1}`), nil)
	c := New(Anthropic, fakeKey, WithBaseURL(s.URL))
	got, _, err := c.Classify(context.Background(), "m", "sys", "rules", "doc", json.RawMessage(`{"type":"object"}`))
	if err != nil || string(got) != `{"k":1}` {
		t.Fatalf("got %s err %v", got, err)
	}
	sys := cap.body["system"].([]any)
	if sys[0].(map[string]any)["cache_control"] != nil {
		t.Fatal("system text must not be cached")
	}
	cc := sys[1].(map[string]any)
	if cc["text"] != "rules" || cc["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("rules block = %v", cc)
	}
}

func TestClassifyOpenAIStrictSchema(t *testing.T) {
	s, cap := serve(t, 200, openAIText(`{"k":1}`), nil)
	c := New(OpenAI, fakeKey, WithBaseURL(s.URL))
	got, _, err := c.Classify(context.Background(), "m", "sys", "rules", "doc", json.RawMessage(`{"type":"object"}`))
	if err != nil || string(got) != `{"k":1}` {
		t.Fatalf("got %s err %v", got, err)
	}
	if cap.body["max_output_tokens"] != float64(32000) {
		t.Fatalf("max_output_tokens = %v", cap.body["max_output_tokens"])
	}
	if ins := cap.body["instructions"].(string); !strings.Contains(ins, "sys") || !strings.Contains(ins, "rules") {
		t.Fatalf("instructions = %q", ins)
	}
}

func TestErrorKinds(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		hdr    map[string]string
		kind   Kind
		retry  time.Duration
	}{
		{"429 retry-after", 429, `{}`, map[string]string{"Retry-After": "7"}, Temporary, 7 * time.Second},
		{"529 overloaded", 529, `{}`, nil, Temporary, 0},
		{"500", 500, `{}`, nil, Temporary, 0},
		{"401", 401, `{}`, nil, Auth, 0},
		{"403", 403, `{}`, nil, Auth, 0},
		{"400", 400, `{"error":{"message":"` + fakeKey + `"}}`, nil, Permanent, 0},
		{"anthropic refusal", 200, `{"stop_reason":"refusal","content":[]}`, nil, Permanent, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := serve(t, tc.status, tc.body, tc.hdr)
			_, _, err := New(Anthropic, fakeKey, WithBaseURL(s.URL)).Classify(context.Background(), "m", "", "", "u", json.RawMessage(`{}`))
			e, ok := err.(*Error)
			if !ok || e.Kind != tc.kind || e.RetryAfter != tc.retry {
				t.Fatalf("err = %#v", err)
			}
			if strings.Contains(err.Error(), fakeKey) {
				t.Fatal("key leaked into error")
			}
		})
	}
}

func TestOpenAIRefusalIsPermanent(t *testing.T) {
	s, _ := serve(t, 200, `{"output":[{"type":"message","content":[{"type":"refusal","refusal":"no"}]}]}`, nil)
	_, _, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).Classify(context.Background(), "m", "", "", "u", json.RawMessage(`{}`))
	if KindOf(err) != Permanent {
		t.Fatalf("err = %v", err)
	}
}

func TestNetworkFailureIsTemporaryAndKeyFree(t *testing.T) {
	// Nothing listens there: a port that a closed server gives back can be another test's a moment later.
	err := New(OpenAI, fakeKey, WithBaseURL("http://127.0.0.1:1")).CheckKey(context.Background())
	if KindOf(err) != Temporary || strings.Contains(err.Error(), fakeKey) {
		t.Fatalf("err = %v", err)
	}
}

func TestOversizedBodyIsRejected(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := []byte(strings.Repeat("x", 1<<20))
		for range 17 {
			_, _ = w.Write(chunk)
		}
	}))
	defer s.Close()
	err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background())
	if KindOf(err) != Permanent {
		t.Fatalf("err = %v", err)
	}
}

func TestEmbedBatchesAndDimensions(t *testing.T) {
	var sizes []int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input      []string `json:"input"`
			Dimensions int      `json:"dimensions"`
			Model      string   `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Dimensions != limits.EmbedDims || req.Model != DefaultEmbedModel {
			t.Errorf("req = %+v", req)
		}
		sizes = append(sizes, len(req.Input))
		// answer out of order to prove index is honoured
		var parts []string
		for i := len(req.Input) - 1; i >= 0; i-- {
			v := make([]float32, limits.EmbedDims)
			v[0] = float32(i)
			b, _ := json.Marshal(v)
			parts = append(parts, fmt.Sprintf(`{"index":%d,"embedding":%s}`, i, b))
		}
		_, _ = io.WriteString(w, `{"data":[`+strings.Join(parts, ",")+`],"usage":{"prompt_tokens":2}}`)
	}))
	defer s.Close()
	in := make([]string, 230)
	out, u, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).Embed(context.Background(), "", in)
	if err != nil || len(out) != 230 {
		t.Fatalf("len=%d err=%v", len(out), err)
	}
	if fmt.Sprint(sizes) != "[100 100 30]" || u.InputTokens != 6 {
		t.Fatalf("sizes=%v usage=%+v", sizes, u)
	}
	if out[5][0] != 5 || out[105][0] != 5 {
		t.Fatal("vectors out of order")
	}
}

func TestEmbedEndsABatchByItsLetters(t *testing.T) {
	var sizes []int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sizes = append(sizes, len(req.Input))
		var parts []string
		for i, in := range req.Input {
			v := make([]float32, limits.EmbedDims)
			v[0] = float32(utf8.RuneCountInString(in))
			b, _ := json.Marshal(v)
			parts = append(parts, fmt.Sprintf(`{"index":%d,"embedding":%s}`, i, b))
		}
		_, _ = io.WriteString(w, `{"data":[`+strings.Join(parts, ",")+`]}`)
	}))
	defer s.Close()
	// Three-byte letters, so that a count of bytes would split sooner; the last is over the sum by itself.
	lengths := []int{40000, 35000, 1, 80000}
	in := make([]string, len(lengths))
	for i, n := range lengths {
		in[i] = strings.Repeat("\u0e01", n)
	}
	out, _, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).Embed(context.Background(), "", in)
	if err != nil || len(out) != len(in) {
		t.Fatalf("len=%d err=%v", len(out), err)
	}
	if fmt.Sprint(sizes) != "[2 1 1]" {
		t.Fatalf("sizes=%v", sizes)
	}
	for i, n := range lengths {
		if out[i][0] != float32(n) {
			t.Fatalf("vector %d is of another input", i)
		}
	}
}

func TestEmbedWrongDimensionIsPermanent(t *testing.T) {
	s, _ := serve(t, 200, `{"data":[{"index":0,"embedding":[1,2]}]}`, nil)
	_, _, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).Embed(context.Background(), "", []string{"a"})
	if KindOf(err) != Permanent {
		t.Fatalf("err = %v", err)
	}
}

func TestEmbedAnthropicUnsupported(t *testing.T) {
	_, _, err := New(Anthropic, fakeKey).Embed(context.Background(), "", []string{"a"})
	if KindOf(err) != Permanent {
		t.Fatalf("err = %v", err)
	}
}

func TestListModels(t *testing.T) {
	s, cap := serve(t, 200, `{"data":[{"id":"claude-a","display_name":"Claude A"}]}`, nil)
	ms, err := New(Anthropic, fakeKey, WithBaseURL(s.URL)).ListModels(context.Background())
	if err != nil || len(ms) != 1 || ms[0].DisplayName != "Claude A" || cap.r.Method != "GET" {
		t.Fatalf("ms=%v err=%v", ms, err)
	}
	s2, _ := serve(t, 200, `{"data":[{"id":"gpt-5"},{"id":"o3"},{"id":"text-embedding-3-small"},{"id":"whisper-1"},{"id":"gpt-4o-realtime-preview"},{"id":"dall-e-3"},{"id":"omni-moderation-latest"}]}`, nil)
	ms, err = New(OpenAI, fakeKey, WithBaseURL(s2.URL)).ListModels(context.Background())
	if err != nil || len(ms) != 3 || ms[0].ID != "text-embedding-3-small" || !ms[0].Embedding || ms[1].Embedding {
		t.Fatalf("ms=%v err=%v", ms, err)
	}
}

func TestQuantizedDotApproximatesCosine(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	unit := func() []float32 {
		v := make([]float32, limits.EmbedDims)
		var n float64
		for i := range v {
			v[i] = float32(rng.NormFloat64())
			n += float64(v[i] * v[i])
		}
		for i := range v {
			v[i] /= float32(math.Sqrt(n))
		}
		return v
	}
	for range 20 {
		a, b := unit(), unit()
		for i := range b {
			b[i] = (a[i] + b[i]) / 1.5
		}
		var exact float32
		for i := range a {
			exact += a[i] * b[i]
		}
		as, aq := Quantize(a)
		bs, bq := Quantize(b)
		if d := math.Abs(float64(Dot(as, aq, bs, bq) - exact)); d > 0.02 {
			t.Fatalf("error %v", d)
		}
	}
	if s, q := Quantize(make([]float32, 4)); s != 0 || len(q) != 4 {
		t.Fatal("zero vector")
	}
}

func TestRedirectIsNotFollowedAndKeyDoesNotLeak(t *testing.T) {
	t.Parallel()
	for name, opt := range map[string][]Option{
		"default":       nil,
		"custom client": {WithHTTPClient(&http.Client{})},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var leaked atomic.Bool
			other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if r.Header.Get("x-api-key") != "" || r.Header.Get("Authorization") != "" {
					leaked.Store(true)
				}
			}))
			defer other.Close()
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL, http.StatusFound)
			}))
			defer s.Close()
			err := New(Anthropic, fakeKey, append(opt, WithBaseURL(s.URL))...).CheckKey(context.Background())
			var e *Error
			if !errors.As(err, &e) || e.Kind != Permanent {
				t.Fatalf("got %v, want a Permanent error", err)
			}
			if leaked.Load() {
				t.Fatal("redirect target received the key")
			}
		})
	}
}

func TestAnthropicAsksOnceMoreWhenTheAnswerBrokeTheSchema(t *testing.T) {
	const broken = `{"stop_reason":"schema_enforcement_failed","content":[{"type":"text","text":"{"}],"usage":{"input_tokens":10,"output_tokens":5}}`
	for name, tc := range map[string]struct {
		answers []string
		ok      bool
		input   int
	}{
		"second answer fits":  {[]string{broken, anthropicText(`{"k":1}`)}, true, 27},
		"both answers broken": {[]string{broken, broken}, false, 20},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tc.answers[min(calls, 1)])
				calls++
			}))
			defer s.Close()
			got, u, err := New(Anthropic, fakeKey, WithBaseURL(s.URL)).Classify(context.Background(), "m", "", "", "u", json.RawMessage(`{}`))
			if calls != 2 || u.InputTokens != tc.input {
				t.Fatalf("%d calls, usage %+v", calls, u)
			}
			if tc.ok != (err == nil && string(got) == `{"k":1}`) || !tc.ok && KindOf(err) != Permanent {
				t.Fatalf("got %s, %v", got, err)
			}
		})
	}
}

func TestTheCallerCanForbidAskingASecondTime(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"stop_reason":"schema_enforcement_failed","content":[]}`)
		calls++
	}))
	defer s.Close()
	ctx := WithAskAgain(context.Background(), func() bool { return false })
	_, _, err := New(Anthropic, fakeKey, WithBaseURL(s.URL)).Classify(ctx, "m", "", "", "u", json.RawMessage(`{}`))
	if calls != 1 || KindOf(err) != Permanent {
		t.Fatalf("%d calls, %v", calls, err)
	}
}

func TestARejectedRequestSaysWhyWithoutTheKey(t *testing.T) {
	s, _ := serve(t, 400, `{"type":"error","error":{"type":"invalid_request_error","message":"tool_choice is not\nsupported, key `+fakeKey+` `+strings.Repeat("x", 500)+`"}}`, nil)
	_, _, err := New(Anthropic, fakeKey, WithBaseURL(s.URL)).Classify(context.Background(), "m", "", "", "u", json.RawMessage(`{}`))
	if err == nil || !strings.HasPrefix(err.Error(), "Anthropic refused this document. Anthropic said: tool_choice is not supported, key [key] x") {
		t.Fatalf("err = %v", err)
	}
	// The provider's words are cut off, whatever they run to.
	if !strings.HasSuffix(err.Error(), "…") || len(err.Error()) > 400 {
		t.Fatalf("message is %d bytes long", len(err.Error()))
	}
}

// A permanent failure is what makes the caller ask for the pages one at a time.
func TestAReadingCutOffForLengthIsRefusedAndNotAskedAgain(t *testing.T) {
	whole := `{"pages":[{"page":1,"text":"one"},{"page":2,"text":"tw"}]}`
	half, _ := json.Marshal(whole[:30])
	for name, tc := range map[string]struct {
		provider Provider
		answer   string
	}{
		"anthropic, half an answer": {Anthropic, `{"stop_reason":"max_tokens","content":[{"type":"text","text":` + string(half) + `}]}`},
		"anthropic, only thinking":  {Anthropic, `{"stop_reason":"max_tokens","content":[{"type":"thinking","thinking":""}]}`},
		"anthropic, closed answer":  {Anthropic, strings.Replace(anthropicText(whole), "end_turn", "max_tokens", 1)},
		"openai, half an answer":    {OpenAI, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":` + string(half) + `}]}]}`},
		"openai, only reasoning":    {OpenAI, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"reasoning"}]}`},
		"openai, closed answer":     {OpenAI, strings.Replace(openAIText(whole), "{", `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},`, 1)},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				_, _ = io.WriteString(w, tc.answer)
			}))
			defer s.Close()
			out, _, err := New(tc.provider, fakeKey, WithBaseURL(s.URL)).OCR(context.Background(), "m", [][]byte{[]byte("a"), []byte("b")})
			if out != nil || KindOf(err) != Permanent || calls.Load() != 1 {
				t.Fatalf("pages %v, err %v, %d calls", out, err, calls.Load())
			}
		})
	}
}
