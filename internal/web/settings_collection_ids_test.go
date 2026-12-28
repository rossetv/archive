package web

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestTheIdOfARemovedCollectionIsNotGivenAgain(t *testing.T) {
	e := newSettingsEnv(t)
	makeOwner(t, e)
	var cs api.CollectionsResponse
	if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/collections", "")), &cs); err != nil {
		t.Fatal(err)
	}
	keep := itoa(cs.Collections[0].ID)
	save := func(extra string) int64 {
		var highest int64
		body := `{"version":"` + filingNow(t, e) + `","default_id":` + keep + `,"collections":[`
		for _, c := range cs.Collections {
			body += `{"id":` + itoa(c.ID) + `,"name":"` + c.Name + `"},`
		}
		var out api.CollectionsResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "PUT", "/api/collections", body+`{"name":"`+extra+`"}]}`)), &out); err != nil {
			t.Fatal(err)
		}
		for _, c := range out.Collections {
			highest = max(highest, c.ID)
		}
		return highest
	}
	first := save("Garden")
	if second := save("Cellar"); second <= first {
		t.Errorf("the new collection got id %d, the removed one had %d", second, first)
	}
}

func TestASecondCollectionNameDifferingOnlyInItsApostropheIsRefused(t *testing.T) {
	e := newSettingsEnv(t)
	e.seeAll(t)
	body := func(alex, sam, extra string) string {
		return fmt.Sprintf(`{"collections":[{"id":%d,"name":"%s"},{"id":%d,"name":"%s"}%s],"default_id":%d}`, e.f.AlexCol, alex, e.f.SamCol, sam, extra, e.f.SamCol)
	}
	e.ok(t, 200, "PUT", "/api/collections", body("Mum's papers", "Sam", ""))
	e.ok(t, 400, "PUT", "/api/collections", body("Mum's papers", "Mum’s papers", ""))
	e.ok(t, 400, "PUT", "/api/collections", body("Mum's papers", "Sam", `,{"name":"Mum’s papers"}`))
	// A pair that is there already can still be saved.
	if _, err := e.f.DB.W.Exec(`UPDATE collections SET name = 'Mum’s papers' WHERE id = ?`, e.f.SamCol); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 200, "PUT", "/api/collections", body("Mum's papers", "Mum’s papers", `,{"name":"Garden"}`))
}
