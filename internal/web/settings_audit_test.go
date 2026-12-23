package web

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/rossetv/archive/internal/seclog"
)

func TestASettingsEntryIsWrittenWhenTheRequestHasEnded(t *testing.T) {
	e := newSettingsEnv(t)
	ctx, end := context.WithCancel(context.Background())
	end()
	s := &settingsAPI{SettingsDeps: e.deps}
	s.audit(httptest.NewRequest("PUT", "/api/groups/1", nil).WithContext(ctx), seclog.UserChanged, map[string]any{"action": "group_changed"})
	entries, _, err := e.deps.Log.List(context.Background(), 0, 10)
	if err != nil || len(entries) != 1 {
		t.Errorf("entries %+v, %v", entries, err)
	}
}
