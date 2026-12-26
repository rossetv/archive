package classify

import (
	"strings"
	"testing"
	"time"
)

func TestALongRunOfDigitGroupsIsSearchedQuickly(t *testing.T) {
	r := reading{text: "1" + strings.Repeat(" 234", 40_000) + "\nTotal 3 999 999 999 999,00"}
	start := time.Now()
	if !r.printsFigure(999_999_999_999_000, "") {
		t.Error("the longest amount after a count is not found")
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v", took)
	}
}
