//go:build dev

package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/rulecheck"
)

func TestTheStandInRewordsTheRuleThatNamesTheDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(fakeAI))
	t.Cleanup(srv.Close)
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	rules := []string{"Titles: Keep them short.", "Document date: Use the date printed on it."}
	if _, err := rulecheck.AskClearer(t.Context(), d, ai.New(ai.OpenAI, "key", ai.WithBaseURL(srv.URL), ai.WithHTTPClient(srv.Client())), "model",
		rulecheck.Questions{Field: "date", Name: "Date", Rules: rules, Whys: []rulecheck.Why{{Paper: 1, Text: "Two dates are printed."}}}); err != nil {
		t.Fatal(err)
	}
	if o, _, err := rulecheck.FindClearer(t.Context(), d, "date", rules); err != nil || o.Line != 1 || !strings.HasPrefix(o.Words, rules[1]) || o.Reason == "" {
		t.Errorf("%+v, %v", o, err)
	}
}
