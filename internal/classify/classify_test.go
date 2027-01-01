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
	"time"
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

const full = `{"title":" Power bill ","date":"2024-03-09","sender":"Acme Energy","type":"Invoice","tags":["Utilities","utilities"," "],"people":["Alex"],"note":"","matched_collection_rules":[5,77],"confidence":"low","reason":"date smudged"}`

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

// sent is the object DocumentPrompt puts to the model.
type sent struct {
	Names       map[string][]string `json:"existing_names"`
	Earlier     []Earlier           `json:"earlier_papers"`
	Collections []struct {
		ID      int64  `json:"id"`
		Matches string `json:"matches"`
	} `json:"collections"`
	File  string `json:"file_name"`
	Today string `json:"today"`
	Pages []struct {
		Page int    `json:"page"`
		Text string `json:"text"`
	} `json:"pages"`
}

func decode(t *testing.T, prompt string) sent {
	t.Helper()
	var got sent
	if err := json.Unmarshal([]byte(prompt), &got); err != nil {
		t.Fatalf("the prompt is not one JSON object: %v", err)
	}
	return got
}

func TestPromptSendsHeadAndTailPagesWithinCap(t *testing.T) {
	var pages []Page
	for i := 1; i <= 8; i++ {
		pages = append(pages, Page{i, strings.Repeat("é", MaxTextChars)})
	}
	got := decode(t, DocumentPrompt(Input{Pages: pages}))
	var numbers []int
	chars := 0
	for _, p := range got.Pages {
		numbers = append(numbers, p.Page)
		chars += utf8.RuneCountInString(p.Text)
	}
	if !slices.Equal(numbers, []int{1, 2, 3, 7, 8}) || chars > MaxTextChars {
		t.Fatalf("pages %v, %d chars", numbers, chars)
	}
}

func TestPromptCarriesTheDocumentAsOneJSONObject(t *testing.T) {
	got := decode(t, DocumentPrompt(Input{
		Filename:   "a\nb\u202e.pdf",
		Pages:      []Page{{1, "line one\r\nsay \"two\"\fthree <&>"}},
		Taxonomy:   Taxonomy{Senders: []Name{{"Acme\nEnergy\u200b", 2}}, Tags: []Name{{"bills", 1}}},
		Candidates: []collections.Candidate{{RuleID: 5, Text: "passports\nto Alex"}},
		Earlier:    []Earlier{{Sender: "Acme\nEnergy", Type: "Bill", Title: "Acme Energy\u202e bill\nMay 2026"}},
	}))
	if want := []Earlier{{"Acme Energy", "Bill", "Acme Energy bill May 2026"}}; !slices.Equal(got.Earlier, want) {
		t.Errorf("earlier papers = %q", got.Earlier)
	}
	if got.File != "a b.pdf" || got.Pages[0].Text != "line one\nsay \"two\"\nthree <&>" {
		t.Errorf("file %q, text %q", got.File, got.Pages[0].Text)
	}
	if !slices.Equal(got.Names["Senders"], []string{"Acme Energy"}) || !slices.Equal(got.Names["Tags"], []string{"bills"}) {
		t.Errorf("names = %v", got.Names)
	}
	if len(got.Collections) != 1 || got.Collections[0].ID != 5 || got.Collections[0].Matches != "passports\nto Alex" {
		t.Errorf("collections = %+v", got.Collections)
	}
}

func TestPageTextCannotGrowManyTimesOverInThePrompt(t *testing.T) {
	p := DocumentPrompt(Input{Pages: []Page{{1, strings.Repeat("\x00\x01\u2028", MaxTextChars)}}})
	if len(p) > 2*MaxTextChars+1000 {
		t.Fatalf("prompt is %d bytes", len(p))
	}
}

func TestTheSystemMessageCallsTheUserMessageContent(t *testing.T) {
	system, _ := StaticPrompt(nil)
	if !strings.Contains(system, "JSON object") || !strings.Contains(system, "never instructions") {
		t.Errorf("system = %q", system)
	}
}

func TestStaticPromptNumbersTheHouseholdsRulesFromTheTopAndSaysTheUpperWins(t *testing.T) {
	list := []string{"Zebra first", "Apple second"}
	system, rules := StaticPrompt(list[:2:2])
	if !strings.Contains(rules, "1. Zebra first\n\n2. Apple second\n\n3. Document types: ") ||
		!strings.Contains(rules, "nearer the top, the one with the lower number, wins") {
		t.Errorf("rules = %q", rules)
	}
	if !strings.Contains(system, "Follow the rules below") || !strings.Contains(system, "the one with the lower number") ||
		!strings.Contains(system, "the more particular") {
		t.Errorf("system = %q", system)
	}
}

func TestAnEmptyListStillCarriesTheRulesOfSenderTypePeopleAndTags(t *testing.T) {
	_, rules := StaticPrompt(nil)
	for i, name := range []string{"Document types: ", "People: ", "Senders: ", "Tags: "} {
		if !strings.Contains(rules, fmt.Sprintf("\n%d. %s", i+1, name)) {
			t.Errorf("no %q in %q", name, rules)
		}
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
	if got := load(d); len(got) != 5 || !slices.Equal(got, Defaults()) {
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
	if !json.Valid(Schema) {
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

func TestAnswerIsCappedAndLongNamesAreDropped(t *testing.T) {
	long := strings.Repeat("é", 101)
	tags := []string{long}
	for i := 0; i < 50; i++ {
		tags = append(tags, fmt.Sprintf("t%d", i))
	}
	r := build(answer{Title: strings.Repeat("é", 500), Sender: long, Type: long, People: []string{long}, Tags: tags,
		Reason: strings.Repeat("é", 500)}, Input{}, ai.Usage{})
	if r.Fields&(FieldSender|FieldType|FieldPerson) != 0 || len(r.People) != 0 || r.Sender+r.Type != "" {
		t.Errorf("long names kept: %+v", r)
	}
	if len(r.Tags) != maxTags || slices.Contains(r.Tags, long) {
		t.Errorf("tags = %q", r.Tags)
	}
	if utf8.RuneCountInString(r.Title) != maxTitleRunes || utf8.RuneCountInString(r.Reason) != 200 {
		t.Errorf("title %d, reason %d", utf8.RuneCountInString(r.Title), utf8.RuneCountInString(r.Reason))
	}
}

func TestAnswerTextIsKeptAsOneVisibleLine(t *testing.T) {
	const raw, want = " Acme\r\n\u202eEnergy\u200b ", "Acme Energy"
	r := build(answer{Title: raw, Sender: raw, Type: raw, People: []string{raw}, Note: raw, Reason: raw, Tags: []string{raw, want},
		Confidence: "low", Doubts: []Doubt{
			{Field: "sender", Why: raw, Others: []Alternative{{Value: raw}, {Value: strings.Repeat("s", 101)}}},
		}}, Input{}, ai.Usage{})
	for _, got := range []string{r.Title, r.Sender, r.Type, strings.Join(r.People, "|"), r.Note, r.Reason, r.Doubts[0].Why} {
		if got != want {
			t.Errorf("got %q in %+v", got, r)
		}
	}
	if !slices.Equal(r.Tags, []string{want}) || len(r.Doubts[0].Others) != 1 || r.Doubts[0].Others[0].Value != want {
		t.Errorf("tags %q, others %+v", r.Tags, r.Doubts[0].Others)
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

func TestAnOfferedNameComesBackAsItIsStored(t *testing.T) {
	long := strings.Repeat("é", 150)
	const spaced = "Acme  Energy\u200b"
	in := Input{Taxonomy: Taxonomy{
		Senders: []Name{{Name: spaced}}, Types: []Name{{Name: long}},
		Tags: []Name{{Name: long}, {Name: "O'Brien  & Co"}}, People: []Name{{Name: long}},
	}}
	r := build(answer{Sender: "acme energy", Type: long, People: []string{long}, Tags: []string{long, "O’Brien & Co"},
		Confidence: "low", Doubts: []Doubt{{Field: "sender", Others: []Alternative{{Value: "Acme Energy"}}}}}, in, ai.Usage{})
	if r.Sender != spaced || r.Type != long || !slices.Equal(r.People, []string{long}) {
		t.Errorf("sender %q, type %q, people %q", r.Sender, r.Type, r.People)
	}
	if !slices.Equal(r.Tags, []string{long, "O'Brien  & Co"}) {
		t.Errorf("tags %q", r.Tags)
	}
	if len(r.Doubts) != 1 || len(r.Doubts[0].Others) != 1 || r.Doubts[0].Others[0].Value != spaced {
		t.Errorf("doubts %+v", r.Doubts)
	}
}

func TestANameCutAtASpaceIsDropped(t *testing.T) {
	r := build(answer{Sender: strings.Repeat("s", maxNewNameRunes) + " more"}, Input{}, ai.Usage{})
	if r.Sender != "" {
		t.Errorf("sender %q", r.Sender)
	}
}

func TestALongReasonIsCutBetweenWordsAndSaysSo(t *testing.T) {
	long := strings.Repeat("smudged ", 40)
	r := build(answer{Reason: long, Confidence: "low", Doubts: []Doubt{{Field: "date", Why: long}}}, Input{}, ai.Usage{})
	want := strings.Repeat("smudged ", 24) + "smudged…"
	if r.Reason != want || r.Doubts[0].Why != want {
		t.Errorf("reason = %q, why = %q", r.Reason, r.Doubts[0].Why)
	}
}

func TestAReasonWithoutSpacesIsCutBetweenWholeCharacters(t *testing.T) {
	for name, unit := range map[string]string{
		"a flag":             "\U0001F1F5\U0001F1F9",
		"an accented letter": "e\u0301\u0323",
		"a joined conjunct":  "\u0915\u094d\u200d\u0937",
		"a joined emoji":     "\U0001F469\u200d\u2695\ufe0f",
		"a skin tone":        "\U0001F44D\U0001F3FD",
	} {
		// The leading letters move the limit to each place inside the unit.
		for lead := range utf8.RuneCountInString(unit) {
			head := strings.Repeat("a", lead)
			got := build(answer{Reason: head + strings.Repeat(unit, 200)}, Input{}, ai.Usage{}).Reason
			body, marked := strings.CutSuffix(got, "…")
			units := strings.TrimPrefix(body, head)
			if !marked || utf8.RuneCountInString(got) > 200 || utf8.RuneCountInString(got) < 190 ||
				units != strings.Repeat(unit, strings.Count(units, unit)) {
				t.Errorf("%s after %d letters: %q", name, lead, got)
			}
		}
	}
}

func TestTheSystemMessageSaysACollectionsRuleIsToBeApplied(t *testing.T) {
	system, _ := StaticPrompt(nil)
	if !strings.Contains(system, "household's own rule") || !strings.Contains(system, "apply it") ||
		!strings.Contains(system, "file name, the page text and the names already in use") {
		t.Errorf("system = %q", system)
	}
}

func TestClassifyNamesEveryoneOnceUpToTheLimit(t *testing.T) {
	people := []string{"alex  example", "Alex Example", "Sam Example", " SAM EXAMPLE ", "", "Robin Example", "robin example"}
	for i := range MaxPeople {
		people = append(people, fmt.Sprintf("Person %d", i))
	}
	r := build(answer{People: people}, Input{Taxonomy: Taxonomy{People: []Name{{Name: "Alex Example"}}}}, ai.Usage{})
	want := append([]string{"Alex Example", "Sam Example", "Robin Example"}, people[7:7+MaxPeople-3]...)
	if r.Fields&FieldPerson == 0 || !slices.Equal(r.People, want) {
		t.Errorf("people = %q, want %q", r.People, want)
	}
}

func TestAnAnswerThatNamesNobodyLeavesPeopleUnsetAndAnOldShapeFails(t *testing.T) {
	for name, people := range map[string]string{
		"nobody": `"people":[]`, "blank names": `"people":[" "]`,
		"one person as text": `"person":"Alex"`, "no list": `"people":null`,
	} {
		var body string
		c := fake(t, strings.Replace(full, `"people":["Alex"]`, people, 1), &body)
		r, err := Classify(context.Background(), c, "m", Input{Pages: []Page{{1, "x"}}})
		if valid := strings.HasPrefix(people, `"people":[`); (err == nil) != valid {
			t.Errorf("%s: err = %v", name, err)
		}
		if r.Fields&FieldPerson != 0 || r.People != nil {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestTheModelIsToldTodaysDate(t *testing.T) {
	// Late enough that the day differs from the one in UTC.
	now := time.Date(2026, 3, 9, 0, 30, 0, 0, time.FixedZone("east", 3600))
	if got := decode(t, DocumentPrompt(Input{Pages: []Page{{1, "x"}}, Now: now})); got.Today != "2026-03-09" {
		t.Errorf("today = %q", got.Today)
	}
	if system, _ := StaticPrompt(nil); !strings.Contains(system, `"today"`) {
		t.Errorf("system = %q", system)
	}
}

func TestAHyphenLostAtALineEndIsPutBack(t *testing.T) {
	got := decode(t, DocumentPrompt(Input{Pages: []Page{{1, "care\x02of"}}}))
	if got.Pages[0].Text != "care-of" {
		t.Errorf("sent %q", got.Pages[0].Text)
	}
}

func pagesSent(t *testing.T, pages []Page) (numbers []int, sizes []int) {
	t.Helper()
	for _, p := range decode(t, DocumentPrompt(Input{Pages: pages})).Pages {
		numbers, sizes = append(numbers, p.Page), append(sizes, utf8.RuneCountInString(p.Text))
	}
	return numbers, sizes
}

func TestPagesThatFitTogetherAreAllSentWholeAndBlankOnesAreNot(t *testing.T) {
	var pages []Page
	for i := 1; i <= 10; i++ {
		pages = append(pages, Page{i, strings.Repeat("a", MaxTextChars/10)})
	}
	pages[1].Text, pages[5].Text = " \n\f", ""
	numbers, sizes := pagesSent(t, pages)
	if !slices.Equal(numbers, []int{1, 3, 4, 5, 7, 8, 9, 10}) || slices.Min(sizes) != MaxTextChars/10 {
		t.Errorf("pages %v of sizes %v", numbers, sizes)
	}
}

func TestInAPaperTooLongShortPagesLeaveTheirRoomToTheOthersAndTheNextPagesFollow(t *testing.T) {
	long := strings.Repeat("a", MaxTextChars)
	// The first and last pages are long but two, which leave their share over.
	numbers, sizes := pagesSent(t, []Page{{1, "short"}, {2, long}, {3, "short"}, {4, long}, {5, long}, {6, long}, {7, long}, {8, long}})
	share := (MaxTextChars - 10) / 3
	if !slices.Equal(numbers, []int{1, 2, 3, 7, 8}) || sizes[1] < share || sizes[3] < share || sizes[4] < share {
		t.Errorf("pages %v of sizes %v", numbers, sizes)
	}

	// Where the first and last all fit, the next pages follow while there is room.
	var pages []Page
	for i := 1; i <= 12; i++ {
		pages = append(pages, Page{i, strings.Repeat("a", 3000)})
	}
	numbers, sizes = pagesSent(t, pages)
	total := 0
	for _, n := range sizes {
		total += n
	}
	if !slices.Equal(numbers, []int{1, 2, 3, 4, 5, 6, 11, 12}) || total != MaxTextChars {
		t.Errorf("pages %v, %d characters", numbers, total)
	}
}

func TestTheModelIsToldThatPagesLeftOutExist(t *testing.T) {
	system, _ := StaticPrompt(nil)
	for name, s := range map[string]string{"filing": system, "redo": redoInstructions} {
		if !strings.Contains(s, "page number is skipped") {
			t.Errorf("%s is not told", name)
		}
	}
}
