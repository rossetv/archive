package web

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// waits adds a document that needs a look; added orders the list, later first.
func (e *docsEnv) waits(t *testing.T, col, added int64, reason string, blocked int, doubt bool) int64 {
	t.Helper()
	// A person sees what they own wherever it is, so the owner goes with the collection.
	owner := e.Alex
	if col == e.SamCol {
		owner = e.Sam
	}
	id := e.addDoc(t, owner, col, "Letter", "application/pdf", fmt.Sprintf("%064d", added))
	e.exec(t, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = ?, ai_blocked = ?, created_at = ? WHERE id = ?`, reason, blocked, added, id)
	e.exec(t, `UPDATE documents SET doubt = ? WHERE id = ?`, doubt, id)
	return id
}

func TestWhatNeedsALookIsCountedByCauseBeyondTheRowsListedAndOnlyWhatIsSeen(t *testing.T) {
	e := newDocsEnv(t)
	failed := e.waits(t, e.SamCol, 1, "Filing failed", 0, false)
	e.waits(t, e.SamCol, 2, "Set a model and its key in Settings", 1, false)
	for i := range int64(55) {
		e.waits(t, e.SamCol, 10+i, "Two dates", 0, true)
	}
	e.waits(t, e.AlexCol, 100, "Filing failed", 0, false)
	e.waits(t, e.AlexCol, 101, "Set a model and its key in Settings", 1, false)
	trashed := e.waits(t, e.SamCol, 102, "Filing failed", 0, false)
	e.exec(t, `UPDATE documents SET trashed_at = 200 WHERE id = ?`, trashed)

	want := map[string]int{"doubt": 55, "failed": 1, "no_key": 1}
	act := decodeInto[api.ActivityResponse](t, e.call(e.Sam, "GET", "/api/activity", nil))
	if act.NeedsLookTotal != 57 || len(act.NeedsLook) != 50 || !maps.Equal(act.NeedsLookCauses, want) {
		t.Errorf("activity: %d listed of %d, %v", len(act.NeedsLook), act.NeedsLookTotal, act.NeedsLookCauses)
	}
	// The one that reading again may help is older than every row listed.
	if !slices.Equal(act.RetryIDs, []int64{failed}) {
		t.Errorf("retry_ids = %v, want [%d]", act.RetryIDs, failed)
	}
	arr := decodeInto[api.ArrivalsResponse](t, e.call(e.Sam, "GET", "/api/arrivals", nil))
	if arr.NeedsLookTotal != 57 || !maps.Equal(arr.NeedsLookCauses, want) {
		t.Errorf("arrivals: %d, %v", arr.NeedsLookTotal, arr.NeedsLookCauses)
	}
}
