package web

import (
	"testing"

	"github.com/rossetv/archive/internal/health"
)

func TestWarningTitleReadsAsWords(t *testing.T) {
	if got := WarningTitle(health.Mail); got != "Email" {
		t.Fatalf("mail title = %q", got)
	}
	for part, want := range map[string]string{health.Confirmations: "Email", health.AIOpenAI: "AI", health.Connector: "Claude", health.Attributes: "Filing"} {
		if got := WarningTitle(part); got != want {
			t.Errorf("%s title = %q, want %q", part, got, want)
		}
	}
	if got := WarningTitle("odd-part"); got != "odd-part" {
		t.Fatalf("unknown part = %q, want it unchanged", got)
	}
}
