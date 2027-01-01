package pipeline

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
)

// guessing is an Archive whose details all take the best guess.
func guessing(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, 2)
	e.exec(t, `UPDATE attributes SET unsure = 'guess'`)
	return e
}

// unsureOf is a doubt about field, with what else it could be.
func unsureOf(field string, others ...anID) anID {
	return anID{"field": field, "why": "It is not clear: " + field, "printed": "", "others": append([]anID{}, others...)}
}

func could(value string) anID { return anID{"value": value, "printed": "", "as_likely": false} }

func asLikely(value string) anID { return anID{"value": value, "printed": "", "as_likely": true} }

// guesses are the details of the paper that are a guess now.
func (e *env) guesses(t *testing.T, id int64) string {
	t.Helper()
	u, err := store.ReadUnsure(context.Background(), e.db.R, id)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(u.Guessed, " ")
}

// said is what the latest entry about being unsure recorded, "" for none.
func (e *env) said(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT COALESCE((SELECT new FROM history WHERE document_id = ? AND field = 'unsure' AND user_id IS NULL ORDER BY id DESC LIMIT 1), '')`, id)
}

func note(guessed, empty, sure string) string {
	list := func(keys string) string {
		if keys == "" {
			return "[]"
		}
		return `["` + strings.ReplaceAll(keys, " ", `","`) + `"]`
	}
	return fmt.Sprintf(`{"guessed":%s,"empty":%s,"sure":%s}`, list(guessed), list(empty), list(sure))
}

func (e *env) typeOf(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT coalesce((SELECT name FROM types WHERE id = d.type_id), '') FROM documents d WHERE d.id = ?`, id)
}

func (e *env) people(t *testing.T, id int64) string {
	t.Helper()
	return e.str(t, `SELECT coalesce((SELECT group_concat(name) FROM (SELECT p.name FROM document_people j JOIN people p ON p.id = j.person_id
		WHERE j.document_id = ? ORDER BY p.name)), '')`, id)
}

// doubted files a letter that the model doubts so.
func (e *env) doubted(t *testing.T, text string, doubts ...anID) int64 {
	t.Helper()
	e.fake.set("doubts", append([]anID{}, doubts...))
	return e.file(t, text)
}

func TestAnUnsureTypeIsFiledAsTheLikelierAndTheHistorySaysSo(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.fake.set("confidence", "low")
	e.fake.set("reason", "It is not clear: type")
	id := e.doubted(t, "A letter from Acme Energy", unsureOf("type", could("Reminder")))
	e.status(t, id, "ready")
	if got := e.typeOf(t, id); got != "Bill" {
		t.Errorf("type %q", got)
	}
	if got := e.said(t, id); got != note("type", "", "") || e.guesses(t, id) != "type" {
		t.Errorf("history %s, guesses %q", got, e.guesses(t, id))
	}
	if got := e.str(t, `SELECT set_by_person || ' ' || doubt || ' ' || doubts || reason FROM documents WHERE id = ?`, id); got != "0 0 " {
		t.Errorf("a guess left a mark: %q", got)
	}
}

func TestTwoPeopleAsLikelyAreBothFiled(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		given  []string
		others []anID
		want   string
	}{
		"one given":                      {[]string{"Mia"}, []anID{asLikely("Leo"), could("Sam")}, "Leo,Mia"},
		"none given":                     {nil, []anID{could("Mia"), asLikely("Leo"), could("Sam")}, "Leo,Mia"},
		"more than a question would put": {nil, []anID{asLikely("Mia"), asLikely("Leo"), asLikely("Sam"), asLikely("Alex"), asLikely("Robin")}, "Alex,Leo,Mia,Robin,Sam"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			e.fake.set("people", append([]string{}, c.given...))
			id := e.doubted(t, "A school form for Mia or Leo", unsureOf("person", c.others...))
			e.status(t, id, "ready")
			if got := e.people(t, id); got != c.want || e.guesses(t, id) != "person" {
				t.Errorf("people %q, want %q, guesses %q", got, c.want, e.guesses(t, id))
			}
		})
	}
}

func TestOfTwoSendersAsLikelyOneIsFiled(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.doubted(t, "Acme Energy and Borealis Grid", unsureOf("sender", asLikely("Borealis Grid")))
	e.status(t, id, "ready")
	if got := e.senderOf(t, id); got != "Acme Energy" || e.guesses(t, id) != "sender" {
		t.Errorf("sender %q, guesses %q", got, e.guesses(t, id))
	}
	if got := e.str(t, `SELECT count(*) FROM senders`); got != "1" {
		t.Errorf("%s senders", got)
	}
}

func TestWithNoClueTheDetailIsLeftEmptyAndTheHistorySaysSo(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.fake.set("sender", "")
	id := e.doubted(t, "A leaflet about bread", unsureOf("sender"))
	e.status(t, id, "ready")
	if got := e.senderOf(t, id); got != "" {
		t.Errorf("sender %q", got)
	}
	if got := e.said(t, id); got != note("", "sender", "") || e.guesses(t, id) != "" {
		t.Errorf("history %s", got)
	}
}

func TestADoubtedDetailThatThePaperDoesNotPrintIsSaidToBeLeftEmpty(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	keys := []string{"account", "amount", "number", "expires"}
	e.on(t, keys...)
	var doubts []anID
	for _, key := range keys {
		doubts = append(doubts, unsureOf(key))
	}
	id := e.doubted(t, "A letter", doubts...)
	e.status(t, id, "ready")
	if got := e.said(t, id); got != note("", "amount number expires account", "") {
		t.Errorf("history %s", got)
	}

	// Nothing is said of one a person sets while the model reads, of one that is to
	// be left empty or of one that does not apply.
	number := "INV-7"
	e.fake.duringClassify = func() {
		e.fake.duringClassify = nil
		if _, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{
			Attributes: map[string]api.AttributeChange{"number": {Text: &number}}}); err != nil {
			t.Error(err)
		}
	}
	e.exec(t, `UPDATE attributes SET unsure = 'leave' WHERE key = 'amount'`)
	e.exec(t, `UPDATE attributes SET everywhere = 0 WHERE key = 'expires'`)
	e.fileAgain(t, id)
	if got := e.said(t, id); got != note("", "account", "") || e.held(t, id, "number") != number {
		t.Errorf("filed again: history %s, number %q", got, e.held(t, id, "number"))
	}
}

// The model has no number, and Archive finds the one it knows by itself.
func TestTheKnownAccountAPaperPrintsIsFiledThoughTheModelDoubtsItAndGivesNone(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.on(t, "account")
	e.account(t, "1234 5678")
	id := e.doubted(t, "A letter about 1234 5678", unsureOf("account"))
	e.status(t, id, "ready")
	if got := e.held(t, id, "account"); got != "1234 5678" || e.said(t, id) != "" {
		t.Errorf("account %q, history %s", got, e.said(t, id))
	}
}

func TestADetailGuessedOnceAndWithoutAClueTheNextTimeIsEmptied(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.on(t, "about")
	e.fake.set("about", "The flat")
	id := e.doubted(t, "A letter", unsureOf("sender"), unsureOf("type"), unsureOf("person"), unsureOf("tag"), unsureOf("about"))
	if got := e.guesses(t, id); got != "about person sender tag type" {
		t.Fatalf("guesses %q", got)
	}
	e.fake.set("sender", "")
	e.fake.set("type", "")
	e.fake.set("people", []string{})
	e.fake.set("tags", []string{})
	e.fake.set("about", "")
	e.fileAgain(t, id)
	got := e.senderOf(t, id) + e.typeOf(t, id) + e.people(t, id) + e.held(t, id, "about") +
		e.str(t, `SELECT count(*) FROM document_tags WHERE document_id = ?`, id)
	if got != "0" {
		t.Errorf("still holds %q", got)
	}
	if said := e.said(t, id); said != note("", "sender type person tag about", "") || e.guesses(t, id) != "" {
		t.Errorf("history %s, guesses %q", said, e.guesses(t, id))
	}
}

// without is the model giving nothing for the details it was asked about.
func (e *env) without(keys ...string) {
	for _, key := range keys {
		switch key {
		case "person":
			e.fake.set("people", []string{})
		case "tag":
			e.fake.set("tags", []string{})
		case "amount":
			e.fake.set("amount", anID{"figure": "", "currency": ""})
		default:
			e.fake.set(key, "")
		}
	}
}

func TestFiledAgainAPaperKeepsWhatArchiveWasSureOfWhereTheModelGivesNone(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	keys := []string{"sender", "type", "person", "tag", "amount", "number", "expires"}
	e.on(t, "amount", "number", "expires")
	e.fake.set("amount", anID{"figure": "12.50", "currency": "GBP"})
	e.fake.set("number", "INV-7")
	e.fake.set("expires", "2031-05-05")
	id := e.file(t, "Invoice INV-7 from Acme Energy, £12.50, valid until 5 May 2031")
	holds := func() string {
		return strings.Join([]string{e.senderOf(t, id), e.typeOf(t, id), e.people(t, id),
			e.str(t, `SELECT count(*) FROM document_tags WHERE document_id = ?`, id),
			e.held(t, id, "amount"), e.held(t, id, "number"), e.held(t, id, "expires")}, "|")
	}
	before := holds()
	if slices.Contains(strings.Split(before, "|"), "") || e.guesses(t, id) != "" {
		t.Fatalf("filed with %q, guesses %q", before, e.guesses(t, id))
	}
	e.without(keys...)
	var doubts []anID
	for _, key := range keys {
		doubts = append(doubts, unsureOf(key))
	}
	e.fake.set("doubts", doubts)
	e.fileAgain(t, id)
	e.status(t, id, "ready")
	if got := holds(); got != before {
		t.Errorf("holds %q, want %q", got, before)
	}
	if got := e.said(t, id); got != "" || e.guesses(t, id) != "" {
		t.Errorf("history %s, guesses %q", got, e.guesses(t, id))
	}
}

// accept is the person saying that a waiting paper is right as it is.
func (e *env) accept(t *testing.T, id int64) {
	t.Helper()
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
}

func TestFiledAgainAPaperLosesAValueThatItsLastQuestionLeftOpen(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		accepted   []bool // each time it was asked about
		want, said string
	}{
		"never accepted":                 {[]bool{false}, "", note("", "type", "")},
		"accepted":                       {[]bool{true}, "Bill", ""},
		"accepted before it asked again": {[]bool{true, false}, "", note("", "type", "")},
		"accepted once it asked again":   {[]bool{false, true}, "Bill", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'type'`)
			var id int64
			for n, accepted := range c.accepted {
				if n == 0 {
					id = e.doubted(t, "A letter from Acme Energy", unsureOf("type", could("Reminder")))
				} else {
					e.fileAgain(t, id)
				}
				e.status(t, id, "needs_look")
				if accepted {
					e.accept(t, id)
				}
			}
			e.exec(t, `UPDATE attributes SET unsure = 'guess' WHERE key = 'type'`)
			e.without("type")
			e.fake.set("doubts", []anID{unsureOf("type")})
			e.fileAgain(t, id)
			e.status(t, id, "ready")
			if got := e.typeOf(t, id); got != c.want || e.said(t, id) != c.said {
				t.Errorf("type %q, want %q, history %s", got, c.want, e.said(t, id))
			}
		})
	}
}

// clueless has the model read the paper well, but doubt its sender and type and
// give neither.
func (e *env) clueless() {
	e.fake.set("confidence", "high")
	e.fake.set("unreadable", false)
	e.without("sender", "type")
	e.fake.set("doubts", []anID{unsureOf("sender"), unsureOf("type")})
}

// faint is how the model reads a paper that then waits.
type faint struct {
	poor, unreadable bool // of the whole text
	twoWays, never   bool // of the date
	doubtsType       bool
	askType          bool // doubted, and a person is to say
	askSender        bool // there is none, and a person is to say
	unpaged          bool // a page could not be read
}

func (e *env) faintly(t *testing.T, f faint) int64 {
	t.Helper()
	e.fake.set("confidence", "high")
	if f.poor || f.twoWays {
		e.fake.set("confidence", "low")
	}
	e.fake.set("unreadable", f.unreadable)
	var doubts []anID
	if f.twoWays {
		e.fake.set("date", "2026-03-05")
		doubts = append(doubts, unsureOf("date", could("2026-05-03")))
	}
	if f.never {
		e.fake.set("date", "2026-02-31")
	}
	if f.askType {
		e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'type'`)
	}
	if f.askType || f.doubtsType {
		doubts = append(doubts, unsureOf("type", could("Reminder")))
	}
	if f.askSender {
		e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'sender'`)
		e.without("sender")
	}
	if f.unpaged {
		e.fake.duringClassify = func() {
			e.fake.duringClassify = nil
			e.exec(t, `UPDATE documents SET missed_pages = '[2]'`)
		}
	}
	return e.doubted(t, "Acme Energy, 05/03/2026", doubts...)
}

// clearly files the paper again, with a reading that is good but finds no clue.
func (e *env) clearly(t *testing.T, id int64) {
	t.Helper()
	e.exec(t, `UPDATE attributes SET unsure = 'guess'`)
	e.fake.duringClassify = func() {
		e.fake.duringClassify = nil
		e.exec(t, `UPDATE documents SET missed_pages = '[]'`)
	}
	e.fake.set("date", "2026-02-20")
	e.clueless()
	e.fileAgain(t, id)
	e.status(t, id, "ready")
}

func TestFiledAgainAPaperLosesWhatItsLastReadingLeftUnconfirmed(t *testing.T) {
	t.Parallel()
	const both, sender, none = "Acme Energy Bill", "Acme Energy ", " "
	for name, c := range map[string]struct {
		first faint
		keeps string
	}{
		"unreadable":                                 {faint{unreadable: true}, none},
		"poor":                                       {faint{poor: true}, none},
		"poor in its type":                           {faint{poor: true, doubtsType: true}, sender},
		"a page missing":                             {faint{unpaged: true}, both},
		"no date that can be":                        {faint{never: true}, both},
		"a date that reads two ways":                 {faint{twoWays: true}, both},
		"its type asked":                             {faint{askType: true}, sender},
		"unreadable, in its type too":                {faint{unreadable: true, doubtsType: true}, none},
		"unreadable, a page missing":                 {faint{unreadable: true, unpaged: true}, none},
		"unreadable, no date that can be":            {faint{unreadable: true, never: true}, none},
		"unreadable, a date that reads two ways":     {faint{unreadable: true, twoWays: true}, none},
		"unreadable, its type asked":                 {faint{unreadable: true, askType: true}, none},
		"unreadable, no sender":                      {faint{unreadable: true, askSender: true}, none},
		"unreadable, its type asked, a page gone":    {faint{unreadable: true, askType: true, unpaged: true}, none},
		"poor, a page missing":                       {faint{poor: true, unpaged: true}, none},
		"poor, no date that can be":                  {faint{poor: true, never: true}, none},
		"poor, no sender":                            {faint{poor: true, askSender: true}, none},
		"poor in its type, a page missing":           {faint{poor: true, doubtsType: true, unpaged: true}, sender},
		"poor in its type, no date that can be":      {faint{poor: true, doubtsType: true, never: true}, sender},
		"a date that reads two ways, a page gone":    {faint{twoWays: true, unpaged: true}, both},
		"a date that reads two ways, in its type":    {faint{twoWays: true, doubtsType: true}, sender},
		"a date that reads two ways, its type asked": {faint{twoWays: true, askType: true}, sender},
		"its type asked, a page missing":             {faint{askType: true, unpaged: true}, sender},
		"its type asked, no date that can be":        {faint{askType: true, never: true}, sender},
		"a page missing, no date that can be":        {faint{unpaged: true, never: true}, both},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			id := e.faintly(t, c.first)
			if name != "poor in its type" {
				e.status(t, id, "needs_look")
			}
			e.clearly(t, id)
			if got := e.senderOf(t, id) + " " + e.typeOf(t, id); got != c.keeps {
				t.Errorf("keeps %q, want %q, history %s", got, c.keeps, e.said(t, id))
			}
		})
	}
}

func TestTheHistoryNamesAGuessThatTheNextReadingSaysNothingOfOnceThePaperIsFiled(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		first  faint
		guess  string
		again  []anID // the details that the next reading asks about
		status string
		said   string
	}{
		"the date":                      {faint{twoWays: true}, "date", nil, "ready", note("date", "", "")},
		"the type":                      {faint{askType: true}, "type", nil, "ready", note("type", "", "")},
		"the date, still to settle":     {faint{twoWays: true}, "date", []anID{unsureOf("sender", could("Borealis Grid"))}, "needs_look", ""},
		"the type, no longer kept here": {faint{twoWays: true, doubtsType: true}, "type", nil, "ready", note("", "", "date")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			id := e.faintly(t, c.first)
			e.status(t, id, "needs_look")
			e.exec(t, `UPDATE attributes SET unsure = iif(key = 'sender', 'ask', 'guess')`)
			if strings.HasSuffix(name, "no longer kept here") {
				e.exec(t, `UPDATE attributes SET everywhere = 0 WHERE key = 'type'`)
			}
			e.fake.set("confidence", "high")
			e.without(c.guess)
			e.fake.set("doubts", append([]anID{}, c.again...))
			e.fileAgain(t, id)
			e.status(t, id, c.status)
			if got := e.said(t, id); got != c.said || e.guesses(t, id) != c.guess {
				t.Errorf("history %s, guesses %q", got, e.guesses(t, id))
			}
		})
	}
}

func TestTheHistoryNamesWhatAnUnreadablePaperThatAsksNothingFills(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.file(t, "A letter from Acme Energy")
	own := "Contract"
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{Type: &api.SetRef{Name: own}}); err != nil {
		t.Fatal(err)
	}
	e.fake.set("unreadable", true)
	e.fake.set("sender", "Borealis Grid")
	e.fake.set("doubts", []anID{unsureOf("type", could("Reminder"))})
	e.fileAgain(t, id)
	e.status(t, id, "ready")
	if got := e.said(t, id); got != note("sender", "", "") || e.guesses(t, id) != "sender" {
		t.Errorf("history %s, guesses %q", got, e.guesses(t, id))
	}
}

func TestUndoingWhatAnEarlierFilingSetLeavesItsLineAboutGuesses(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.doubted(t, "A letter from Acme Energy", unsureOf("sender", could("Borealis Grid")))
	e.status(t, id, "ready")
	tag, err := strconv.ParseInt(e.str(t, `SELECT MAX(id) FROM history WHERE document_id = ? AND field = 'tags'`, id), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'type'`)
	e.without("sender")
	e.fake.set("doubts", []anID{unsureOf("type", could("Reminder"))})
	e.fileAgain(t, id)
	e.status(t, id, "needs_look")
	if _, err := store.New(e.db).Undo(context.Background(), e.alex, tag); err != nil {
		t.Fatal(err)
	}
	if n := e.str(t, `SELECT count(*) FROM history WHERE document_id = ? AND field = 'unsure' AND undone_at IS NULL`, id); n != "1" || e.guesses(t, id) != "sender" {
		t.Errorf("%s lines stand, guesses %q", n, e.guesses(t, id))
	}
}

func TestAValueFromAnUnreadablePaperIsAGuessAgainOnceTheNextFilingIsUndone(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.faintly(t, faint{unreadable: true})
	own := "Mine"
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{Note: &own}); err != nil {
		t.Fatal(err)
	}
	e.clearly(t, id)
	if n := e.str(t, `SELECT count(*) FROM document_guessed WHERE document_id = ? AND key = 'note'`, id); n != "0" {
		t.Error("what the person wrote is on record as a guess")
	}
	entry, err := strconv.ParseInt(e.str(t, `SELECT MAX(id) FROM history WHERE document_id = ? AND field = 'sender'`, id), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(e.db).Undo(context.Background(), e.alex, entry); err != nil {
		t.Fatal(err)
	}
	if got := e.senderOf(t, id); got != "Acme Energy" || !strings.Contains(e.guesses(t, id), "sender") {
		t.Errorf("undone: sender %q, guesses %q", got, e.guesses(t, id))
	}
}

func TestAnAnswerAboutOneDetailOfAnUnreadablePaperConfirmsThatOneAlone(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.faintly(t, faint{unreadable: true, askType: true})
	e.accept(t, id)
	if got := e.said(t, id); got != note(e.guesses(t, id), "", "") || !strings.Contains(got, "sender") {
		t.Errorf("accepted, history %s, guesses %q", got, e.guesses(t, id))
	}
	e.clearly(t, id)
	if got := e.senderOf(t, id) + " " + e.typeOf(t, id); got != " Bill" {
		t.Errorf("keeps %q", got)
	}
}

func TestAnUnreadablePaperKeepsWhatWasSureBeforeThatReading(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.file(t, "A letter from Acme Energy")
	e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'type'`)
	e.fake.set("unreadable", true)
	e.fake.set("type", "Contract")
	e.fake.set("doubts", []anID{unsureOf("type")})
	e.fileAgain(t, id)
	e.status(t, id, "needs_look")
	e.clearly(t, id)
	if got := e.senderOf(t, id) + " " + e.typeOf(t, id); got != "Acme Energy " {
		t.Errorf("keeps %q", got)
	}
}

func TestFiledAgainAPaperThatWaitedForSomethingElseKeepsWhatWasSure(t *testing.T) {
	t.Parallel()
	const doubted = `doubts = '[{"field":"type","why":"Two fit"}]'`
	for name, c := range map[string]struct{ waits, want string }{
		"its collection":                  {`step = 'collection', reason = 'Choose a collection', awaiting_rules = 1, ` + doubted, "Acme Energy Bill"},
		"a sender taken off":              {`step = 'sender', reason = 'The sender is missing'`, "Acme Energy Bill"},
		"its date":                        {`step = 'date', reason = 'The date is missing'`, "Acme Energy Bill"},
		"its pages":                       {`step = 'retry', reason = 'Page 2 could not be read', missed_pages = '[2]'`, "Acme Energy Bill"},
		"its pages, the type open":        {`step = 'retry', reason = 'Page 2 could not be read', missed_pages = '[2]', ` + doubted, "Acme Energy "},
		"the AI, once the type was given": {`step = 'retry', reason = 'The AI provider was unavailable', ` + doubted, "Acme Energy Bill"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			id := e.file(t, "A letter from Acme Energy")
			e.exec(t, `UPDATE documents SET status = 'needs_look', `+c.waits+` WHERE id = ?`, id)
			e.clueless()
			e.fileAgain(t, id)
			if got := e.senderOf(t, id) + " " + e.typeOf(t, id); got != c.want || e.guesses(t, id) != "" {
				t.Errorf("holds %q, want %q, guesses %q", got, c.want, e.guesses(t, id))
			}
		})
	}
}

func TestAPoorReadingAfterAnotherMakesNothingSureUntilItIsAccepted(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.fake.set("confidence", "low")
	id := e.doubted(t, "A faint letter from Acme Energy")
	e.fileAgain(t, id)
	e.status(t, id, "needs_look")
	if got := e.said(t, id); got != "" {
		t.Errorf("history %s", got)
	}
	e.accept(t, id)
	e.clueless()
	e.fileAgain(t, id)
	if got := e.senderOf(t, id) + " " + e.typeOf(t, id); got != "Acme Energy Bill" || e.guesses(t, id) != "" {
		t.Errorf("accepted, holds %q, guesses %q", got, e.guesses(t, id))
	}
}

// The account is known only from this paper, so it vouches for nothing.
func TestAnAccountOfAPoorReadingDoesNotConfirmItself(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.on(t, "account")
	e.fake.set("confidence", "low")
	e.fake.set("account", idAnswer("1234 5678"))
	id := e.doubted(t, "A faint letter about 1234 5678")
	e.status(t, id, "needs_look")
	if got := e.held(t, id, "account"); got != "1234 5678" {
		t.Fatalf("account %q", got)
	}
	e.fake.set("confidence", "high")
	e.fake.set("doubts", []anID{unsureOf("account")})
	e.fileAgain(t, id)
	e.status(t, id, "ready")
	if got := e.held(t, id, "account"); got != "1234 5678" || e.guesses(t, id) != "account" {
		t.Errorf("doubted, account %q, guesses %q", got, e.guesses(t, id))
	}
	e.fake.set("doubts", []anID{})
	e.fileAgain(t, id)
	if got := e.held(t, id, "account"); got != "1234 5678" || e.guesses(t, id) != "" {
		t.Errorf("sure, account %q, guesses %q", got, e.guesses(t, id))
	}
}

func TestAMisreadAccountNumberIsLeftEmpty(t *testing.T) {
	t.Parallel()
	for name, wrongID := range map[string]bool{"the model says so": true, "one off a known one": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			e.on(t, "account")
			number := "1234 5679"
			if wrongID {
				// Nothing else speaks against it.
				number = "5555 0001"
			}
			e.account(t, "1234 5678")
			e.fake.set("account", idAnswer(number))
			e.fake.mu.Lock()
			e.fake.ocrText = "Account " + number
			e.fake.mu.Unlock()
			doubt := unsureOf("account")
			doubt["wrong_id"] = wrongID
			e.fake.set("doubts", []anID{doubt})
			id := e.upload(t, "scan.jpg", jpegPhoto())
			e.jobsIdle(t)
			e.status(t, id, "ready")
			if got := e.held(t, id, "account"); got != "" || e.accounts(t) != "1" {
				t.Errorf("account %q of %s", got, e.accounts(t))
			}
			if got := e.said(t, id); got != note("", "account", "") {
				t.Errorf("history %s", got)
			}
		})
	}
}

// twoWay is the doubt about a date printed so that it reads both ways.
func (e *env) twoWay(read, other string) {
	e.fake.set("date", read)
	doubt := unsureOf("date", could(other))
	e.fake.set("doubts", []anID{doubt, unsureOf("type")})
}

func TestADateReadTwoWaysIsAskedOnceForASenderAndTheOtherGuessesStay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := guessing(t)
	e.fake.set("confidence", "low")
	e.fake.set("reason", "Some details are hard to tell")
	e.fake.set("sender", "Borealis Grid")
	e.twoWay("2026-02-04", "2026-04-02")
	first := e.file(t, "Received 04/02/2026 by post, no. 1")
	e.twoWay("2026-03-05", "2026-05-03")
	second := e.file(t, "Received 05/03/2026 by post, no. 2")
	for _, id := range []int64{first, second} {
		e.status(t, id, "needs_look")
		r := e.review(t, id)
		if r.Reason != "It is not clear: date" || len(r.Doubts) != 1 || r.Doubts[0].Field != "date" {
			t.Errorf("document %d waits with %q, asking %+v", id, r.Reason, r.Doubts)
		}
	}
	date := "2026-04-02"
	if _, err := store.New(e.db).Edit(ctx, e.alex, first, api.PatchRequest{Date: &date, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	e.status(t, second, "ready")
	if got := e.str(t, `SELECT doc_date FROM documents WHERE id = ?`, second); got != "2026-05-03" || e.guesses(t, second) != "type" {
		t.Errorf("date %s, guesses %q", got, e.guesses(t, second))
	}

	// A sender that is only a guess takes nothing from the answer.
	e.fake.set("doubts", []anID{unsureOf("date", could("2026-06-08")), unsureOf("sender")})
	e.fake.set("date", "2026-08-06")
	third := e.file(t, "Received 08/06/2026 by post, no. 3")
	e.status(t, third, "needs_look")
}

func TestTheAnswerForASendersDatesServesOneWhoseOtherReadingTheModelLeftOut(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.fake.set("confidence", "low")
	e.fake.set("sender", "Borealis Grid")
	file := func(date, printed string) int64 {
		t.Helper()
		e.fake.set("date", date)
		unsure := unsureOf("date")
		unsure["printed"] = printed
		return e.doubted(t, "Received "+printed+" by post", unsure)
	}
	first, second := file("2026-02-04", "04/02/2026"), file("2026-03-05", "05/03/2026")
	e.status(t, first, "needs_look")
	e.status(t, second, "needs_look")
	date := "2026-04-02"
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, first, api.PatchRequest{Date: &date, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	third := file("2026-06-07", "07/06/2026")
	for id, want := range map[int64]string{second: "2026-05-03", third: "2026-07-06"} {
		e.status(t, id, "ready")
		if got := e.str(t, `SELECT doc_date FROM documents WHERE id = ?`, id); got != want {
			t.Errorf("date %s, want %s", got, want)
		}
	}
}

func TestTheAnswerForASendersDatesServesOneThatMayHaveAThirdDate(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.fake.set("confidence", "low")
	e.fake.set("sender", "Borealis Grid")
	file := func(date, printed string) int64 {
		t.Helper()
		e.fake.set("date", date)
		unsure := unsureOf("date", could("2026-06-15"))
		unsure["printed"] = printed
		return e.doubted(t, "Letter of "+printed+"\nPay by 15 June 2026", unsure)
	}
	first := file("2026-02-04", "04/02/2026")
	e.status(t, first, "needs_look")
	if d := e.review(t, first).Doubts; len(d) != 1 || len(d[0].Others) != 2 || d[0].Others[0].Value != "2026-04-02" || d[0].Others[1].Value != "2026-06-15" {
		t.Errorf("asks %+v", d)
	}
	along := file("2026-03-05", "05/03/2026")
	date := "2026-04-02"
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, first, api.PatchRequest{Date: &date, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{along, file("2026-03-05", "05/03/2026")} {
		e.status(t, id, "ready")
		if got := e.str(t, `SELECT doc_date FROM documents WHERE id = ?`, id); got != "2026-05-03" || e.guesses(t, id) != "date" {
			t.Errorf("date %s, guesses %q", got, e.guesses(t, id))
		}
	}
	// Filed as it is read, its one line names the date beside the other guess.
	e.fake.set("doubts", []anID{unsureOf("date", could("2026-05-03"), could("2026-06-15")), unsureOf("type", could("Reminder"))})
	both := e.file(t, "Letter of 05/03/2026\nPay by 15 June 2026, no. 4")
	e.status(t, both, "ready")
	if got := e.str(t, `SELECT group_concat(new) FROM history WHERE document_id = ? AND field = 'unsure'`, both); got != note("type date", "", "") {
		t.Errorf("history %s", got)
	}
	// A guess, it gives way to a reading that is sure.
	e.fake.set("confidence", "high")
	e.fake.set("date", "2026-06-15")
	e.fake.set("doubts", []anID{})
	e.fileAgain(t, along)
	if got := e.str(t, `SELECT doc_date FROM documents WHERE id = ?`, along); got != "2026-06-15" || e.guesses(t, along) != "" {
		t.Errorf("read again, date %s, guesses %q", got, e.guesses(t, along))
	}
}

func TestADateThatReadsTwoWaysOnASureReadingIsGuessedAndIsNoAnswer(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.doubted(t, "Received 04/02/2024 by post", unsureOf("date", could("2024-04-02")))
	e.status(t, id, "ready")
	if got := e.guesses(t, id); got != "date" {
		t.Errorf("guesses %q", got)
	}
	if got := e.str(t, `SELECT (SELECT count(*) FROM date_answers) || ' ' || set_by_person FROM documents WHERE id = ?`, id); got != "0 0" {
		t.Errorf("answers and marks %q", got)
	}
}

func TestOnlyTheDetailSetToAskIsAsked(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'person'`)
	e.fake.set("confidence", "low")
	id := e.doubted(t, "A letter", unsureOf("person", could("Sam")), unsureOf("type"))
	e.status(t, id, "needs_look")
	if d := e.review(t, id).Doubts; len(d) != 1 || d[0].Field != "person" {
		t.Errorf("asked %+v", d)
	}
	if got := e.guesses(t, id); got != "type" {
		t.Errorf("guesses %q", got)
	}
}

func TestAGuessedAccountDoesNotMakeTheNextOneSure(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.on(t, "account")
	const point, customer = "70012233", "512340981"
	e.fake.set("account", idAnswer(point, customer))
	e.fake.set("doubts", []anID{unsureOf("account")})
	for n := range 2 {
		id := e.file(t, fmt.Sprintf("Bill %d from Acme Energy. Supply point %s Customer %s", n, point, customer))
		e.status(t, id, "ready")
		if got := e.held(t, id, "account"); got != point || e.guesses(t, id) != "account" {
			t.Errorf("bill %d: account %q, guesses %q", n, got, e.guesses(t, id))
		}
	}
	// One number, which the model does not doubt, is no guess.
	e.fake.set("account", idAnswer(point))
	e.fake.set("doubts", []anID{})
	id := e.file(t, "Bill 3 from Acme Energy. Supply point "+point)
	e.status(t, id, "ready")
	if got := e.held(t, id, "account"); got != point || e.guesses(t, id) != "" || e.said(t, id) != "" || e.accounts(t) != "1" {
		t.Errorf("account %q, guesses %q, %s accounts", got, e.guesses(t, id), e.accounts(t))
	}
}

// A guess changes nothing of an account that is there already: the next paper
// with the same IBAN would pass as sure.
func TestAGuessGivesAnAccountNoIDItLacked(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setUp   func(*env, *testing.T)
		prints  string
		has     string
		account string
	}{
		"an IBAN ending in a guessed number": {func(e *env, t *testing.T) { e.onAGuess(t, "12345678") }, testIBAN, idmatch.Norm("12345678"), "12345678"},
		"an account named as the number": {func(e *env, t *testing.T) {
			e.account(t, "99999999")
			e.exec(t, `UPDATE attribute_values SET name = '44556677' WHERE name = '99999999'`)
		}, "44556677", "99999999", "44556677"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			e.on(t, "account")
			c.setUp(e, t)
			e.fake.set("account", idAnswer(c.prints))
			for n := range 2 {
				id := e.doubted(t, fmt.Sprintf("Statement %d, account %s", n, c.prints), unsureOf("account"))
				e.status(t, id, "ready")
				if got := e.held(t, id, "account"); got != c.prints || e.guesses(t, id) != "account" {
					t.Errorf("account %q, guesses %q", got, e.guesses(t, id))
				}
			}
			if got := e.str(t, `SELECT group_concat(i.norm || ' of ' || v.name) FROM attribute_ids i JOIN attribute_values v ON v.id = i.value_id`); got != c.has+" of "+c.account {
				t.Errorf("the accounts have %q", got)
			}
			if e.accounts(t) != "1" {
				t.Errorf("%s accounts", e.accounts(t))
			}
		})
	}
}

func TestAGuessFiledAgainStaysOneUntilTheModelIsSure(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.doubted(t, "A letter from Acme Energy", unsureOf("type"), unsureOf("sender"))
	e.fileAgain(t, id)
	if got := e.said(t, id); got != note("type sender", "", "") || e.guesses(t, id) != "sender type" {
		t.Errorf("with the same doubt: %s, guesses %q", got, e.guesses(t, id))
	}
	e.fake.set("doubts", []anID{})
	e.fileAgain(t, id)
	if got := e.said(t, id); got != note("", "", "sender type") || e.guesses(t, id) != "" {
		t.Errorf("without it: %s, guesses %q", got, e.guesses(t, id))
	}
}

func TestUndoingALaterFilingBringsBackAGuessAsAGuessAndASureValueAsSure(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		first  []anID
		sender string
		doubts []anID
		want   string
	}{
		"a guess filed surely as another": {[]anID{unsureOf("sender")}, "Borealis Grid", nil, "sender"},
		"a guess left empty":              {[]anID{unsureOf("sender")}, "", []anID{unsureOf("sender")}, "sender"},
		"a sure one filed as a guess":     {nil, "Borealis Grid", []anID{unsureOf("sender")}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			id := e.doubted(t, "Acme Energy and Borealis Grid", c.first...)
			e.fake.set("sender", c.sender)
			e.fake.set("doubts", append([]anID{}, c.doubts...))
			e.fileAgain(t, id)
			if got := e.senderOf(t, id); got != c.sender {
				t.Fatalf("filed again with %q", got)
			}
			entry, err := strconv.ParseInt(e.str(t, `SELECT MAX(id) FROM history WHERE document_id = ? AND field = 'sender'`, id), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.New(e.db).Undo(context.Background(), e.alex, entry); err != nil {
				t.Fatal(err)
			}
			if got := e.senderOf(t, id); got != "Acme Energy" || e.guesses(t, id) != c.want {
				t.Errorf("sender %q, guesses %q, want %q", got, e.guesses(t, id), c.want)
			}
		})
	}
}

func TestADetailAPersonSetIsLeftAloneByEveryGuess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := guessing(t)
	e.on(t, "account")
	e.account(t, "AE-20417")
	all := []anID{unsureOf("title", could("Other")), unsureOf("date", could("2025-05-05")), unsureOf("sender", asLikely("Borealis Grid")),
		unsureOf("type", could("Reminder")), unsureOf("person", asLikely("Leo")), unsureOf("tag", asLikely("home")), unsureOf("account")}
	e.fake.set("account", idAnswer("99887766", "55554444"))
	e.fake.set("doubts", all)
	id := e.file(t, "A letter from Acme Energy. Numbers 99887766 and 55554444")
	const keys = "account date person sender tag title type"
	if got := e.guesses(t, id); got != keys {
		t.Fatalf("guesses %q", got)
	}
	holds := func() string {
		return e.str(t, `SELECT title || ' ' || doc_date FROM documents WHERE id = ?`, id) + ", " + e.senderOf(t, id) + ", " + e.typeOf(t, id) +
			", " + e.people(t, id) + ", " + e.held(t, id, "account") + ", " +
			e.str(t, `SELECT group_concat(name) FROM (SELECT v.name FROM document_tags j JOIN tags v ON v.id = j.tag_id WHERE j.document_id = ? ORDER BY v.name)`, id)
	}
	// The person sets them while the model is reading the paper again, having
	// been asked about all of them.
	var before string
	entries := e.str(t, `SELECT count(*) FROM history WHERE document_id = ? AND field = 'unsure'`, id)
	title, date, account := "Mine", "2023-01-02", "AE-20417"
	e.fake.duringClassify = func() {
		e.fake.duringClassify = nil
		if _, err := store.New(e.db).Edit(ctx, e.alex, id, api.PatchRequest{Title: &title, Date: &date,
			Sender: &api.SetRef{Name: "Globex Water"}, Type: &api.SetRef{Name: "Contract"},
			People: &[]api.SetRef{{Name: "Sam"}}, AddTags: []api.SetRef{{Name: "mine"}},
			Attributes: map[string]api.AttributeChange{"account": {ID: &account}}}); err != nil {
			t.Error(err)
		}
		before = holds()
	}
	e.fileAgain(t, id)
	// And sure of all of it, Archive has nothing to say of what is the person's.
	e.fake.set("doubts", []anID{})
	e.fileAgain(t, id)
	if got := holds(); got != before {
		t.Errorf("holds %q, want %q", got, before)
	}
	if got := e.str(t, `SELECT count(*) FROM history WHERE document_id = ? AND field = 'unsure'`, id); got != entries {
		t.Errorf("%s entries about being unsure, want %s", got, entries)
	}
}

func TestARunOverFiledPapersLeavesWhatWasGuessed(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.doubted(t, "A letter from Acme Energy", unsureOf("type"))
	r := e.run(t, "redo", "", true, "type")
	e.use(t, r, id, e.sent(t, r, id), answerTo(map[string]any{"type": "Contract"}, "type"))
	if got := e.typeOf(t, id); got != "Contract" || e.guesses(t, id) != "type" || e.said(t, id) != note("type", "", "") {
		t.Errorf("type %q, guesses %q, %s", got, e.guesses(t, id), e.said(t, id))
	}
}

func TestPagesThatCannotBeReadWaitAndASingleUnsureDetailDoesNot(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		confidence string
		doubts     []anID
		unreadable bool
		status     string
	}{
		"one detail":                  {"low", []anID{unsureOf("type")}, false, "ready"},
		"unreadable":                  {"low", []anID{unsureOf("type")}, true, "needs_look"},
		"unreadable, said with trust": {"high", []anID{unsureOf("type")}, true, "needs_look"},
		"no detail named":             {"low", []anID{}, false, "needs_look"},
		"only a title":                {"low", []anID{unsureOf("title")}, false, "ready"},
		"a sender to guess":           {"low", []anID{unsureOf("sender")}, false, "ready"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			e.fake.set("confidence", c.confidence)
			e.fake.set("unreadable", c.unreadable)
			id := e.doubted(t, "A faint letter", c.doubts...)
			e.status(t, id, c.status)
			if got := len(e.review(t, id).Doubts); got != 0 {
				t.Errorf("asks %d details", got)
			}
		})
	}
}

func TestASenderOnlyGuessedPicksNoAccountInTheSameFiling(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		doubts []anID
		want   string
	}{
		"sure":    {[]anID{unsureOf("account")}, "12345678"},
		"guessed": {[]anID{unsureOf("account"), unsureOf("sender")}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			e.on(t, "account")
			// Two IBANs that end in the number, one of them on a paper of the sender.
			e.account(t, testIBAN)
			e.account(t, likeIBAN)
			e.putOn(t, e.filed(t, e.alex.UserID, "Acme Energy", "Bill", "Old bill"), testIBAN)
			e.fake.set("account", idAnswer("12345678"))
			id := e.doubted(t, "A letter from Acme Energy, account 12345678", c.doubts...)
			e.status(t, id, "ready")
			if got := e.held(t, id, "account"); got != c.want {
				t.Errorf("account %q, want %q", got, c.want)
			}
			// With no clue who sent it the next time, the guess counts for nothing.
			if c.want == "" {
				e.fake.set("sender", "")
				e.fileAgain(t, id)
				if got := e.held(t, id, "account"); got != "" {
					t.Errorf("without a clue: account %q", got)
				}
				e.fake.set("sender", "Acme Energy")
			}
			// Sure of the sender now, it counts at once.
			e.fake.set("doubts", []anID{unsureOf("account")})
			e.fileAgain(t, id)
			if got := e.held(t, id, "account"); got != "12345678" {
				t.Errorf("filed again: account %q", got)
			}
		})
	}
}

func TestAnAnswerAboutTheDateFilesNoPaperThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for name, reason := range map[string]string{
		"nothing said":        "",
		"the date among else": "Most of the text cannot be read, the date included",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := guessing(t)
			e.fake.set("confidence", "low")
			e.twoWay("2026-02-04", "2026-04-02")
			first := e.file(t, "Received 04/02/2026 by post, no. 1")
			date := "2026-04-02"
			if _, err := store.New(e.db).Edit(context.Background(), e.alex, first, api.PatchRequest{Date: &date, Confirm: true}); err != nil {
				t.Fatal(err)
			}
			e.fake.set("unreadable", true)
			e.fake.set("reason", reason)
			e.twoWay("2026-03-05", "2026-05-03")
			second := e.file(t, "Received 05/03/2026 by post, no. 2")
			e.status(t, second, "needs_look")
			if got := e.review(t, second).Reason; got != "Most of the text can’t be read" {
				t.Errorf("waits with %q", got)
			}
		})
	}
}

func TestFiledAgainAPaperKeepsItsDateOverWhatItMightAlsoBe(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	id := e.file(t, "A letter")
	filed := e.str(t, `SELECT doc_date FROM documents WHERE id = ?`, id)
	e.fake.set("date", "")
	e.fake.set("doubts", []anID{unsureOf("date", could("2025-05-05"))})
	e.fileAgain(t, id)
	if got := e.str(t, `SELECT doc_date FROM documents WHERE id = ?`, id); got != filed {
		t.Errorf("date %q, want %q", got, filed)
	}
}

func TestAnAccountGuessedAndThenSureLearnsTheIBAN(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.on(t, "account")
	e.onAGuess(t, "12345678")
	e.fake.set("account", idAnswer(testIBAN))
	id := e.doubted(t, "Statement, account "+testIBAN, unsureOf("account"))
	e.fake.set("doubts", []anID{})
	e.fileAgain(t, id)
	if got := e.str(t, `SELECT count(*) FROM attribute_ids WHERE norm = ?`, idmatch.Norm(testIBAN)); got != "1" || e.guesses(t, id) != "" {
		t.Errorf("the account has the IBAN %s times, guesses %q", got, e.guesses(t, id))
	}
}
