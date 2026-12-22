package pipeline

import (
	"net/http"
	"testing"
)

// missedFooterScan leaves a filed document whose second page was refused and
// holds only its typed footer.
func missedFooterScan(t *testing.T) (*env, int64) {
	t.Helper()
	e := newEnv(t, 0)
	refuseCalls(e, t, func(call, _ int) bool { return call == 0 })
	id := e.upload(t, "letter.pdf", footedScan())
	e.status(t, id, "needs_look")
	e.jobsIdle(t)
	return e, id
}

func TestAMissedPageIsStillReadAfterARetryThatMetARefusedKey(t *testing.T) {
	e, id := missedFooterScan(t)
	e.setProviderStatus(http.StatusUnauthorized)
	e.rerun(t, id, "retry")
	e.status(t, id, "needs_look")
	e.jobsIdle(t)

	e.setProviderStatus(0)
	e.rerun(t, id, "retry")
	e.status(t, id, "ready")
	if n := e.ocrImages(); n != 1 {
		t.Errorf("%d pages read once the key worked, want the missed one", n)
	}
}

func TestClassifyingAgainKeepsNamingAPageNeverRead(t *testing.T) {
	e, id := missedFooterScan(t)
	e.rerun(t, id, "classify")
	e.jobsIdle(t)
	if got := e.stoppedAs(t, id); got != "0|Page 2 could not be read" {
		t.Errorf("document %q", got)
	}
}
