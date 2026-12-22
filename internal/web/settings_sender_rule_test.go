package web

import (
	"encoding/json"
	"net/http/httptest"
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

func TestARuleByAddressReceivedAtTakesOneWholeAddressOnly(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	rule := func(v string) string {
		return `{"kind":"recipient","value":"` + v + `","collection_id":` + itoa(e.f.AlexCol) + `}`
	}
	save := func(rules string) *httptest.ResponseRecorder {
		return e.do(e.f.Alex, "PUT", "/api/collection-rules", `{"version":"`+filingNow(t, e)+`","rules":[`+rules+`]}`)
	}
	for _, never := range []string{"*@example.com", "@example.com", "invoices", "a@example.com, b@example.com"} {
		if rec := save(rule(never)); rec.Code != 400 {
			t.Errorf("%q: %d %s", never, rec.Code, rec.Body)
		}
	}
	// One stored before stays, so that the other rules can still be saved.
	if _, err := e.f.DB.W.Exec(`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (0, 'received_at', 'invoices', ?)`, e.f.AlexCol); err != nil {
		t.Fatal(err)
	}
	if rec := save(rule("invoices") + "," + rule("Docs@Example.com")); rec.Code != 200 {
		t.Errorf("with a stored rule: %d %s", rec.Code, rec.Body)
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
