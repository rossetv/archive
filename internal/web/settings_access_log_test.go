package web

import (
	"strings"
	"testing"
)

func TestTheOverviewNamesWhoDidTheLastThingAsTheLogDoes(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`INSERT INTO security_log (at, kind, detail, ip) VALUES (1700000000, 'recovery_link', '{"actor":"system/CLI"}', '')`); err != nil {
		t.Fatal(err)
	}
	if out := e.ok(t, 200, "GET", "/api/health", ""); !strings.Contains(out, "by The recover command,") {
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
