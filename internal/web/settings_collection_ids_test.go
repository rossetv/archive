package web

import (
	"encoding/json"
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
