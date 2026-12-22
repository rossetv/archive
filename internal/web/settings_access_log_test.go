package web

import (
	"strings"
	"testing"
)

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

func TestAnEmptyActivityBadgeIsSentAsZero(t *testing.T) {
	e := newDocsEnv(t)
	rec := e.call(e.Robin, "GET", "/api/arrivals", nil)
	if !strings.Contains(rec.Body.String(), `"activity_count":0`) {
		t.Errorf("arrivals = %d %s", rec.Code, rec.Body)
	}
}
