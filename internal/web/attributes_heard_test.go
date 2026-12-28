package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestTheKeyOfAnUnheardAttributeIsAnsweredAsAnUnknownOne(t *testing.T) {
	e := newAttrEnv(t)
	limit := func(name, kind string, col int64) string {
		key := e.add(t, name, kind)
		e.ok(t, 200, "PATCH", "/api/attributes/"+key, fmt.Sprintf(`{"everywhere":false,"collections":[%d]}`, col))
		return key
	}
	hidden := limit("Secret thing", "one", e.AlexCol)
	dated := limit("Secret day", "date", e.AlexCol)
	heard := limit("Colour", "one", e.SamCol)
	sam := func(path string) (int, string) {
		w := e.call(e.Sam, "GET", path, nil)
		return w.Code, w.Body.String()
	}
	unfiltered := func(query string) bool {
		t.Helper()
		code, body := sam("/api/documents?" + query)
		return code == 200 && strings.Contains(body, fmt.Sprintf(`"id":%d,`, e.SamDoc))
	}

	if code, body := sam("/api/values/" + hidden); code != 404 {
		t.Errorf("values of a hidden attribute: %d %s", code, body)
	}
	for _, query := range []string{hidden + "=1", dated + ".from=2026-01-01", dated + ".from=nonsense"} {
		if !unfiltered(query) {
			t.Errorf("the filter %s of a hidden attribute was read", query)
		}
	}
	// One that applies to what Sam sees works before it has any value.
	if code, body := sam("/api/values/" + heard); code != 200 {
		t.Errorf("values of an attribute Sam hears of: %d %s", code, body)
	}
	if unfiltered(heard + "=1") {
		t.Error("the filter of an attribute Sam hears of was ignored")
	}
}

func TestAnAttributesRuleIsNotSaidToWhomMayNotManageSettings(t *testing.T) {
	e := newAttrEnv(t)
	key := e.add(t, "Colour", "one")
	lines := func(user int64) map[string]string {
		t.Helper()
		got := map[string]string{}
		for _, a := range decodeInto[api.MeResponse](t, e.call(user, "GET", "/api/me", nil)).Attributes {
			got[a.Key], got[a.Builtin] = a.Line, a.Line
		}
		return got
	}

	sam := lines(e.Sam)
	if line, heard := sam[key]; !heard || line != "" {
		t.Errorf("without the permission: heard %t, line %q, want heard with none", heard, line)
	}
	if sam["type"] == "" {
		t.Error("without the permission: an attribute lost the line of its own")
	}
	if got := lines(e.Alex)[key]; got != "The Colour of it." {
		t.Errorf("with the permission: line %q, want the start of the rule", got)
	}
}
