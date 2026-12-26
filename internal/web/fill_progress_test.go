package web

import (
	"encoding/json"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestARunningFillSaysHowFarItIsOverWhatTheReaderSees(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	filling := func() *api.AttributeFilling {
		t.Helper()
		var out api.AttributesResponse
		if err := json.Unmarshal([]byte(e.ok(t, 200, "GET", "/api/attributes", "")), &out); err != nil {
			t.Fatal(err)
		}
		for _, a := range out.Attributes {
			if a.Key == key {
				return a.Filling
			}
		}
		t.Fatal("the attribute is not listed")
		return nil
	}
	want := func(when string, f api.AttributeFilling) {
		t.Helper()
		if got := filling(); got == nil || *got != f {
			t.Errorf("%s: %+v, want %+v", when, got, f)
		}
	}
	// done stands for what the fill does with a document.
	done := func(doc int64) {
		e.exec(t, `INSERT OR IGNORE INTO attribute_filled SELECT attribute_id, document_id FROM attribute_fills WHERE document_id = ?`, doc)
		e.exec(t, `DELETE FROM attribute_fills WHERE document_id = ?`, doc)
	}
	if got := filling(); got != nil {
		t.Fatalf("before any fill: %+v", got)
	}
	e.ok(t, 200, "POST", "/api/attributes/"+key+"/fill", "")
	want("queued", api.AttributeFilling{Total: 2})
	done(e.AlexDoc)
	want("one done", api.AttributeFilling{Done: 1, Total: 2})
	// Asked again, the document that was done and still has nothing is not counted twice.
	e.ok(t, 200, "POST", "/api/attributes/"+key+"/fill", "")
	want("asked again", api.AttributeFilling{Total: 2})
	done(e.AlexDoc)

	e.exec(t, `UPDATE groups SET all_collections = 0 WHERE name = 'Alex group'`)
	want("with what is left out of sight", api.AttributeFilling{})
	e.exec(t, `UPDATE groups SET all_collections = 1 WHERE name = 'Alex group'`)

	// A document in Trash is not filled, so it keeps no fill running.
	e.trashDoc(t, e.SamDoc)
	if got := filling(); got != nil {
		t.Errorf("with only the Trash left: %+v", got)
	}
	// The next fill starts its own count.
	e.exec(t, `UPDATE documents SET trashed_at = NULL`)
	e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, e.SamDoc)
	e.ok(t, 200, "POST", "/api/attributes/"+key+"/fill", "")
	want("a later fill", api.AttributeFilling{Total: 1})

	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"on":false}`)
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"on":true}`)
	if got := filling(); got != nil {
		t.Errorf("after off and on: %+v", got)
	}
}
