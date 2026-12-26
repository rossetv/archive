package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

// newestUndo is the address that takes back the last change made in Settings.
func (e *attrEnv) newestUndo(t *testing.T) string {
	t.Helper()
	return decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil)).People.Rows[0].Undo
}

func TestAnAttributeBroughtBackWhileTwelveAreOnIsSaidToBeOff(t *testing.T) {
	for name, remove := range map[string]func(e *attrEnv, colour, size string){
		"delete": func(e *attrEnv, colour, _ string) { e.ok(t, 204, "DELETE", "/api/attributes/"+colour+"?confirm=1", "") },
		"merge": func(e *attrEnv, colour, size string) {
			e.ok(t, 200, "POST", "/api/attributes/"+colour+"/merge", `{"into":"`+size+`"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAttrEnv(t)
			colour, size := e.add(t, "Colour", "text"), e.add(t, "Size", "text")
			remove(e, colour, size)
			undo := e.newestUndo(t)
			for i := 'A'; e.json(e.Alex, "POST", "/api/attributes", api.NewAttributeRequest{Name: "Filler " + string(i), Kind: "text", Rule: "Any."}).Code == http.StatusOK; i++ {
			}
			if body := e.ok(t, 200, "POST", undo, ""); !strings.Contains(body, "‘Colour’ is turned off: 12 attributes are on already") {
				t.Errorf("answered %s", body)
			}
		})
	}
}

func TestTheLogNamesTheAttributeThatWasFilledIn(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "text")
	e.ok(t, 200, "POST", "/api/attributes/"+key+"/fill", "")
	log := decodeInto[api.SecurityLogResponse](t, e.call(e.Alex, "GET", "/api/security-log?limit=1", nil))
	if got := log.Entries[0]; got.What != "Filled in an attribute" || got.Subject != "Colour" {
		t.Errorf("logged %q %q", got.What, got.Subject)
	}
}

func TestActivityNamesTheSettingThatChangedAndWhatWasBroughtBack(t *testing.T) {
	e := newAttrEnv(t)
	colour, size := e.add(t, "Colour", "text"), e.add(t, "Size", "text")
	newest := func() api.ChangeRow {
		t.Helper()
		return decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil)).People.Rows[0]
	}
	says := func(method, path, body string, status int, want string) {
		t.Helper()
		e.ok(t, status, method, path, body)
		if got := newest().What; got != want {
			t.Errorf("%s %s: %q, want %q", method, body, got, want)
		}
	}
	at := "/api/attributes/" + colour
	says("PATCH", at, `{"on_rows":true}`, 200, "Changed the place on rows of the attribute ‘Colour’")
	says("PATCH", at, `{"ask":true}`, 200, "Changed the answer when unsure of the attribute ‘Colour’")
	says("PATCH", at, fmt.Sprintf(`{"everywhere":false,"collections":[%d]}`, e.AlexCol), 200, "Changed the collections of the attribute ‘Colour’")
	says("PATCH", at, `{"rule":"Its colour.","ask":false,"everywhere":true}`, 200, "Changed the rule, collections and answer when unsure of the attribute ‘Colour’")
	e.ok(t, 200, "POST", at+"/merge", `{"into":"`+size+`"}`)
	says("POST", newest().Undo, "", 200, "Took the attribute ‘Colour’ out of ‘Size’ again")
	e.ok(t, 204, "DELETE", at+"?confirm=1", "")
	says("POST", newest().Undo, "", 200, "Brought back the attribute ‘Colour’")
}
