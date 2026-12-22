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
	res, err := e.f.DB.W.Exec(`INSERT INTO collections (name) VALUES ('Empty')`)
	if err != nil {
		t.Fatal(err)
	}
	empty, _ := res.LastInsertId()
	drop := func(keep int64, name string) (int, string) {
		body := fmt.Sprintf(`{"collections":[{"id":%d,"name":"Alex household"},{"id":%d,"name":%q}],"default_id":%d}`, e.f.AlexCol, keep, name, e.f.AlexCol)
		rec := e.do(e.f.Alex, "PUT", "/api/collections", body)
		return rec.Code, rec.Body.String()
	}
	code, said := drop(empty, "Empty")
	if code != 403 || strings.Contains(said, "documents") {
		t.Errorf("%d %s", code, said)
	}
	// The same answer whether the collection holds a hidden document or nothing.
	if c, s := drop(e.f.SamCol, "Sam household"); c != code || s != said {
		t.Errorf("deleting an empty collection answers %d %s, one holding a hidden document %d %s", c, s, code, said)
	}
	var n int
	if err := e.f.DB.R.QueryRow(`SELECT COUNT(*) FROM collections WHERE id = ?`, e.f.SamCol).Scan(&n); err != nil || n != 1 {
		t.Errorf("collection gone: %d %v", n, err)
	}
}
