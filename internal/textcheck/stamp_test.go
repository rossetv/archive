package textcheck

import (
	"fmt"
	"strings"
	"testing"
)

func TestAStampOnAScannedPageDoesNotStandInForItsText(t *testing.T) {
	t.Parallel()
	full := strings.Repeat(clean+" ", 3)
	pages := []string{"Scanned with CamScanner", "Docusign Envelope ID: 1B2C3D4E-1111-2222-3333-444455556666", full}
	got := NeedsReading(pages, func(int) bool { return true })
	if fmt.Sprint(got) != "[true true false]" {
		t.Fatalf("NeedsReading = %v, want the two stamped pages read and the full one kept", got)
	}
	if got := NeedsReading(pages, func(int) bool { return false }); fmt.Sprint(got) != "[false false false]" {
		t.Fatalf("NeedsReading = %v, want short pages with no picture kept", got)
	}
}
