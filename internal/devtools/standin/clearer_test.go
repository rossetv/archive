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
	for _, q := range []string{
		`INSERT INTO collections (id, name) VALUES (90, 'Home')`,
		`INSERT INTO users (id, email, name, created_at) VALUES (90, 'robin@example.com', 'Robin', 0)`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at) VALUES (1, 90, 90, '` + strings.Repeat("d", 64) + `', 'upload', 0, 0)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	rules := []string{"Titles: Keep them short.", "Document date: Use the date printed on it."}
	if _, err := rulecheck.AskClearer(t.Context(), d, ai.New(ai.OpenAI, "key", ai.WithBaseURL(srv.URL), ai.WithHTTPClient(srv.Client())), "model",
		rulecheck.Questions{Field: "date", Name: "Date", Rules: rules, Whys: []rulecheck.Why{{Paper: 1, Text: "Two dates are printed."}}}); err != nil {
		t.Fatal(err)
	}
	if o, _, err := rulecheck.FindClearer(t.Context(), d, "date", rules); err != nil || o.Line != 1 || !strings.HasPrefix(o.Words, rules[1]) || o.Reason == "" {
		t.Errorf("%+v, %v", o, err)
	}
}
