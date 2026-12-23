package web

import (
	"encoding/json"
	"fmt"
	"github.com/rossetv/archive/internal/seclog"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

func TestSecurityLogSaysWhichGroupsAPersonGainedAndLost(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	group := func(name string) int64 {
		return idOf(t, e.ok(t, 201, "POST", "/api/groups", `{"name":"`+name+`","perms":["view"],"all_collections":false,"collection_ids":[]}`))
	}
	readers, writers := group("Readers"), group("Writers")
	path := "/api/users/" + itoa(e.f.Sam)
	move := func(to int64) {
		e.ok(t, 200, "PATCH", path, fmt.Sprintf(`{"version":%q,"name":"Sam","group_ids":[%d]}`, personVersionNow(t, e, e.f.Sam), to))
	}
	move(readers)
	move(writers)
	want := "Sam: added to Writers; removed from Readers"
	if got := e.latest(t, 1)[0].Subject; got != want {
		t.Errorf("subject %q, want %q", got, want)
	}
}

func TestSecurityLogSaysWhatAGroupGainedWithoutNamingWhatTheReaderCannotSee(t *testing.T) {
	e := newSettingsEnv(t)
	grantEverything(t, e.f, e.f.Sam)
	as := func(want int, method, path, body string) string {
		rec := e.do(e.f.Sam, method, path, body)
		if rec.Code != want {
			t.Fatalf("%s %s = %d: %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	made := as(201, "POST", "/api/groups", fmt.Sprintf(`{"name":"Readers","perms":["view","trash"],"all_collections":false,"collection_ids":[%d]}`, e.f.AlexCol))
	var group api.Group
	if err := json.Unmarshal([]byte(made), &group); err != nil {
		t.Fatal(err)
	}
	id := group.ID
	as(200, "PATCH", "/api/groups/"+itoa(id), fmt.Sprintf(`{"version":%q,"name":"Readers","perms":["view","upload"],"all_collections":false,"collection_ids":[%d]}`, group.Version, e.f.SamCol))
	got := e.latest(t, 2)
	for i, want := range []string{
		"Readers: allowed Upload; no longer allowed Move to Trash; added collections another collection; removed collections Alex household",
		"Readers: allowed View, Move to Trash; added collections Alex household",
	} {
		if got[i].Subject != want {
			t.Errorf("line %d: %q, want %q", i, got[i].Subject, want)
		}
	}
}

func TestSecurityLogNamesTheCollectionsAndProxiesThatChanged(t *testing.T) {
	e := newSettingsEnv(t)
	grantEverything(t, e.f, e.f.Alex)
	e.ok(t, 200, "PUT", "/api/collections", fmt.Sprintf(`{"collections":[{"id":%d,"name":"Alex papers"},{"id":%d,"name":"Sam household"},{"name":"Garden"}],"default_id":%d}`, e.f.AlexCol, e.f.SamCol, e.f.SamCol))
	got := e.latest(t, 1)[0].Subject
	for _, want := range []string{"added Garden", "renamed Alex household to Alex papers", "default is now Sam household"} {
		if !strings.Contains(got, want) {
			t.Errorf("collections: %q lacks %q", got, want)
		}
	}
	e.ok(t, 200, "PUT", "/api/settings/proxies", `{"cidrs":["192.0.2.7"],"header":"X-Forwarded-For"}`)
	e.ok(t, 200, "PUT", "/api/settings/proxies", `{"cidrs":["198.51.100.0/24"],"header":"X-Real-IP"}`)
	want := "added 198.51.100.0/24; removed 192.0.2.7/32; client address header X-Real-IP"
	if got := e.latest(t, 1)[0].Subject; got != want {
		t.Errorf("proxies: %q, want %q", got, want)
	}
}

func TestTheOverviewNamesWhoDidTheLastThingAsTheLogDoes(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO security_log (at, kind, detail, ip) VALUES (1700000000, 'recovery_link', '{"actor":"system/CLI"}', '')`); err != nil {
		t.Fatal(err)
	}
	if out := e.ok(t, 200, "GET", "/api/health", ""); !strings.Contains(out, `by The recover command"`) {
		t.Errorf("overview: %s", out)
	}
}

func TestProxyAddressesInIPv6FormAreReadAsTheIPv4TheyAre(t *testing.T) {
	e := newSettingsEnv(t)
	out := e.ok(t, 200, "PUT", "/api/settings/proxies", `{"cidrs":["::ffff:192.0.2.7","::ffff:198.51.100.0/120"],"header":"X-Forwarded-For"}`)
	if !strings.Contains(out, `"cidrs":["192.0.2.7/32","198.51.100.0/24"]`) {
		t.Errorf("saved %s", out)
	}
	for _, bad := range []string{"::ffff:0.0.0.0/96", "::ffff:10.0.0.0/80", "fe80::1%eth0"} {
		e.ok(t, 400, "PUT", "/api/settings/proxies", `{"cidrs":["`+bad+`"],"header":"X-Forwarded-For"}`)
	}
}

func TestClaudesActivityReadsAsSentences(t *testing.T) {
	e := newSettingsEnv(t)
	for i, field := range []string{"title", "person", "tags", "trash", "reread", "reclassify", "confirmed"} {
		if _, err := e.f.DB.W.Exec(`INSERT INTO history (document_id, at, user_id, via_claude, field) VALUES (?, ?, ?, 1, ?)`, e.f.AlexDoc, 1700000000-i, e.f.Alex, field); err != nil {
			t.Fatal(err)
		}
	}
	out := e.ok(t, 200, "GET", "/api/connector", "")
	for _, want := range []string{
		"Changed the title of ", "Changed the person on ", "Changed the tags of ",
		"to the Trash", "to be read again", "to be filed again", "as looking right",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}

func TestAnEmptyActivityBadgeIsSentAsZero(t *testing.T) {
	e := newDocsEnv(t)
	rec := e.call(e.Robin, "GET", "/api/arrivals", nil)
	if !strings.Contains(rec.Body.String(), `"activity_count":0`) {
		t.Errorf("arrivals = %d %s", rec.Code, rec.Body)
	}
}

func TestSecurityLogSaysWhichRuleChangedToThoseWhoSeeItsCollection(t *testing.T) {
	e := newSettingsEnv(t)
	grantEverything(t, e.f, e.f.Alex)
	if _, err := e.f.Auth.CreateGroup(t.Context(), auth.Group{Name: "Settings", Perms: authz.ManageSettings, Collections: []int64{e.f.SamCol}}); err != nil {
		t.Fatal(err)
	}
	var group int64
	if err := e.f.DB.R.QueryRow(`SELECT id FROM groups WHERE name = 'Settings'`).Scan(&group); err != nil {
		t.Fatal(err)
	}
	sam, err := e.f.Auth.GetUser(t.Context(), e.f.Sam)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.f.Auth.SetUserGroups(t.Context(), e.f.Sam, append(sam.GroupIDs, group)); err != nil {
		t.Fatal(err)
	}
	hidden := fmt.Sprintf(`{"kind":"ai","value":"Bills about the boiler","collection_id":%d}`, e.f.AlexCol)
	seen := fmt.Sprintf(`{"kind":"recipient","value":"Scans@example.com","collection_id":%d}`, e.f.SamCol)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"rules":[`+hidden+`]}`)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"rules":[`+hidden+`,`+seen+`]}`)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"version":"","rules":[`+hidden+`,`+seen+`]}`)
	subjects := func(user int64) []string {
		var page struct{ Entries []logLine }
		rec := e.do(user, "GET", "/api/security-log?limit=3", "")
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Entries) != 3 {
			t.Fatalf("log = %d: %s", rec.Code, rec.Body)
		}
		return []string{page.Entries[0].Subject, page.Entries[1].Subject, page.Entries[2].Subject}
	}
	added := "added rule received at scans@example.com → Sam household"
	if got, want := subjects(e.f.Alex), []string{"", added, "added rule “Bills about the boiler” → Alex household"}; !slices.Equal(got, want) {
		t.Errorf("who sees both: %q, want %q", got, want)
	}
	if got, want := subjects(e.f.Sam), []string{"", added, "added a rule for another collection"}; !slices.Equal(got, want) {
		t.Errorf("who sees one: %q, want %q", got, want)
	}

	e.putRules(t, 200)
	e.putRules(t, 200, newRules("File boiler papers under Home", "Seeds go outside")...)
	was := e.rules(t).Rules
	long := strings.Repeat("a", 90)
	e.putRules(t, 200, api.FilingRule{ID: was[0].ID, Text: "File boiler papers under Garden"}, api.FilingRule{Text: "New"})
	want := "added rule “New”; removed rule “Seeds go outside”; changed rule “File boiler papers under Home” to “File boiler papers under Garden”"
	if got := e.latest(t, 1)[0].Subject; got != want {
		t.Errorf("filing rules: %q, want %q", got, want)
	}

	e.putRules(t, 200, newRules(long+" one")...)
	e.putRules(t, 200, api.FilingRule{ID: e.rules(t).Rules[0].ID, Text: long + " two"})
	if got, want := e.latest(t, 1)[0].Subject, "changed rule “"+long[:80]+"…”"; got != want {
		t.Errorf("rules alike once cut: %q, want %q", got, want)
	}
}

func TestSecurityLogStillSaysWhatWasSwitched(t *testing.T) {
	got := logChanges(seclog.Entry{Detail: map[string]any{"switched_on": []any{"“Money”"}, "switched_off": []any{"“Tags”"}}}, authz.Principal{})
	if want := "switched on “Money”; switched off “Tags”"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestSecurityLogSaysThatTheRulesWereReordered(t *testing.T) {
	e := newSettingsEnv(t)
	grantEverything(t, e.f, e.f.Alex)
	a := fmt.Sprintf(`{"kind":"ai","value":"Boiler bills","collection_id":%d}`, e.f.AlexCol)
	b := fmt.Sprintf(`{"kind":"ai","value":"Garden plans","collection_id":%d}`, e.f.SamCol)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"rules":[`+a+`,`+b+`]}`)
	e.ok(t, 200, "PUT", "/api/collection-rules", `{"version":"","rules":[`+b+`,`+a+`]}`)
	if got, want := e.latest(t, 1)[0].Subject, "changed the order of the rules"; got != want {
		t.Errorf("collection rules: %q, want %q", got, want)
	}
	e.putRules(t, 200, newRules("Boiler papers go home", "Seed lists go outside")...)
	list := e.rules(t).Rules
	e.putRules(t, 200, list[1], list[0])
	if got, want := e.latest(t, 1)[0].Subject, "changed the order of the rules"; got != want {
		t.Errorf("filing rules: %q, want %q", got, want)
	}
}
