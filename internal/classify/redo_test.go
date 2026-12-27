package classify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
)

func TestAFillSentByHandIsByteForByteWhatClassifySends(t *testing.T) {
	var bodies []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		_, _ = io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":"{\"a14\":[],\"confidence\":\"high\",\"doubts\":[]}"}]}`)
	}))
	t.Cleanup(s.Close)
	c := ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL(s.URL))
	in := Input{Attributes: household(), Only: "a14", Filename: "a.pdf", Pages: []Page{{1, "Chess club"}}, Rules: []string{"A rule."}}
	if _, err := Classify(context.Background(), c, "m", in); err != nil {
		t.Fatal(err)
	}
	a := FillAsk(in)
	if _, _, err := c.Classify(context.Background(), "m", a.System, a.Rules, a.User, a.Schema); err != nil {
		t.Fatal(err)
	}
	if bodies[0] != bodies[1] || strings.Contains(a.User, "current") {
		t.Errorf("sent\n%s\nand\n%s", bodies[0], bodies[1])
	}
}

func filedInput() Input {
	return Input{
		Attributes: household(), Filename: "secret-file.pdf", Now: time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC),
		Pages:    []Page{{1, "Fitness center\nInvoice INV-77\nTotal 25.00 EUR"}},
		Names:    map[string][]Name{"tag": {{"Fitness center", 3}}, "sender": {{"Acme Energy", 1}}},
		KnownIDs: map[string][]string{"account": {"AC-1"}},
		Rules:    []string{"Always write in British English."},
	}
}

func userOf(t *testing.T, a ai.Ask) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(a.User), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestARedoWithoutTextSendsOnlyTheDayAndTheValuesInScope(t *testing.T) {
	r := Redo{Check: []string{"Always write in British English."}, Details: []string{"title", "tag"},
		Current: map[string]any{"title": "Center", "tag": []string{"Fitness center"}, "sender": "Acme Energy"}}
	got := userOf(t, RedoAsk(filedInput(), r))
	want := map[string]any{"today": "2026-05-04", "current": map[string]any{"title": "Center", "tag": []any{"Fitness center"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("user = %v", got)
	}
}

func TestARedoWithTextSendsTheDocumentAndOnlyTheNamesInScope(t *testing.T) {
	in := filedInput()
	r := Redo{Details: []string{"tag"}, Text: true, Current: map[string]any{}}
	got := userOf(t, RedoAsk(in, r))
	if got["file_name"] != "secret-file.pdf" || got["pages"] == nil || got["current"] == nil || got["known_ids"] != nil {
		t.Errorf("user = %v", got)
	}
	if names := got["existing_names"]; !reflect.DeepEqual(names, map[string]any{"tags": []any{"Fitness center"}}) {
		t.Errorf("names = %v", names)
	}
}

func TestARedoAsksForTheDetailsInScopeAndTheirRulesAlone(t *testing.T) {
	a := RedoAsk(filedInput(), Redo{Check: []string{"Spell it so."}, Details: []string{"title", "tag", "origin"}})
	var form formSchema
	if err := json.Unmarshal(a.Schema, &form); err != nil {
		t.Fatal(err)
	}
	strict(t, "form", form)
	if want := []string{"change", "title", "tags", "unsure"}; !slices.Equal(form.Required, want) {
		t.Errorf("required %v", form.Required)
	}
	for _, list := range []string{"change", "unsure"} {
		if got := form.Properties[list].Items.Enum; !slices.Equal(got, []string{"title", "tag"}) {
			t.Errorf("%s: %v", list, got)
		}
	}
	for _, want := range []string{"1. Always write in British English.", "- Spell it so.", "\ntags (Tags;"} {
		if !strings.Contains(a.Rules, want) {
			t.Errorf("no %q in %q", want, a.Rules)
		}
	}
	if strings.Contains(a.Rules, "\nsender (") {
		t.Errorf("a rule out of scope was sent: %q", a.Rules)
	}
}

func TestARedoChangesOnlyWhatPassesFilingsCleaning(t *testing.T) {
	in := filedInput()
	r := Redo{Details: []string{"title", "date", "sender", "type", "tag", "note", "account", "amount", "number", "due"}, Text: true}
	answer := func(change []string, unsure []string, values map[string]any) string {
		m := map[string]any{"change": change, "unsure": unsure}
		for k, v := range values {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	for _, c := range []struct {
		name   string
		key    string
		prop   string
		value  any
		want   *Changed
		unsure bool
	}{
		{name: "title", key: "title", value: " Fitness\ncentre ", want: &Changed{Title: "Fitness centre"}},
		{name: "title never emptied", key: "title", value: "  "},
		{name: "date", key: "date", value: "2026-03-01", want: &Changed{Date: "2026-03-01"}},
		{name: "date never emptied", key: "date", value: ""},
		{name: "implausible date", key: "date", value: "01/03/2026"},
		{name: "unsure", key: "title", value: "Other", unsure: true},
		{name: "name in another spelling", key: "tag", prop: "tags", value: []string{"Fitness centre"}, want: &Changed{Value: Value{Names: []string{"Fitness centre"}}}},
		{name: "stored name", key: "tag", prop: "tags", value: []string{"fitness center"}, want: &Changed{Value: Value{Names: []string{"Fitness center"}}}},
		{name: "no names", key: "tag", prop: "tags", value: []string{}, want: &Changed{Empty: true}},
		{name: "empty name", key: "sender", value: "", want: &Changed{Empty: true}},
		{name: "name too long", key: "type", value: strings.Repeat("x", 150)},
		{name: "ID not printed", key: "account", value: map[string]any{"id": "ZZ-9", "others": []string{}}},
		{name: "no ID", key: "account", value: map[string]any{"id": "", "others": []string{}}, want: &Changed{Empty: true}},
		{name: "amount not printed", key: "amount", value: map[string]any{"figure": "99.00", "currency": "EUR"}},
		{name: "no amount", key: "amount", value: map[string]any{"figure": "", "currency": ""}, want: &Changed{Empty: true}},
		{name: "number not printed", key: "number", value: "INV-99"},
		{name: "bad due date", key: "due", value: "soon"},
		{name: "not in scope", key: "person", prop: "people", value: []string{"Alex"}},
	} {
		prop := c.prop
		if prop == "" {
			prop = c.key
		}
		unsure := []string{}
		if c.unsure {
			unsure = append(unsure, c.key)
		}
		got, err := ReadRedo(in, r, json.RawMessage(answer([]string{c.key}, unsure, map[string]any{prop: c.value})))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		want := map[string]Changed{}
		if c.want != nil {
			want[c.key] = *c.want
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, want)
		}
	}
}

func TestARedoIgnoresAValueNotListedAsAChangeOrNotInScope(t *testing.T) {
	for _, raw := range []string{`{"change":[],"tags":["Other"],"unsure":[]}`, `{"change":["title"],"title":"Other","unsure":[]}`} {
		got, err := ReadRedo(filedInput(), Redo{Details: []string{"tag"}}, json.RawMessage(raw))
		if err != nil || len(got) != 0 {
			t.Errorf("%s: %v, %v", raw, got, err)
		}
	}
}

func TestARedoAnswerInAnotherShapeFails(t *testing.T) {
	for _, raw := range []string{`{}`, `[]`, `{"change":["title"],"unsure":[]}`, `{"change":["title"],"title":3,"unsure":[]}`} {
		if _, err := ReadRedo(filedInput(), Redo{Details: []string{"title"}}, json.RawMessage(raw)); err == nil {
			t.Errorf("%s passed", raw)
		}
	}
}

func TestTheScopeRequestHoldsTheRulesAndTheDetailsThatAreOn(t *testing.T) {
	a := ScopeAsk([]string{"British."}, only(household(), "tag", "origin"))
	want := `{"rules":["British."],"details":[{"key":"title","name":"Title","holds":"text"},{"key":"date","name":"Date","holds":"a date"},{"key":"tag","name":"Tags","holds":"several names"}]}` + "\n"
	if a.User != want {
		t.Errorf("user = %s", a.User)
	}
}

func TestAScopeNeedsTheTextForValuesTheTextMustPrint(t *testing.T) {
	for answer, want := range map[string]Scope{
		`{"details":["tag","title"],"needs_text":false}`:  {Details: []string{"title", "tag"}},
		`{"details":["account"],"needs_text":false}`:      {Details: []string{"account"}, Text: true},
		`{"details":["amount"],"needs_text":false}`:       {Details: []string{"amount"}, Text: true},
		`{"details":["number"],"needs_text":false}`:       {Details: []string{"number"}, Text: true},
		`{"details":["note"],"needs_text":true}`:          {Details: []string{"note"}, Text: true},
		`{"details":["origin","gone"],"needs_text":true}`: {},
	} {
		got, err := ReadScope(household(), json.RawMessage(answer))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", answer, got, err)
		}
	}
	if _, err := ReadScope(household(), json.RawMessage(`{"details":["title"]}`)); err == nil {
		t.Error("an answer without needs_text passed")
	}
}

func TestOriginIsAskedForNowhere(t *testing.T) {
	in := filedInput()
	system, rules := prompt(in)
	a := FillAsk(in)
	for _, s := range []string{system, rules, a.User, string(a.Schema), string(ScopeAsk(nil, household()).Schema)} {
		if strings.Contains(strings.ToLower(s), "origin") {
			t.Errorf("Origin in %s", s)
		}
	}
}

func TestARuleOnSpellingBeatsAnExistingName(t *testing.T) {
	const want = "unless a rule says to write names in another way"
	in := filedInput()
	for _, system := range []string{FillAsk(in).System, RedoAsk(in, Redo{Details: []string{"tag"}}).System} {
		if !strings.Contains(system, want) {
			t.Errorf("not said in %q", system)
		}
	}
}

func TestARedoKeepsAListWholeOrNotAtAll(t *testing.T) {
	nine := []string{"Fitness center", "b", "c", "d", "e", "f", "g", "h", "i"}
	respelt := append([]string{"Fitness centre"}, nine[1:]...)
	for _, c := range []struct {
		name          string
		filed, answer []string
		want          []string // none: what is filed stays
	}{
		{"a long list respelt", nine, respelt, respelt},
		{"a long list grown", nine, append(slices.Clone(respelt), "j"), nil},
		{"more names than a list holds", nine[:3], nine, nil},
		{"one name refused", nine[:2], []string{"b", strings.Repeat("x", 150)}, nil},
		{"two names that became one", []string{"Colour", "Color"}, []string{"Colour", "Colour"}, []string{"Colour"}},
	} {
		raw, _ := json.Marshal(map[string]any{"change": []string{"tag"}, "tags": c.answer, "unsure": []string{}})
		got, err := ReadRedo(filedInput(), Redo{Details: []string{"tag"}, Current: map[string]any{"tag": c.filed}}, raw)
		want := map[string]Changed{}
		if c.want != nil {
			want["tag"] = Changed{Value: Value{Names: c.want}}
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, %v", c.name, got, err)
		}
	}
}
