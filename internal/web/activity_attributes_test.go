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

func TestActivityAndHistorySayThatAnIDWasSplitOffItsAccount(t *testing.T) {
	e := newAttrEnv(t)
	e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = 'account'`)
	e.ok(t, 200, "PATCH", fmt.Sprintf("/api/documents/%d", e.AlexDoc), `{"attributes":{"account":{"ids":["1234 5678","AE-20417"]}}}`)
	var account int64
	if err := e.DB.R.QueryRow(`SELECT id FROM attribute_values WHERE name = '1234 5678'`).Scan(&account); err != nil {
		t.Fatal(err)
	}
	e.ok(t, 200, "DELETE", fmt.Sprintf("/api/taxonomy/account/%d/ids?confirm=1", account), `{"id":"1234 5678"}`)

	row := decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil)).People.Rows[0]
	if row.What != "Split Account ‘1234 5678’ off ‘AE-20417’" || row.Documents != 1 || row.Who == "" || row.Undo != "" {
		t.Errorf("Activity says %+v", row)
	}
	e.ok(t, 400, "POST", "/api/changes/"+row.ID+"/undo", "")

	history := func() []api.HistoryEntry {
		return decodeInto[api.DocumentResponse](t, e.call(e.Alex, "GET", fmt.Sprintf("/api/documents/%d", e.AlexDoc), nil)).History
	}
	if h := history()[0]; h.What != "Its Account was split off another" || h.CanUndo {
		t.Errorf("history says %+v", h)
	}
	e.exec(t, `UPDATE attributes SET enabled = 0 WHERE key = 'account'`)
	if h := history(); len(h) != 0 {
		t.Errorf("with the attribute off, history says %+v", h)
	}
}
