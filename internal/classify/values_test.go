package classify

import (
	"strings"
	"testing"
	"time"
)

func TestALongRunOfDigitGroupsIsSearchedQuickly(t *testing.T) {
	r := reading{text: "1" + strings.Repeat(" 234", 200_000) + "\nTotal 3 999 999 999 999,00"}
	// The run is long enough that trying every tail takes minutes and a linear
	// search a second or so, which leaves a slow machine room under the limit.
	start := time.Now()
	if !r.printsFigure(999_999_999_999_000, "") {
		t.Error("the longest amount after a count is not found")
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %v", took)
	}
}
