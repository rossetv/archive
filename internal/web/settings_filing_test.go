package web

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestFilingRulesAreHeldToFortyAndAThousandCharacters(t *testing.T) {
	e := newSettingsEnv(t)
	put := func(want int, texts ...string) {
		t.Helper()
		e.putRules(t, want, newRules(texts...)...)
	}
	long := strings.Repeat("é", 1000)
	put(200, "  "+long+"\n")
	put(400, long+"é")
	many := slices.Repeat([]string{"x"}, 40)
	put(200, append(many, " ")...)
	put(400, append(many, "x")...)
	put(200)
	if got := e.rules(t).Rules; len(got) != 0 {
		t.Errorf("emptied list = %v", got)
	}
	count := func(want string) {
		t.Helper()
		for _, p := range readAs[api.HealthResponse](t, e, "/api/health").Parts {
			if p.Key == "rules" && p.Summary != want {
				t.Errorf("overview = %q, want %q", p.Summary, want)
			}
		}
	}
	count("No instructions")
	put(200, "x")
	count("1 instruction")
}

func TestSavingTheFilingRulesKeepsEachOnesID(t *testing.T) {
	e := newSettingsEnv(t)
	e.putRules(t, 200, newRules("First", "Second", "Third")...)
	was := e.rules(t).Rules
	e.putRules(t, 200, api.FilingRule{Text: "New"}, was[2], api.FilingRule{ID: was[0].ID, Text: " First, edited "})
	got := e.rules(t).Rules
	if len(got) != 3 || got[0].Text != "New" || got[1] != was[2] || got[2] != (api.FilingRule{ID: was[0].ID, Text: "First, edited"}) ||
		got[0].ID == was[0].ID || got[0].ID == was[2].ID {
		t.Fatalf("after %v: %v", was, got)
	}
	e.putRules(t, 400, got[1], got[1])
	e.putRules(t, 400, api.FilingRule{ID: 9999, Text: "Nobody's"})
	if after := e.rules(t).Rules; !slices.Equal(after, got) {
		t.Errorf("a refused save changed the list: %v", after)
	}
}

func TestRulesNamingARemovedPersonAreMarked(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	ctx := context.Background()
	robin, err := e.f.Auth.CreateUser(ctx, "robin@example.com", "Robin")
	if err != nil {
		t.Fatal(err)
	}
	col := itoa(e.f.AlexCol)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"rules":[{"kind":"uploader","user_id":`+itoa(e.f.Alex)+`,"collection_id":`+col+
		`},{"kind":"uploader","user_id":`+itoa(e.f.Sam)+`,"collection_id":`+col+`},{"kind":"uploader","user_id":`+itoa(robin)+`,"collection_id":`+col+`}]}`)
	// Sam owns a document, so he is retired; Robin owns none and is deleted, rule and all.
	for _, id := range []int64{e.f.Sam, robin} {
		if err := e.f.Auth.DeleteUser(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	var got api.CollectionRulesResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/collection-rules", "")), &got); err != nil || len(got.Rules) != 2 {
		t.Fatalf("rules: %+v %v", got, err)
	}
	for i, removed := range []bool{false, true} {
		if got.Rules[i].UserRemoved != removed {
			t.Errorf("rule %d: user_removed %v, want %v", i, got.Rules[i].UserRemoved, removed)
		}
	}
}
