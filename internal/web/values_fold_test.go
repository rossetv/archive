package web

import (
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestDocsCollectionSuggestionsIgnoreAccents(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `UPDATE collections SET name = 'Søren''s café' WHERE id = ?`, e.AlexCol)
	rec := e.call(e.Alex, "GET", "/api/values/collection?q=soren%27s+cafe", nil)
	if v := decodeInto[api.ValuesResponse](t, rec); len(v.Values) != 1 || v.Values[0].ID != e.AlexCol {
		t.Errorf("got %+v", v)
	}
}
