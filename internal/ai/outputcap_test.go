package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
)

func TestOpenAIModelThatTakesASmallerAnswerIsAskedOnceMore(t *testing.T) {
	const (
		byParam   = `{"error":{"type":"invalid_request_error","param":"max_output_tokens","message":"too large"}}`
		byMessage = `{"error":{"type":"invalid_request_error","param":null,"message":"max_output_tokens is too large for this model"}}`
		other     = `{"error":{"type":"invalid_request_error","param":"input","message":"unreadable"}}`
	)
	ok := openAIText(`{"k":1}`)
	for name, tc := range map[string]struct {
		answers []string
		may     bool
		sent    []int
		ok      bool
	}{
		"the field named":     {[]string{byParam, ok}, true, []int{32000, 16000}, true},
		"only the message":    {[]string{byMessage, ok}, true, []int{32000, 16000}, true},
		"refused again":       {[]string{byParam, byParam}, true, []int{32000, 16000}, false},
		"another bad request": {[]string{other, ok}, true, []int{32000}, false},
		// The refused request made no answer, so the caller is not asked about it.
		"a caller out of sends": {[]string{byParam, ok}, false, []int{32000, 16000}, true},
	} {
		t.Run(name, func(t *testing.T) {
			var sent []int
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Max int `json:"max_output_tokens"`
				}
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &req)
				answer := tc.answers[min(len(sent), 1)]
				sent = append(sent, req.Max)
				if answer != ok {
					w.WriteHeader(400)
				}
				_, _ = io.WriteString(w, answer)
			}))
			defer s.Close()
			ctx := WithAskAgain(context.Background(), func() bool { return tc.may })
			got, _, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).Classify(ctx, name, "", "", "u", json.RawMessage(`{}`))
			if !slices.Equal(sent, tc.sent) {
				t.Fatalf("sent limits %v, want %v", sent, tc.sent)
			}
			if tc.ok != (err == nil && string(got) == `{"k":1}`) || !tc.ok && KindOf(err) != Permanent {
				t.Fatalf("got %s, %v", got, err)
			}
		})
	}
}

func TestAModelThatRefusedTheLongerAnswerIsAskedForTheShorterAtOnce(t *testing.T) {
	var sent []int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Max int `json:"max_output_tokens"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		sent = append(sent, req.Max)
		if req.Max > 16000 {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":{"param":"max_output_tokens"}}`)
			return
		}
		_, _ = io.WriteString(w, openAIText(`{}`))
	}))
	defer s.Close()
	// A new client each time, as the app makes them.
	for _, model := range []string{"short", "short", "another"} {
		if _, _, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).Classify(context.Background(), model, "", "", "u", json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	if want := []int{32000, 16000, 16000, 32000, 16000}; !slices.Equal(sent, want) {
		t.Fatalf("sent limits %v, want %v", sent, want)
	}
}

func TestTheModelsRememberedForTheShorterAnswerAreBounded(t *testing.T) {
	for i := range 10 * maxShortModels {
		rememberShort(strconv.Itoa(i))
	}
	shortModels.Lock()
	defer shortModels.Unlock()
	if n := len(shortModels.m); n > maxShortModels {
		t.Fatalf("%d models remembered", n)
	}
}

func TestAnAnthropicResendIsAskedAboutFirst(t *testing.T) {
	sent := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent++
		_, _ = io.WriteString(w, `{"stop_reason":"schema_enforcement_failed"}`)
	}))
	defer s.Close()
	ctx := WithAskAgain(context.Background(), func() bool { return false })
	_, _, err := New(Anthropic, fakeKey, WithBaseURL(s.URL)).Classify(ctx, "m", "", "", "u", json.RawMessage(`{}`))
	if sent != 1 || err == nil {
		t.Fatalf("%d requests, %v", sent, err)
	}
}
