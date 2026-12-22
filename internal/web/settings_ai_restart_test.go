package web

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/settings"
)

func TestSavingOnlyAKeyAnnouncesTheAISettings(t *testing.T) {
	e := newSettingsEnv(t)
	saved := false
	e.f.Settings.OnChange = func(_ context.Context, k string) { saved = saved || k == settings.KeyAI }
	e.ok(t, 200, "PUT", "/api/settings/ai", `{"openai_key":"new-key"}`)
	if !saved {
		t.Fatal("nothing heard of the new key")
	}
}
