package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunningOutOfCreditIsItsOwnKindOfFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		p      Provider
		status int
		body   string
		why    string
	}{
		"openai quota":     {OpenAI, 429, `{"error":{"type":"insufficient_quota","code":"insufficient_quota","message":"You exceeded your current quota."}}`, "exceeded your current quota"},
		"openai limit":     {OpenAI, 400, `{"error":{"type":"invalid_request_error","code":"billing_hard_limit_reached","message":"Billing hard limit has been reached."}}`, "hard limit"},
		"anthropic credit": {Anthropic, 400, `{"error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the API."}}`, "credit balance is too low"},
		"billing error":    {Anthropic, 402, `{"error":{"type":"billing_error","message":"Check your payment details."}}`, "payment details"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := serve(t, tc.status, tc.body, nil)
			err := New(tc.p, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background())
			if KindOf(err) != Billing || !strings.Contains(err.Error(), "out of credit") || !strings.Contains(err.Error(), tc.why) {
				t.Fatalf("kind %d, %v", KindOf(err), err)
			}
		})
	}
}

func TestEveryRefusalIsOneSentenceWithItsNextStep(t *testing.T) {
	for _, c := range []struct {
		status            int
		body, step, after string
	}{
		{401, `{"error":{"message":"words from the provider"}}`, "replace it", ""},
		{403, `{"error":{"message":"words from the provider"}}`, "choose another model", "OpenAI said: words from the provider"},
		{400, `{}`, "this document", "HTTP 400"},
		{400, `{"error":{"code":"model_not_found","message":"gone"}}`, "choose another model", "OpenAI said: gone"},
		{404, `{"error":{"message":"no such model"}}`, "choose another model", "OpenAI said: no such model"},
		{429, `{}`, "tries again", ""},
	} {
		s, _ := serve(t, c.status, c.body, nil)
		err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background())
		var e *Error
		if !errors.As(err, &e) || !strings.HasPrefix(e.Message, e.Summary) || !strings.Contains(e.Summary, c.step) || !strings.HasSuffix(e.Message, c.after) {
			t.Errorf("%d: %v", c.status, err)
		}
		if c.status == 401 && strings.Contains(e.Message, "words from") {
			t.Errorf("what a provider says of a key was passed on: %v", e)
		}
	}
}

func TestOnlyA400ThatBlamesNeitherTheModelNorTheLengthIsABadRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   bool
	}{
		"a refused form":     {400, `{"error":{"param":"text.format.schema","message":"invalid schema"}}`, true},
		"no such model":      {400, `{"error":{"code":"model_not_found"}}`, false},
		"too long a limit":   {400, `{"error":{"param":"max_output_tokens"}}`, false},
		"out of credit":      {400, `{"error":{"message":"Your credit balance is too low"}}`, false},
		"another refusal":    {422, `{}`, false},
		"a provider's fault": {500, `{}`, false},
	} {
		s, _ := serve(t, tc.status, tc.body, nil)
		// Anthropic, so that the refused limit is not asked again.
		err := New(Anthropic, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background())
		var e *Error
		if !errors.As(err, &e) || e.BadRequest != tc.want {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAProviderThatCannotBeReachedPointsAtTheConnection(t *testing.T) {
	s, _ := serve(t, 200, `{}`, nil)
	s.Close()
	err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background())
	if KindOf(err) != Temporary || !strings.Contains(err.Error(), "internet connection") {
		t.Fatalf("kind %d, %v", KindOf(err), err)
	}
}

func TestMaskingAKeyLeavesOrdinaryWordsAlone(t *testing.T) {
	s, _ := serve(t, 400, `{"error":{"message":"a task-specific model cannot use sk-abc123"}}`, nil)
	err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background())
	if want := "OpenAI said: a task-specific model cannot use [key]"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("message %v, want it to end %q", err, want)
	}
}

func TestARefusedTrialRequestIsTheModelsFault(t *testing.T) {
	s, _ := serve(t, 400, `{"error":{"message":"images are not supported"}}`, nil)
	err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).Try(context.Background(), "classify", "m")
	var e *Error
	if !errors.As(err, &e) || !strings.Contains(e.Summary, "choose another model") || !strings.HasSuffix(e.Message, "images are not supported") {
		t.Fatalf("%v", err)
	}
}

// Lost stops the background's whole look, so an answer that did arrive, and was
// no use, is not lost.
func TestASecondAskThatAlsoBreaksTheSchemaIsNotLost(t *testing.T) {
	s, _ := serve(t, 200, `{"stop_reason":"schema_enforcement_failed"}`, nil)
	_, _, err := New(Anthropic, fakeKey, WithBaseURL(s.URL)).Classify(context.Background(), "m", "s", "", "u", json.RawMessage(`{}`))
	var e *Error
	if !errors.As(err, &e) || e.Lost {
		t.Errorf("%#v", err)
	}
}

func TestOnlyARequestThatNeverConnectedIsUnsent(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	// Takes the request, then hangs up without an answer.
	hangsUp := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	t.Cleanup(hangsUp.Close)
	// Answers once with output to ask for again, and cannot be reached after.
	var once *httptest.Server
	once = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = once.Listener.Close()
		w.Header().Set("Connection", "close")
		_, _ = io.WriteString(w, `{"stop_reason":"schema_enforcement_failed"}`)
	}))
	t.Cleanup(once.Close)
	for name, tc := range map[string]struct {
		url    string
		unsent bool
	}{
		"nothing listens":             {gone.URL, true},
		"hung up on":                  {hangsUp.URL, false},
		"the second ask of an answer": {once.URL, false},
	} {
		_, _, err := New(Anthropic, fakeKey, WithBaseURL(tc.url)).Classify(context.Background(), "m", "s", "", "u", json.RawMessage(`{}`))
		var e *Error
		if !errors.As(err, &e) || e.Unsent != tc.unsent {
			t.Errorf("%s: %#v", name, err)
		}
	}
}
