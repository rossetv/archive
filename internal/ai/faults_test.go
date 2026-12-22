package ai

import (
	"context"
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

func TestARefusedKeyIsToldInOurOwnWords(t *testing.T) {
	for status, want := range map[int]string{401: "OpenAI key was refused", 403: "OpenAI refused access"} {
		s, _ := serve(t, status, `{"error":{"message":"words from the provider"}}`, nil)
		err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background())
		if KindOf(err) != Auth || err.Error() != want {
			t.Fatalf("%d: %v", status, err)
		}
	}
}
