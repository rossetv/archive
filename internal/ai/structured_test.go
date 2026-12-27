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

func TestEveryRequestToOpenAIAsksForNothingToBeStored(t *testing.T) {
	for name, call := range map[string]func(*Client){
		"classify": func(c *Client) {
			_, _, _ = c.Classify(context.Background(), "m", "s", "r", "u", json.RawMessage(`{}`))
		},
		"reading": func(c *Client) { _, _, _ = c.OCR(context.Background(), "m", [][]byte{[]byte("a")}) },
		"a trial": func(c *Client) { _ = c.Try(context.Background(), "classify", "m") },
		"a resend": func(c *Client) {
			_, _, _ = c.Classify(context.Background(), "long", "", "", "u", json.RawMessage(`{}`))
		},
	} {
		var stored []any
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			stored = append(stored, req["store"])
			if req["model"] == "long" && req["max_output_tokens"] == 32000.0 {
				w.WriteHeader(400)
				_, _ = io.WriteString(w, `{"error":{"param":"max_output_tokens"}}`)
				return
			}
			_, _ = io.WriteString(w, openAIText(`{}`))
		}))
		call(New(OpenAI, fakeKey, WithBaseURL(s.URL)))
		s.Close()
		want := []any{false}
		if name == "a resend" {
			want = []any{false, false}
		}
		if !slices.Equal(stored, want) {
			t.Errorf("%s: store = %v", name, stored)
		}
	}
}
