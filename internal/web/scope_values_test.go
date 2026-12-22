package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestScopedAdminsCollectionCountsCoverOnlyDocumentsTheyCanSee(t *testing.T) {
	e := newSettingsEnv(t)
	var got api.CollectionsResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/collections", "")), &got); err != nil {
		t.Fatal(err)
	}
	counts := map[int64]int{}
	for _, c := range got.Collections {
		counts[c.ID] = c.Documents
	}
	if counts[e.f.AlexCol] != 1 || counts[e.f.SamCol] != 0 {
		t.Errorf("counts %v, want Alex's collection 1 and Sam's 0", counts)
	}
}

func TestScopedAdminCannotDeleteACollectionHoldingHiddenDocumentsAndLearnsLittle(t *testing.T) {
	e := newSettingsEnv(t)
	if _, err := e.f.DB.W.Exec(`UPDATE collections SET is_default = 1 WHERE id = ?`, e.f.AlexCol); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"collections":[{"id":%d,"name":"Alex household"}],"default_id":%d}`, e.f.AlexCol, e.f.AlexCol)
	rec := e.do(e.f.Alex, "PUT", "/api/collections", body)
	if rec.Code != 409 || strings.Contains(rec.Body.String(), "documents") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	var n int
	if err := e.f.DB.R.QueryRow(`SELECT COUNT(*) FROM collections WHERE id = ?`, e.f.SamCol).Scan(&n); err != nil || n != 1 {
		t.Errorf("collection gone: %d %v", n, err)
	}
}
