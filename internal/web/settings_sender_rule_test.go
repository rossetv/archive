package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestSenderRulesAreStoredAsTheAllowListWritesThem(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	col := itoa(e.f.AlexCol)
	rule := func(v string) string {
		version := readAs[api.CollectionRulesResponse](t, e, "/api/collection-rules").Version
		return `{"version":"` + version + `","rules":[{"kind":"sender","value":"` + v + `","collection_id":` + col + `}]}`
	}
	for in, want := range map[string]string{
		" Billing@Example.com ": "billing@example.com",
		"*@Example.com":         "*@example.com",
		"@example.com":          "*@example.com",
	} {
		var got api.CollectionRulesResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "PUT", "/api/collection-rules", rule(in))), &got); err != nil ||
			len(got.Rules) != 1 || got.Rules[0].Kind != "sender" || got.Rules[0].Value != want {
			t.Errorf("%q saved as %+v %v, want %q", in, got.Rules, err, want)
		}
	}
	for _, bad := range []string{"example.com", "billing@", "@", "*@*", "a*@example.com", "a@example.com, b@example.com", "Alex <a@example.com>"} {
		rec := e.do(e.f.Alex, "PUT", "/api/collection-rules", rule(bad))
		var got struct{ Error string }
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if rec.Code != 400 || !strings.Contains(got.Error, bad) {
			t.Errorf("%q: %d %q, want a refusal naming it", bad, rec.Code, got.Error)
		}
	}
}

func TestCollectionsAndTheirGroupsSortByNameWithAccents(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	for _, q := range []string{
		`INSERT INTO collections (name) VALUES ('Zoo'), ('Émile')`,
		`INSERT INTO groups (name, perms, all_collections) VALUES ('Zed', 0, 1), ('Éva', 0, 1)`,
	} {
		if _, err := e.f.Auth.DB.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var got api.CollectionsResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/collections", "")), &got); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range got.Collections {
		names = append(names, c.Name)
		seen := strings.Join(c.SeenBy, ",")
		if strings.Index(seen, "Éva") > strings.Index(seen, "Zed") {
			t.Errorf("groups of %s: %s", c.Name, seen)
		}
	}
	all := strings.Join(names, ",")
	if strings.Index(all, "Émile") > strings.Index(all, "Zoo") {
		t.Errorf("collections: %s", all)
	}
}
