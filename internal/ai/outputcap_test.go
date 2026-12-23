package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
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
		"the field named":       {[]string{byParam, ok}, true, []int{32000, 16000}, true},
		"only the message":      {[]string{byMessage, ok}, true, []int{32000, 16000}, true},
		"refused again":         {[]string{byParam, byParam}, true, []int{32000, 16000}, false},
		"another bad request":   {[]string{other, ok}, true, []int{32000}, false},
		"the caller forbids it": {[]string{byParam, ok}, false, []int{32000}, false},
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
			got, _, err := New(OpenAI, fakeKey, WithBaseURL(s.URL)).Classify(ctx, "m", "", "", "u", json.RawMessage(`{}`))
			if !slices.Equal(sent, tc.sent) {
				t.Fatalf("sent limits %v, want %v", sent, tc.sent)
			}
			if tc.ok != (err == nil && string(got) == `{"k":1}`) || !tc.ok && KindOf(err) != Permanent {
				t.Fatalf("got %s, %v", got, err)
			}
		})
	}
}
