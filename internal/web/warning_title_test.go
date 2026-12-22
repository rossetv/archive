package web

import (
	"testing"

	"github.com/rossetv/archive/internal/health"
)

func TestWarningTitleReadsAsWords(t *testing.T) {
	if got := WarningTitle(health.Mail); got != "Email inbox" {
		t.Fatalf("mail title = %q", got)
	}
	if got := WarningTitle("odd-part"); got != "odd-part" {
		t.Fatalf("unknown part = %q, want it unchanged", got)
	}
}
