package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// Numbers only: a collection shown as empty would invite removing it.
func TestScopedAdminSeesHowManyDocumentsEveryCollectionHoldsButNoTitles(t *testing.T) {
	e := newSettingsEnv(t)
	body := e.ok(t, 200, "GET", "/api/collections", "")
	var got api.CollectionsResponse
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	counts := map[int64]int{}
	for _, c := range got.Collections {
		counts[c.ID] = c.Documents
	}
	if counts[e.f.AlexCol] != 1 || counts[e.f.SamCol] != 1 || strings.Contains(body, "Sam water bill") {
		t.Errorf("counts %v in %s, want 1 and 1 and no title", counts, body)
	}
}

func TestScopedAdminCannotDeleteACollectionHoldingHiddenDocumentsAndLearnsNoTitle(t *testing.T) {
	e := newSettingsEnv(t)
	body := fmt.Sprintf(`{"collections":[{"id":%d,"name":"Alex household"}],"default_id":%d}`, e.f.AlexCol, e.f.AlexCol)
	rec := e.do(e.f.Alex, "PUT", "/api/collections", body)
	if rec.Code != 409 || strings.Contains(rec.Body.String(), "Sam water bill") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	var n int
	if err := e.f.DB.R.QueryRow(`SELECT COUNT(*) FROM collections WHERE id = ?`, e.f.SamCol).Scan(&n); err != nil || n != 1 {
		t.Errorf("collection gone: %d %v", n, err)
	}
}
