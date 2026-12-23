package classify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/db"
)

func fake(t *testing.T, answer string, body *string) *ai.Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*body = string(b)
		text, _ := json.Marshal(answer)
		_, _ = io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":`+string(text)+`}]}`)
	}))
	t.Cleanup(s.Close)
	return ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL(s.URL))
}

const full = `{"title":" Power bill ","date":"2024-03-09","sender":"Acme Energy","type":"Invoice","tags":["Utilities","utilities"," "],"person":"Alex","note":"","matched_collection_rules":[5,77],"confidence":"low","reason":"date smudged"}`

func TestClassifyKeepsPersonSetFields(t *testing.T) {
	var body string
	c := fake(t, full, &body)
	in := Input{
		Pages:       []Page{{1, "text"}},
		SetByPerson: FieldTitle | FieldSender | FieldCollection,
		Candidates:  []collections.Candidate{{RuleID: 5, Text: "passports to Alex"}},
	}
	r, err := Classify(context.Background(), c, "m", in)
	if err != nil {
		t.Fatal(err)
	}
	if r.Fields&(FieldTitle|FieldSender|FieldCollection) != 0 || r.Title != "" || r.Sender != "" || r.MatchedRules != nil {
		t.Fatalf("locked fields leaked: %+v", r)
	}
	if r.Fields != FieldDate|FieldType|FieldTags|FieldPerson || r.Date != "2024-03-09" || len(r.Tags) != 1 {
		t.Fatalf("got %+v", r)
	}
	if !r.NeedsLook || r.Reason != "date smudged" {
		t.Fatalf("needs look: %+v", r)
	}
	if strings.Contains(body, "passports to Alex") {
		t.Fatal("locked collection rules were still offered")
	}
}

func TestClassifyDropsUnofferedRulesAndBadDate(t *testing.T) {
	var body string
	c := fake(t, strings.Replace(full, "2024-03-09", "March", 1), &body)
	r, err := Classify(context.Background(), c, "m", Input{
		Pages:      []Page{{1, "x"}},
		Candidates: []collections.Candidate{{RuleID: 5, Text: "r"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Fields&FieldDate != 0 || r.Date != "" {
		t.Fatalf("bad date kept: %+v", r)
	}
	if len(r.MatchedRules) != 1 || r.MatchedRules[0] != 5 || r.Title != "Power bill" {
		t.Fatalf("got %+v", r)
	}
}

func TestPromptSendsHeadAndTailPagesWithinCap(t *testing.T) {
	var pages []Page
	for i := 1; i <= 8; i++ {
		pages = append(pages, Page{i, strings.Repeat("é", MaxTextChars)})
	}
	p := DocumentPrompt(Input{Pages: pages, Taxonomy: Taxonomy{Senders: []Name{{"Acme Energy", 1}}}})
	for _, n := range []string{"page 1 ", "page 3 ", "page 7 ", "page 8 "} {
		if !strings.Contains(p, n) {
			t.Fatalf("missing %s", n)
		}
	}
	if strings.Contains(p, "page 4 ") || strings.Contains(p, "page 6 ") || !strings.Contains(p, "Acme Energy") {
		t.Fatal("wrong pages or taxonomy")
	}
	if n := strings.Count(p, "é"); n > MaxTextChars {
		t.Fatalf("%d chars over cap", n)
	}
}

func TestStaticPromptNumbersTheRulesInOrderAndSaysTheLaterWins(t *testing.T) {
	system, rules := StaticPrompt([]string{"Zebra first", "Apple second"})
	if !strings.Contains(rules, "1. Zebra first\n\n2. Apple second\n") || !strings.Contains(rules, "later one in the list wins") {
		t.Errorf("rules = %q", rules)
	}
	if !strings.Contains(system, "Follow the rules below") {
		t.Errorf("system = %q", system)
	}
}

func TestStaticPromptWithoutRulesPointsAtNone(t *testing.T) {
	system, rules := StaticPrompt(nil)
	if rules != "" || strings.Contains(system, "rules") || !strings.Contains(system, "never invent one") {
		t.Errorf("system = %q, rules = %q", system, rules)
	}
}

func TestANewInstallListsTheDefaultsAndAnEmptiedListStaysEmpty(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.db")
	open := func() *db.DB {
		d, err := db.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	load := func(d *db.DB) []string {
		got, err := Load(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	d := open()
	// The migration's wording is fixed: should a file in rules/ be reworded, expect the old words here.
	if got := load(d); len(got) != 8 || !slices.Equal(got, Defaults()) {
		t.Errorf("new install = %q, want %q", got, Defaults())
	}
	if _, err := d.W.Exec(`DELETE FROM classification_rules`); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d = open()
	t.Cleanup(func() { _ = d.Close() })
	if got := load(d); len(got) != 0 {
		t.Errorf("after reopening = %q", got)
	}
}

func TestSchemaIsValidJSON(t *testing.T) {
	if !json.Valid(schema) {
		t.Fatal("schema")
	}
}

func TestPromptKeepsMostUsedNamesWithinCaps(t *testing.T) {
	var tags []Name
	for i := 0; i < 10000; i++ {
		tags = append(tags, Name{Name: fmt.Sprintf("tag%05d", i), Uses: i})
	}
	p := DocumentPrompt(Input{Pages: []Page{{1, "x"}}, Taxonomy: Taxonomy{Tags: tags}})
	if len(p) > maxCharsPerKind+1000 {
		t.Fatalf("prompt is %d bytes", len(p))
	}
	if n := strings.Count(p, "tag"); n > maxNamesPerKind {
		t.Fatalf("%d names sent", n)
	}
	if !strings.Contains(p, "tag09999") || strings.Contains(p, "tag00000") {
		t.Fatal("most used names not kept first")
	}
}

func TestAnswerIsCappedAndNamesTrimmed(t *testing.T) {
	var tags []string
	for i := 0; i < 50; i++ {
		tags = append(tags, fmt.Sprintf("t%d", i))
	}
	tags = append([]string{strings.Repeat("é", 500)}, tags...)
	r := build(answer{Title: "T", Sender: strings.Repeat("s", 500), Tags: tags}, Input{}, ai.Usage{})
	if len(r.Tags) != maxTags {
		t.Fatalf("%d tags", len(r.Tags))
	}
	for _, tg := range r.Tags {
		if utf8.RuneCountInString(tg) > maxNameRunes {
			t.Fatal("long tag kept")
		}
	}
	if utf8.RuneCountInString(r.Sender) != maxNameRunes {
		t.Fatal("sender not trimmed")
	}
}

func TestDoubtsAreKeptOnlyForWhatIsStillOpen(t *testing.T) {
	a := answer{Confidence: "low", Doubts: []Doubt{
		{Field: "date", Why: "two dates", Others: []Alternative{{Value: "not a date"}, {Value: "2024-03-09"}}},
		{Field: "sender", Why: "a person set it"},
		{Field: "date", Why: "again"},
		{Field: "amount", Why: "no such field"},
	}}
	got := build(a, Input{SetByPerson: FieldSender}, ai.Usage{}).Doubts
	if len(got) != 1 || got[0].Field != "date" || len(got[0].Others) != 1 || got[0].Others[0].Value != "2024-03-09" {
		t.Errorf("doubts = %+v", got)
	}
	a.Confidence = "high"
	if got := build(a, Input{}, ai.Usage{}).Doubts; got != nil {
		t.Errorf("doubts on a sure reading: %+v", got)
	}
}
