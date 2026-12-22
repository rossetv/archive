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

func TestARefusedKeyShowsTheProvidersReasonWithoutAnyOfTheKey(t *testing.T) {
	for status, why := range map[int]string{401: "Incorrect API key provided", 403: "does not have access to model m"} {
		s, _ := serve(t, status, `{"error":{"message":"`+why+` `+fakeKey+` sk-proj-********abcd"}}`, nil)
		err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background())
		if KindOf(err) != Auth || !strings.Contains(err.Error(), why) {
			t.Fatalf("%d: %v", status, err)
		}
		if strings.Contains(err.Error(), fakeKey) || strings.Contains(err.Error(), "abcd") {
			t.Fatalf("%d: key shown: %v", status, err)
		}
	}
}
