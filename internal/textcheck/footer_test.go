package textcheck

import (
	"strings"
	"testing"
)

func TestATypedFooterOnAScannedPageDoesNotStandInForItsText(t *testing.T) {
	t.Parallel()
	footer := "Acme Energy Limited, 1 Example Street, registered in Exampleland number 0000. " +
		"Questions about this letter go to the address above or to help at example dot com."
	if n := len(strings.Join(strings.Fields(footer), "")); n < 100 || n >= 300 {
		t.Fatalf("footer has %d characters", n)
	}
	if got := NeedsReading([]string{footer}, func(int) bool { return true }); !got[0] {
		t.Error("a page with a picture and only a footer was not sent to be read")
	}
}
