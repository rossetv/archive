package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/maintenance"
)

func TestTrustedProxiesAreValidatedNormalisedAndSaved(t *testing.T) {
	e := newSettingsEnv(t)
	for _, bad := range []string{
		`{"cidrs":["not-an-address"],"header":"X-Forwarded-For"}`,
		`{"cidrs":["192.0.2.0/24"],"header":""}`,
		`{"cidrs":["192.0.2.0/24"],"header":"X Forwarded\nFor"}`,
	} {
		e.ok(t, 400, "PUT", "/api/settings/proxies", bad)
	}
	if tp, _ := e.f.Settings.TrustedProxies(context.Background()); len(tp.CIDRs) != 0 {
		t.Fatalf("a refused change was saved: %+v", tp)
	}
	out := e.ok(t, 200, "PUT", "/api/settings/proxies", `{"cidrs":["198.51.100.7","192.0.2.9/24"],"header":"x-forwarded-for"}`)
	var got api.ProxySettings
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.CIDRs, ",") != "198.51.100.7/32,192.0.2.0/24" || got.Header != "X-Forwarded-For" {
		t.Errorf("saved %+v", got)
	}
	if tp, _ := e.f.Settings.TrustedProxies(context.Background()); strings.Join(tp.CIDRs, ",") != "198.51.100.7/32,192.0.2.0/24" {
		t.Errorf("stored %+v", tp)
	}
	e.ok(t, 200, "PUT", "/api/settings/proxies", `{"cidrs":[]}`)
	if !strings.Contains(e.ok(t, 200, "GET", "/api/settings/proxies", ""), `"cidrs":[]`) {
		t.Error("an empty list was not returned as an array")
	}
}

type fakeMaintenance struct {
	res maintenance.Result
	ran bool
}

func (m fakeMaintenance) Last(context.Context) (maintenance.Result, bool, error) {
	return m.res, m.ran, nil
}

func TestMaintenanceStatusReportsTheLastRun(t *testing.T) {
	e := newSettingsEnv(t)
	if !strings.Contains(e.ok(t, 200, "GET", "/api/settings/maintenance", ""), `"ran":false`) {
		t.Error("no run yet should say ran false")
	}
	e.deps.Maintenance = fakeMaintenance{ran: true, res: maintenance.Result{
		At:    time.Date(2026, 12, 21, 3, 30, 0, 0, time.UTC),
		Steps: []maintenance.Step{{Name: "trash purge", Detail: "2 removed"}, {Name: "file sweep", Error: "disk is read-only"}},
	}}
	if _, err := e.f.DB.W.Exec(`UPDATE groups SET perms = ?, all_collections = 1`, everyPerm); err != nil {
		t.Fatal(err)
	}
	e.h = newSweepServer(e.f, Routes(Areas{Settings: SettingsArea(e.deps)}))
	var got api.MaintenanceResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/settings/maintenance", "")), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Ran || got.OK || got.At != "2026-12-21T03:30:00Z" || len(got.Steps) != 2 || got.Steps[1].Error != "disk is read-only" {
		t.Errorf("got %+v", got)
	}
}
