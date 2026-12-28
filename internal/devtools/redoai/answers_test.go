package redoai

import (
	"encoding/json"
	"strings"
	"testing"
)

// openAI is a request body as OpenAI is sent it.
func openAI(instructions, user, properties string) []byte {
	in, _ := json.Marshal([]speech{{Content: []part{{user}}}})
	head, _ := json.Marshal(instructions)
	return []byte(`{"instructions":` + string(head) + `,"input":` + string(in) + `,"text":{"format":{"schema":{"properties":` + properties + `}}}}`)
}

func answered(t *testing.T, body []byte) string {
	t.Helper()
	got, ok := Answer(body)
	if !ok {
		t.Fatalf("not recognised: %s", body)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOtherRequestsAreLeftToTheStandIn(t *testing.T) {
	t.Parallel()
	for _, user := range []string{
		`{"file_name":"a.pdf","pages":[{"number":1,"text":"x"}]}`,
		`{"rule_to_check":"x","list":"rules","rules":["y"]}`,
		`plain words`,
	} {
		if got, ok := Answer(openAI("", user, `{}`)); ok {
			t.Errorf("%s answered with %v", user, got)
		}
	}
}

func TestTheScopeNamesOnlyWhatARuleTouches(t *testing.T) {
	t.Parallel()
	const details = `"details":[{"key":"title"},{"key":"date"},{"key":"tag"},{"key":"note"}]`
	for rule, want := range map[string]string{
		"Always write in British English": `{"details":["title","tag","note"],"needs_text":false}`,
		"Remind me when a bill is due":    `{"details":[],"needs_text":false}`,
		"Keep titles short":               `{"details":["title","tag"],"needs_text":true}`,
	} {
		if got := answered(t, openAI("", `{"rules":["`+rule+`"],`+details+`}`, `{}`)); got != want {
			t.Errorf("%s: %s", rule, got)
		}
	}
}

const redoForm = `{"change":{"type":"array","items":{"type":"string","enum":["title","tag","amount"]}},
	"title":{"type":"string"},"tags":{"type":"array"},"amount":{"type":"object","properties":{"figure":{},"currency":{}}},
	"unsure":{"type":"array"}}`

func TestARedoChangesAmericanSpellingsAndShortensOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	const user = `{"file_name":"a.pdf","current":{"title":"Jewelry valuation for the insurer","tag":["Fitness center","home"],"amount":{"figure":"3","currency":"EUR"}}}`
	// The default rules' own "short plain title" asks for no cut.
	got := answered(t, openAI("Give each document a short plain title.", user, redoForm))
	want := `{"amount":{"currency":"EUR","figure":"3"},"change":["tag","title"],"tags":["Fitness centre","home"],"title":"Jewellery valuation for the insurer","unsure":[]}`
	if got != want {
		t.Errorf("British: %s", got)
	}
	if got := answered(t, openAI("1. Keep titles short.", user, redoForm)); !strings.Contains(got, `"title":"Jewellery valuation for the"`) {
		t.Errorf("short: %s", got)
	}
}

func TestARedoLeavesWhatFollowsTheRuleAlone(t *testing.T) {
	t.Parallel()
	got := answered(t, openAI("", `{"current":{"title":"Water bill"}}`, redoForm))
	want := `{"amount":{"currency":"","figure":""},"change":[],"tags":[],"title":"Water bill","unsure":[]}`
	if got != want {
		t.Errorf("%s", got)
	}
}

func TestEachRequestOfTheDrawingsGetsItsSuggestion(t *testing.T) {
	t.Parallel()
	const known = `"attributes":[{"key":"type","name":"Type","kind":"one","rule":"Pick one type.","state":"on"},
		{"key":"due","name":"Due","kind":"date","rule":"d","state":"off"},{"key":"origin","name":"Origin","kind":"one","rule":"","state":"off"}]`
	for _, tc := range []struct{ request, asked, mayAsk, want string }{
		{"Add their country of issue", `[]`, "true", `"do":"add","key":"","name":"Country of issue","kind":"one"`},
		{"Say when bills are due", `[]`, "true", `"do":"turn_on","key":"due","name":"Due"`},
		{"Call bills an Invoice", `[]`, "true", `"do":"change","key":"type","name":"Type","kind":"one","rule":"Pick one type. Call every bill an Invoice."`},
		{"Digital or scanned?", `[]`, "true", `"do":"turn_on","key":"origin"`},
		{"Always write in British English", `[]`, "true", `"do":"none","key":"","name":"","kind":"","rule":""},"instruction":"Write titles`},
		{"Remind me to pay", `[]`, "true", `"cannot":"Archive can’t send reminders.`},
		{"Sort out the car stuff", `[]`, "true", `"question":"What would help you most with the car documents?","answers":["Say which car each one is about","Give them all the same tag"],"attribute":{"do":"none"`},
		{"Sort out the car stuff", `[{"answer":"Say which car each one is about"}]`, "true", `"name":"Car"`},
		{"Sort out the car stuff", `[{"answer":"Give them all the same tag"}]`, "true", `"do":"none","key":"","name":"","kind":"","rule":""},"instruction":"Tag every`},
		{"Sort out the car stuff", `[]`, "false", `"instruction":"Tag every`},
		{"File boats under Boats", `[]`, "true", `"instruction":"File boats under Boats."`},
	} {
		user := `{"request":"` + tc.request + `","asked":` + tc.asked + `,"may_ask":` + tc.mayAsk + `,` + known + `,"instructions":[]}`
		if got := answered(t, openAI("", user, `{}`)); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %s", tc.request, got)
		}
	}
}

func TestAnAnthropicRequestIsReadToo(t *testing.T) {
	t.Parallel()
	body := []byte(`{"system":[{"text":"Keep titles short."}],"messages":[{"content":[{"type":"text","text":"{\"current\":{\"title\":\"one two three four five\"}}"}]}],
		"output_config":{"format":{"schema":{"properties":{"change":{"items":{"enum":["title"]}},"title":{"type":"string"}}}}}}`)
	if got := answered(t, body); got != `{"change":["title"],"title":"one two three four","unsure":[]}` {
		t.Errorf("%s", got)
	}
}
