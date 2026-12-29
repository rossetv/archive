package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
)

const (
	senderRule    = "Who it is from."
	clearerSender = "The company that wrote it, not the one that posted it."
	dateRule      = "Document date: Use the date of the letter."
	clearerDate   = "Document date: Use the day the letter was written."
	postedBy      = "The letter names a sender and a posting company"
)

var offerNow = time.Date(2026, 3, 14, 12, 0, 0, 0, time.UTC)

// offerEnv is a settings area at a fixed time whose AI has clearer words for the
// sender's rule, and for the second filing instruction.
type offerEnv struct {
	*adviceEnv
	d    *Docs
	docs int
	now  time.Time
	// paused is whether the provider waits out a pause.
	paused bool
}

func newOfferEnv(t *testing.T) *offerEnv {
	t.Helper()
	e := &offerEnv{adviceEnv: newAdviceEnv(t), now: offerNow}
	e.deps.Now = func() time.Time { return e.now }
	e.deps.Paused = func(provider string) bool { return e.paused && provider == "anthropic" }
	e.set = NewSettings(e.deps)
	e.d, _, _, _ = newTestDocs(e.f, t.TempDir())
	e.d.Clearer = e.set.Clearer
	areas := e.d.Areas()
	areas.Settings = e.set.Area()
	e.h = newSweepServer(e.f, Routes(areas))
	e.useAI(t)
	e.putRules(t, 200, newRules("Titles: Keep them short.", dateRule)...)
	e.reword(t, "sender", senderRule)
	e.reply = func(sent string) string {
		if strings.Contains(sent, `"detail":"Date"`) {
			return `{"fine":false,"line":2,"words":"` + clearerDate + `","reason":"It leaves a stamp open."}`
		}
		return `{"fine":false,"line":1,"words":"` + clearerSender + `","reason":"It does not say which of two companies."}`
	}
	return e
}

func (e *offerEnv) reword(t *testing.T, key, rule string) {
	t.Helper()
	e.ok(t, 200, "PATCH", "/api/attributes/"+key, `{"rule":`+strconv.Quote(rule)+`}`)
}

// paper files a document in a collection, days before now, that waits on doubts.
func (e *offerEnv) paper(t *testing.T, owner, collection int64, days int, doubts string) int64 {
	t.Helper()
	e.docs++
	var id int64
	if err := e.f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		at := offerNow.AddDate(0, 0, -days).Unix()
		res, err := tx.Exec(`INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at, doubts)
			VALUES (?, ?, 'Paper with a private title', 'needs_look', 'private-name.pdf', 'application/pdf', ?, 'upload', ?, ?, ?)`,
			collection, owner, strings.Repeat("c", 60)+strconv.Itoa(1000+e.docs), at, at, doubts)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE documents SET step = 'retry', doubt = 1 WHERE id = ?`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func doubtOf(field, why string) string {
	return `[{"field":"` + field + `","why":"` + why + `","printed":"Private Printed Ltd","others":[{"value":"Private Other Ltd"}]}]`
}

// papers files n of Alex's documents that were asked about field.
func (e *offerEnv) papers(t *testing.T, n int, field string) {
	t.Helper()
	for range n {
		e.paper(t, e.f.Alex, e.f.AlexCol, 1, doubtOf(field, postedBy))
	}
}

// open reads the questions of a document, as a person going through them does.
func (e *offerEnv) open(t *testing.T, doc int64) *api.RuleOffer {
	t.Helper()
	doubts := readAs[api.ReviewResponse](t, e.settingsEnv, "/api/documents/"+itoa(doc)+"/review").Doubts
	if len(doubts) != 1 {
		t.Fatalf("%d questions", len(doubts))
	}
	return doubts[0].Clearer
}

// asked waits until the AI is no longer being asked.
func (e *offerEnv) asked() {
	e.set.offers.asking.Lock()
	defer e.set.offers.asking.Unlock()
}

// offer opens a question about field, and again once the AI was asked.
func (e *offerEnv) offer(t *testing.T, field string) *api.RuleOffer {
	t.Helper()
	doc := e.waiting(t, field)
	e.open(t, doc)
	e.asked()
	return e.open(t, doc)
}

// waiting is the newest of Alex's documents that was asked about field.
func (e *offerEnv) waiting(t *testing.T, field string) (id int64) {
	t.Helper()
	if err := e.f.DB.R.QueryRow(`SELECT id FROM documents WHERE owner_id = ? AND doubts LIKE ? AND doubts NOT LIKE '%"why":""%' AND doubts NOT LIKE '%accounts%'
		ORDER BY id DESC LIMIT 1`, e.f.Alex, `%"field":"`+field+`"%`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *offerEnv) press(t *testing.T, want int, o *api.RuleOffer, what string) string {
	t.Helper()
	if o == nil {
		t.Fatal("nothing was offered")
	}
	return e.ok(t, want, "POST", "/api/rule-offers/"+itoa(o.ID)+"/"+what, "")
}

// ruleOf is an attribute's rule as Settings shows it.
func (e *offerEnv) ruleOf(t *testing.T, key string) string {
	t.Helper()
	all := readAs[api.AttributesResponse](t, e.settingsEnv, "/api/attributes").Attributes
	i := slices.IndexFunc(all, func(a api.SettingsAttribute) bool { return a.Key == key })
	return all[i].Rule
}

func TestFiveRecentPapersOnOneDetailMakeAnOfferAndFourDoNot(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 4, "sender")
	e.papers(t, 5, "type")
	e.paper(t, e.f.Alex, e.f.AlexCol, 31, doubtOf("sender", postedBy))
	// Archive's own questions have no rule behind them.
	e.paper(t, e.f.Alex, e.f.AlexCol, 1, doubtOf("sender", ""))
	e.paper(t, e.f.Alex, e.f.AlexCol, 1, `[{"field":"sender","why":"Another account.","accounts":[{"value":1,"ids":["00"]}]}]`)
	if o := e.offer(t, "sender"); o != nil || e.calls() != 0 {
		t.Fatalf("four papers: %+v, %d calls", o, e.calls())
	}
	// The fifth was filed without a question, and a person corrected it.
	fifth := e.paper(t, e.f.Alex, e.f.AlexCol, 1, "")
	if _, err := e.f.DB.W.Exec(`INSERT INTO history (document_id, at, user_id, field, old, new) VALUES (?, 1, ?, 'sender', '{"id":1,"name":"Private Old Ltd"}', '{"id":2,"name":"Private New Ltd"}')`, fifth, e.f.Alex); err != nil {
		t.Fatal(err)
	}
	o := e.offer(t, "sender")
	if o == nil || *o != (api.RuleOffer{ID: o.ID, Subject: api.RuleOfferSubject{Kind: "attribute", Key: "sender", Name: "Sender"},
		Was: senderRule, Words: clearerSender, Reason: "It does not say which of two companies.", Papers: 5}) {
		t.Fatalf("five papers: %+v", o)
	}
	sent := e.sent[0]
	if !strings.Contains(sent, postedBy) || !strings.Contains(sent, senderRule) || strings.Contains(strings.ToLower(sent), "private") || strings.Contains(sent, "Another account") {
		t.Errorf("the AI was sent %s", sent)
	}
}

func TestAPaperOutOfSightCountsForNothingAndIsNotToldOf(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 4, "sender")
	for range 3 {
		e.paper(t, e.f.Sam, e.f.SamCol, 0, doubtOf("sender", "Only Sam may read this"))
	}
	if o := e.offer(t, "sender"); o != nil || e.calls() != 0 {
		t.Fatalf("four in sight: %+v, %d calls", o, e.calls())
	}
	e.seeAll(t)
	o := e.offer(t, "sender")
	if o == nil || o.Papers != 7 {
		t.Fatalf("seven in sight: %+v", o)
	}
	// Alex now has five of their own, but the words were written from Sam's too.
	if _, err := e.f.DB.W.Exec(`UPDATE groups SET all_collections = 0`); err != nil {
		t.Fatal(err)
	}
	e.papers(t, 1, "sender")
	if got := e.offer(t, "sender"); got != nil {
		t.Errorf("words written from papers out of sight: %+v", got)
	}
	for _, what := range []string{"use", "undo", "keep"} {
		e.press(t, 409, o, what)
	}
}

func TestAReasonThatNamesSomebodyCountsAndIsNotSent(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 4, "person")
	e.paper(t, e.f.Alex, e.f.AlexCol, 1, doubtOf("person", "Not sure about Ana Example. The letter is to a couple"))
	e.offer(t, "person")
	if e.calls() != 1 || strings.Contains(e.sent[0], "Ana") || !strings.Contains(e.sent[0], postedBy) {
		t.Errorf("sent %q", e.sent)
	}
}

func TestAPaperWithTwoReasonsIsOneInSight(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 5, "sender")
	if _, err := e.f.DB.W.Exec(`INSERT INTO held_questions (document_id, step, reason, doubts, doubt, held_at) VALUES (?, 'retry', '', ?, 1, 0)`,
		e.waiting(t, "sender"), doubtOf("sender", "Another reason")); err != nil {
		t.Fatal(err)
	}
	if o := e.offer(t, "sender"); o == nil || o.Papers != 5 {
		t.Errorf("%+v", o)
	}
}

func TestWhoMayNotChangeSettingsIsOfferedNothing(t *testing.T) {
	e := newOfferEnv(t)
	var doc int64
	for range 5 {
		doc = e.paper(t, e.f.Sam, e.f.SamCol, 1, doubtOf("sender", postedBy))
	}
	e.seeAll(t)
	e.open(t, doc)
	e.asked()
	if e.open(t, doc) == nil {
		t.Fatal("Alex is offered nothing")
	}
	if rec := e.do(e.f.Sam, "GET", "/api/documents/"+itoa(doc)+"/review", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), postedBy) || strings.Contains(rec.Body.String(), "clearer") {
		t.Errorf("Sam's question: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(e.f.Sam, "GET", "/api/rule-offers?field=sender", ""); rec.Code != http.StatusForbidden {
		t.Errorf("asked for alone: %d %s", rec.Code, rec.Body)
	}
}

func TestAQuestionNeverWaitsForTheAIWhichIsAskedOnce(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 5, "sender")
	doc := e.waiting(t, "sender")
	release := e.hold()
	defer release()
	// The first is answered while the AI still thinks, and so are two more at once.
	if o := e.open(t, doc); o != nil {
		t.Fatalf("%+v", o)
	}
	<-e.entered
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { e.open(t, doc) })
	}
	wg.Wait()
	release()
	e.asked()
	e.papers(t, 3, "sender")
	if o := e.offer(t, "sender"); o == nil || o.Papers != 8 || e.calls() != 1 {
		t.Errorf("%+v, %d calls", o, e.calls())
	}
	if o := readAs[api.RuleOfferResponse](t, e.settingsEnv, "/api/rule-offers?field=sender").Offer; o == nil || o.Words != clearerSender {
		t.Errorf("in Settings: %+v", o)
	}
}

func TestWithoutAWorkingAINothingIsOfferedAndItIsLeftAlone(t *testing.T) {
	for name, status := range map[string]int{"rate limit": http.StatusTooManyRequests, "spend cap": http.StatusPaymentRequired} {
		t.Run(name, func(t *testing.T) {
			e := newOfferEnv(t)
			e.papers(t, 5, "sender")
			e.papers(t, 5, "date")
			e.refuse = status
			if a, b := e.offer(t, "sender"), e.offer(t, "date"); a != nil || b != nil || e.calls() != 1 {
				t.Errorf("%+v %+v, %d calls", a, b, e.calls())
			}
		})
	}
	t.Run("asked again an hour on", func(t *testing.T) {
		e := newOfferEnv(t)
		e.papers(t, 5, "sender")
		e.refuse = http.StatusTooManyRequests
		e.offer(t, "sender")
		e.refuse = 0
		e.now = e.now.Add(time.Hour)
		if o := e.offer(t, "sender"); o == nil {
			t.Error("nothing was offered")
		}
	})
	t.Run("while it is paused", func(t *testing.T) {
		e := newOfferEnv(t)
		e.papers(t, 5, "sender")
		e.paused = true
		if o := e.offer(t, "sender"); o != nil || e.calls() != 0 {
			t.Errorf("%+v, %d calls", o, e.calls())
		}
		e.paused = false
		if o := e.offer(t, "sender"); o == nil {
			t.Error("nothing was offered after the pause")
		}
	})
	t.Run("no AI", func(t *testing.T) {
		e := newOfferEnv(t)
		e.papers(t, 5, "sender")
		if _, err := e.f.DB.W.Exec(`DELETE FROM secrets`); err != nil {
			t.Fatal(err)
		}
		if o := e.offer(t, "sender"); o != nil || e.calls() != 0 {
			t.Errorf("%+v, %d calls", o, e.calls())
		}
	})
}

func TestUsingAnOfferSavesItAsSettingsDoAndUndoPutsItBack(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 5, "sender")
	o := e.offer(t, "sender")
	e.press(t, 204, o, "use")
	if got := e.ruleOf(t, "sender"); got != clearerSender {
		t.Fatalf("the rule reads %q", got)
	}
	var old, now string
	if err := e.f.DB.R.QueryRow(`SELECT old ->> 'rule', new ->> 'rule' FROM attribute_changes WHERE action = 'edit' ORDER BY id DESC LIMIT 1`).Scan(&old, &now); err != nil || old != senderRule || now != clearerSender {
		t.Errorf("recorded for Undo: %q to %q, %v", old, now, err)
	}
	if again := e.offer(t, "sender"); again != nil {
		t.Errorf("after the use: %+v", again)
	}
	e.press(t, 409, o, "keep") // it would take the Undo away
	e.press(t, 204, o, "undo")
	if again := e.offer(t, "sender"); e.ruleOf(t, "sender") != senderRule || again == nil || *again != *o || e.calls() != 1 {
		t.Errorf("once taken back: %+v, %d calls", again, e.calls())
	}
}

func TestAnOfferForARuleChangedMeanwhileIsRefusedWithWords(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 5, "sender")
	e.papers(t, 5, "date")
	sender, date := e.offer(t, "sender"), e.offer(t, "date")
	e.press(t, 204, date, "use")
	e.reword(t, "sender", "My own words.")
	e.putRules(t, 200, newRules("Titles: Keep them short.", "Document date: My own words.")...)
	for _, o := range []*api.RuleOffer{sender, date} {
		for _, what := range []string{"use", "undo", "keep"} {
			var refusal struct {
				Error string
				Stale bool
			}
			if err := json.Unmarshal([]byte(e.press(t, 409, o, what)), &refusal); err != nil || refusal.Error == "" || !refusal.Stale {
				t.Errorf("%s: %+v, %v", what, refusal, err)
			}
		}
	}
	var left int
	if err := e.f.DB.R.QueryRow(`SELECT count(*) FROM rule_offers WHERE subject = 'filing' AND words <> ''`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d offers are kept for rules that are gone, %v", left, err)
	}
	if rule, lines := e.ruleOf(t, "sender"), ruleTexts(e.rules(t).Rules); rule != "My own words." || lines[1] != "Document date: My own words." {
		t.Errorf("the rules read %q and %q", rule, lines)
	}
}

func TestAKeptRuleIsOfferedOtherWordsOnlyOnceItReadsOtherwise(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 5, "sender")
	e.press(t, 204, e.offer(t, "sender"), "keep")
	e.papers(t, 5, "sender")
	if o := e.offer(t, "sender"); o != nil || e.calls() != 1 {
		t.Fatalf("kept: %+v, %d calls", o, e.calls())
	}
	e.reword(t, "sender", "Whoever sent it.")
	if o := e.offer(t, "sender"); o == nil || o.Was != "Whoever sent it." || e.calls() != 2 {
		t.Errorf("reworded: %+v, %d calls", o, e.calls())
	}
	e.reword(t, "sender", senderRule) // as Undo in Changed does
	if o := e.offer(t, "sender"); o != nil || e.calls() != 2 {
		t.Errorf("put back: %+v, %d calls", o, e.calls())
	}
}

func TestARuleKeptOrTakenIsNotPaidForAgainWhenTheSheetMoves(t *testing.T) {
	for _, press := range []string{"keep", "use"} {
		t.Run(press, func(t *testing.T) {
			e := newOfferEnv(t)
			e.papers(t, 5, "date")
			e.press(t, 204, e.offer(t, "date"), press)
			lines := e.rules(t).Rules
			e.putRules(t, 200, lines[1], lines[0])
			if o := e.offer(t, "date"); o != nil || e.calls() != 1 {
				t.Errorf("%+v, %d calls", o, e.calls())
			}
		})
	}
}

func TestAFilingInstructionIsChosenByItsNumberAndTheOthersStay(t *testing.T) {
	e := newOfferEnv(t)
	e.papers(t, 5, "date")
	before := e.rules(t).Rules
	o := e.offer(t, "date")
	if o == nil || o.Subject != (api.RuleOfferSubject{Kind: "line", ID: before[1].ID, Line: 2, Name: "Document date"}) || o.Was != dateRule {
		t.Fatalf("%+v", o)
	}
	e.press(t, 204, o, "use")
	before[1].Text = clearerDate
	if after := e.rules(t).Rules; !slices.Equal(after, before) {
		t.Errorf("the instructions are %+v", after)
	}
	if line := e.latest(t, 1); len(line) != 1 || !strings.Contains(line[0].Subject+line[0].What, "written") {
		t.Errorf("the log says %+v", line)
	}
	e.press(t, 204, o, "undo")
	if again := e.offer(t, "date"); e.rules(t).Rules[1].Text != dateRule || again == nil || *again != *o || e.calls() != 1 {
		t.Errorf("once taken back: %+v, %d calls", again, e.calls())
	}
}
