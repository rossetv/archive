package web

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func readAs[T any](t *testing.T, e *settingsEnv, path string) T {
	t.Helper()
	var out T
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", path, "")), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func filingNow(t *testing.T, e *settingsEnv) string {
	t.Helper()
	return readAs[api.CollectionsResponse](t, e, "/api/collections").Version
}

func groupVersionNow(t *testing.T, e *settingsEnv, id int64) string {
	t.Helper()
	for _, g := range readAs[api.GroupsResponse](t, e, "/api/groups").Groups {
		if g.ID == id {
			return g.Version
		}
	}
	t.Fatalf("no group %d", id)
	return ""
}

func TestASaveFromAnEarlierReadRemovesNoCollectionRuleOrGrantMadeSince(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	alex, sam := itoa(e.f.AlexCol), itoa(e.f.SamCol)
	if _, err := e.f.DB.W.Exec(`UPDATE collections SET is_default = 1 WHERE id = ?`, e.f.AlexCol); err != nil {
		t.Fatal(err)
	}
	two := `{"id":` + alex + `,"name":"Alex household"},{"id":` + sam + `,"name":"Sam household"}`
	body := func(version, list string) string {
		return `{"version":"` + version + `","collections":[` + list + `],"default_id":` + alex + `}`
	}
	opened := filingNow(t, e)
	e.ok(t, 200, "PUT", "/api/collections", body(opened, two+`,{"name":"Garden"}`))
	cols := readAs[api.CollectionsResponse](t, e, "/api/collections")
	var garden int64
	for _, c := range cols.Collections {
		if c.Name == "Garden" {
			garden = c.ID
		}
	}
	all := two + `,{"id":` + itoa(garden) + `,"name":"Garden"}`

	// The page opened before Garden was made renames another, and a client that sends no version leaves Garden out.
	e.ok(t, 409, "PUT", "/api/collections", body(opened, `{"id":`+alex+`,"name":"Home"},{"id":`+sam+`,"name":"Sam household"}`))
	if said := e.ok(t, 409, "PUT", "/api/collections", body("", two)); !strings.Contains(said, `"stale":true`) {
		t.Errorf("the refusal is not marked: %s", said)
	}

	beforeRule := filingNow(t, e)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"version":"`+beforeRule+`","rules":[{"kind":"ai","value":"Seed catalogues","collection_id":`+itoa(garden)+`}]}`)
	e.ok(t, 409, "PUT", "/api/collections", body(beforeRule, two))

	beforeGrant := filingNow(t, e)
	g := idOf(t, e.ok(t, 201, "POST", "/api/groups", `{"name":"Gardeners","perms":["view"],"collection_ids":[`+itoa(garden)+`]}`))
	e.ok(t, 409, "PUT", "/api/collections", body(beforeGrant, two))

	if got := readAs[api.CollectionsResponse](t, e, "/api/collections").Collections; len(got) != 3 {
		t.Fatalf("collections after the refusals: %+v", got)
	}
	if got := readAs[api.CollectionRulesResponse](t, e, "/api/collection-rules").Rules; len(got) != 1 {
		t.Fatalf("rules after the refusals: %+v", got)
	}
	if groupVersionNow(t, e, g) == "" {
		t.Fatal("the group is gone")
	}
	// Without a version a client may still add and rename; with the current one it may remove.
	e.ok(t, 200, "PUT", "/api/collections", body("", all+`,{"name":"Cellar"}`))
	e.ok(t, 200, "PUT", "/api/collections", body(filingNow(t, e), two))
}

func TestASaveFromAnEarlierReadDropsNoRuleAddedSince(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	rule := func(value string) string {
		return `{"kind":"ai","value":"` + value + `","collection_id":` + itoa(e.f.AlexCol) + `}`
	}
	put := func(want int, version, rules string) {
		t.Helper()
		e.ok(t, want, "PUT", "/api/collection-rules", `{"version":"`+version+`","rules":[`+rules+`]}`)
	}
	opened := readAs[api.CollectionRulesResponse](t, e, "/api/collection-rules").Version
	put(200, opened, rule("Payslips"))
	put(409, opened, rule("Receipts"))
	put(409, "", "")
	put(409, "", rule("Receipts"))
	if got := readAs[api.CollectionRulesResponse](t, e, "/api/collection-rules").Rules; len(got) != 1 || got[0].Value != "Payslips" {
		t.Fatalf("rules after the refusals: %+v", got)
	}
	put(200, "", rule("Receipts")+","+rule("Payslips"))
}

func TestASaveFromAnEarlierReadOfAGroupTakesAwayNoCollectionGivenSince(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	g := inviteGroup(t, e, "Helpers")
	alex, sam := itoa(e.f.AlexCol), itoa(e.f.SamCol)
	patch := func(want int, version, name, cols string) {
		t.Helper()
		e.ok(t, want, "PATCH", "/api/groups/"+itoa(g), `{"version":"`+version+`","name":"`+name+`","perms":["view"],"collection_ids":[`+cols+`]}`)
	}
	opened := groupVersionNow(t, e, g)
	patch(200, opened, "Helpers", alex+","+sam)
	patch(409, opened, "Aides", alex)
	patch(409, "", "Aides", alex)
	patch(200, "", "Aides", alex+","+sam)
	patch(200, groupVersionNow(t, e, g), "Aides", alex)
}

// rules reads the filing rules.
func (e *settingsEnv) rules(t *testing.T) api.RulesResponse {
	t.Helper()
	return readAs[api.RulesResponse](t, e, "/api/rules")
}

// putRules saves list as the filing rules, from a read made just now.
func (e *settingsEnv) putRules(t *testing.T, want int, list ...api.FilingRule) {
	t.Helper()
	body, err := json.Marshal(api.RulesRequest{Version: e.rules(t).Version, Rules: append([]api.FilingRule{}, list...)})
	if err != nil {
		t.Fatal(err)
	}
	e.ok(t, want, "PUT", "/api/rules", string(body))
}

func newRules(texts ...string) []api.FilingRule {
	var out []api.FilingRule
	for _, text := range texts {
		out = append(out, api.FilingRule{Text: text})
	}
	return out
}

func TestASaveFromAnEarlierReadChangesNoFilingRule(t *testing.T) {
	e := newSettingsEnv(t)
	opened := e.rules(t)
	e.putRules(t, 200, newRules("First")...)
	saved := e.rules(t).Rules

	for _, body := range []string{
		`{"version":"` + opened.Version + `","rules":[{"text":"Mine"}]}`,
		`{"rules":[{"text":"Mine"}]}`,
		// What a page left open across the update sends.
		`{"version":"` + opened.Version + `","builtin":[],"own":[]}`,
		`{"builtin":[],"own":["First","Mine"]}`,
	} {
		e.ok(t, 409, "PUT", "/api/rules", body)
	}
	e.ok(t, 400, "PUT", "/api/rules", `{"version":"`+e.rules(t).Version+`"}`)
	if got := e.rules(t).Rules; !slices.Equal(got, saved) {
		t.Fatalf("rules = %v, want %v", got, saved)
	}
}

func TestASaveFromAnEarlierReadDropsNoSenderAddedSince(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	version := func() string { return readAs[struct{ Version string }](t, e, "/api/settings/mail").Version }
	sender := func(address string) string { return `{"address":"` + address + `","user_id":` + itoa(e.f.Alex) + `}` }
	body := func(version string, senders ...string) string {
		return `{"version":"` + version + `","server":"mail.example.com","port":993,"login":"a@example.com","accept_for":"docs@example.com","senders":[` + strings.Join(senders, ",") + `]}`
	}
	first, second := sender("first@example.com"), sender("second@example.com")
	opened := version()
	e.ok(t, 200, "PUT", "/api/settings/mail", body(opened, first))

	e.ok(t, 409, "PUT", "/api/settings/mail", body(opened, second))
	e.ok(t, 409, "PUT", "/api/settings/mail", body("", second))
	if got := readAs[api.MailSettingsResponse](t, e, "/api/settings/mail").Senders; len(got) != 1 || got[0].Address != "first@example.com" {
		t.Fatalf("senders = %+v", got)
	}
	e.ok(t, 200, "PUT", "/api/settings/mail", body("", first, second))
	e.ok(t, 200, "PUT", "/api/settings/mail", body(version(), second))
}

func personVersionNow(t *testing.T, e *settingsEnv, id int64) string {
	t.Helper()
	for _, u := range readAs[api.UsersResponse](t, e, "/api/users").Users {
		if u.ID == id {
			return u.Version
		}
	}
	t.Fatalf("no person %d", id)
	return ""
}

func TestASaveFromAnEarlierReadOfAPersonUndoesNoGroupGivenOrTakenSince(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	one, two := inviteGroup(t, e, "One"), inviteGroup(t, e, "Two")
	id, err := e.f.Auth.AddUser(context.Background(), "robin@example.com", "Robin", []int64{one})
	if err != nil {
		t.Fatal(err)
	}
	now := func() api.ManagedUser {
		for _, u := range readAs[api.UsersResponse](t, e, "/api/users").Users {
			if u.ID == id {
				return u
			}
		}
		t.Fatal("Robin is not listed")
		return api.ManagedUser{}
	}
	patch := func(want int, version, name string, groups ...int64) {
		t.Helper()
		var list []string
		for _, g := range groups {
			list = append(list, itoa(g))
		}
		e.ok(t, want, "PATCH", "/api/users/"+itoa(id), `{"version":"`+version+`","name":"`+name+`","group_ids":[`+strings.Join(list, ",")+`]}`)
	}
	opened := now().Version
	patch(200, opened, "Robin", one, two)
	patch(409, opened, "Robyn", one)
	given := now().Version
	patch(200, given, "Robin", one)
	patch(409, given, "Robin", one, two) // would give back what was taken away
	patch(409, "", "Robin")
	if u := now(); u.Name != "Robin" || len(u.Groups) != 1 || u.Groups[0].ID != one {
		t.Fatalf("Robin after the refusals: %+v", u)
	}
	// Without a version a client may still rename and add.
	patch(200, "", "Robyn", one, two)
}
