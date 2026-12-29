package ai

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	tierCap = `{"type":"error","error":{"type":"rate_limit_error","message":"You have reached your API usage limits: your organization has crossed its monthly API usage threshold.","details":{"error_code":"enforced_spend_limit_reached"}}}`
	// As tierCap, from an endpoint that sends no code.
	tierCapWords = `{"type":"error","error":{"type":"rate_limit_error","message":"You have reached your API usage limits: your organization has crossed its monthly API usage threshold."}}`
	ownLimit     = `{"type":"error","error":{"type":"invalid_request_error","message":"You have reached your specified API usage limits. You will regain access next month."}}`
	teamLimit    = `{"type":"error","error":{"type":"invalid_request_error","message":"You have reached your specified workspace API usage limits."}}`
)

func TestASpendCapIsBillingAndSaysWhatToDo(t *testing.T) {
	coded := func(code string) string {
		return `{"error":{"type":"insufficient_quota","code":"` + code + `","message":"words of theirs"}}`
	}
	for name, tc := range map[string]struct {
		p      Provider
		status int
		body   string
		step   string
	}{
		"the tier's cap":            {Anthropic, 429, tierCap, "higher tier"},
		"the tier's cap by words":   {Anthropic, 429, tierCapWords, "higher tier"},
		"a limit set there":         {Anthropic, 400, ownLimit, "raise or remove it"},
		"a workspace's limit":       {Anthropic, 400, teamLimit, "raise or remove it"},
		"an organisation's limit":   {OpenAI, 429, coded("organization_spend_limit_exceeded"), "raise or remove it"},
		"a project's limit":         {OpenAI, 429, coded("project_spend_limit_exceeded"), "raise or remove it"},
		"a key's limit":             {OpenAI, 429, coded("api_key_spend_limit_exceeded"), "raise or remove it"},
		"an old hard limit":         {OpenAI, 400, coded("billing_hard_limit_reached"), "raise or remove it"},
		"a limit OpenAI itself set": {OpenAI, 429, coded("organization_usage_limit_exceeded"), "ask OpenAI"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := serve(t, tc.status, tc.body, nil)
			e := asError(t, New(tc.p, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background()))
			if e.Kind != Billing || e.Pause || !strings.HasPrefix(e.Summary, tc.p.Name()+SpendCapped) || !strings.Contains(e.Summary, tc.step) || !strings.Contains(e.Summary, "press Test") {
				t.Fatalf("%#v", e)
			}
		})
	}
}

func TestAnEmptyAccountIsOutOfCredit(t *testing.T) {
	for _, code := range []string{"credit_balance_exhausted", "billing_not_active"} {
		s, _ := serve(t, 429, `{"error":{"type":"insufficient_quota","code":"`+code+`"}}`, nil)
		e := asError(t, New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background()))
		if e.Kind != Billing || !strings.HasPrefix(e.Summary, "OpenAI"+OutOfCredit) {
			t.Errorf("%s: %#v", code, e)
		}
	}
}

// A message that is not known to be about money never blames the account.
func TestARateLimitAndAnOverloadArePauses(t *testing.T) {
	for name, tc := range map[string]struct {
		p      Provider
		status int
		body   string
		hdr    map[string]string
		pause  bool
		after  time.Duration
	}{
		"limited":                  {Anthropic, 429, `{"error":{"type":"rate_limit_error","message":"Number of requests has exceeded your rate limit."}}`, map[string]string{"Retry-After": "7"}, true, 7 * time.Second},
		"limited without saying":   {Anthropic, 429, `{}`, nil, true, 0},
		"a cap's words, with time": {Anthropic, 429, tierCapWords, map[string]string{"Retry-After": "5"}, true, 5 * time.Second},
		"words nobody knows":       {Anthropic, 429, `{"error":{"type":"rate_limit_error","message":"You have reached something new."}}`, nil, true, 0},
		"overloaded":               {Anthropic, 529, `{"error":{"type":"overloaded_error"}}`, nil, true, 0},
		"a fraction of a second":   {OpenAI, 429, `{}`, map[string]string{"Retry-After": "1.5"}, true, 1500 * time.Millisecond},
		"milliseconds win":         {OpenAI, 429, `{}`, map[string]string{"Retry-After": "1", "Retry-After-Ms": "250"}, true, 250 * time.Millisecond},
		"a date gone by":           {OpenAI, 429, `{}`, map[string]string{"Retry-After": "Wed, 21 Oct 2015 07:28:00 GMT"}, true, 0},
		"nonsense":                 {OpenAI, 429, `{}`, map[string]string{"Retry-After": "Inf"}, true, 0},
		"a server's fault":         {OpenAI, 500, `{}`, nil, false, 0},
		"unavailable for a while":  {OpenAI, 503, `{}`, map[string]string{"Retry-After": "3"}, false, 3 * time.Second},
		"only reset headers":       {OpenAI, 429, `{}`, map[string]string{"X-Ratelimit-Reset-Requests": "6m0s"}, true, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := serve(t, tc.status, tc.body, tc.hdr)
			e := asError(t, New(tc.p, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background()))
			if e.Kind != Temporary || e.Pause != tc.pause || e.RetryAfter != tc.after {
				t.Fatalf("%#v", e)
			}
		})
	}
}

func TestRetryAfterAsADateIsTheTimeUntilIt(t *testing.T) {
	at := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	s, _ := serve(t, 429, `{}`, map[string]string{"Retry-After": at})
	e := asError(t, New(OpenAI, fakeKey, WithBaseURL(s.URL)).CheckKey(context.Background()))
	if e.RetryAfter < 59*time.Minute || e.RetryAfter > time.Hour {
		t.Fatalf("%v", e.RetryAfter)
	}
}

func TestASpendCapOnABatchIsNotTooMuchWaiting(t *testing.T) {
	for name, tc := range map[string]reply{"the tier's cap": {429, tierCap}, "a limit set there": {400, ownLimit}} {
		c, _ := fake(t, Anthropic, map[string]reply{"POST /v1/messages/batches": tc})
		_, err := c.SendBatch(context.Background(), "m", "tok", theItems)
		if e := asError(t, err); e.Kind != Billing || e.TooMany {
			t.Errorf("%s: %#v", name, e)
		}
	}
	c, _ := fake(t, Anthropic, map[string]reply{"POST /v1/messages/batches": {429, `{}`}})
	_, err := c.SendBatch(context.Background(), "m", "tok", theItems)
	if e := asError(t, err); !e.TooMany || !e.Pause {
		t.Errorf("a plain 429: %#v", e)
	}
}

func TestASpendCapInABatchsAnswersIsBilling(t *testing.T) {
	c, _ := fake(t, Anthropic, map[string]reply{"GET /v1/messages/batches/m/results": ok(
		`{"custom_id":"tok-1","result":{"type":"errored","error":` + tierCap + `}}` + "\n")})
	var got error
	err := c.BatchAnswers(context.Background(), Sent{ID: "m"}, func(a Answer) error { got = a.Err; return nil })
	if err != nil || KindOf(got) != Billing {
		t.Fatalf("%v, %#v", err, got)
	}
}
