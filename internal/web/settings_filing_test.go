package web

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestBuiltinRulesCarryWhatTheyTellTheAI(t *testing.T) {
	e := newSettingsEnv(t)
	var got api.RulesResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/rules", "")), &got); err != nil || len(got.Builtin) == 0 {
		t.Fatalf("rules: %+v %v", got, err)
	}
	for _, b := range got.Builtin {
		if b.Detail == "" || b.Detail == b.Text {
			t.Errorf("%s has no detail beyond its title: %q", b.ID, b.Detail)
		}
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
