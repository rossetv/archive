package pipeline

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
)

type anID = map[string]any

func idAnswer(id string, others ...string) anID {
	return anID{"id": id, "others": append([]string{}, others...)}
}

// on turns attributes on, the model answering each of them with nothing.
func (e *env) on(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = ?`, key)
		var empty any = ""
		switch e.str(t, `SELECT kind FROM attributes WHERE key = ?`, key) {
		case "id":
			empty = idAnswer("")
		case "amount":
			empty = anID{"figure": "", "currency": ""}
		case "several":
			empty = []string{}
		}
		e.fake.set(key, empty)
	}
}

// own adds an attribute of the household's own and returns its key.
func (e *env) own(t *testing.T, name, kind string, ask bool) string {
	t.Helper()
	e.exec(t, `INSERT INTO attributes (key, name, kind, rule, unsure, position, made_at) VALUES ('new', ?, ?, 'The one it concerns.', iif(?, 'ask', 'leave'), 20, 1)`, name, kind, ask)
	e.exec(t, `UPDATE attributes SET key = 'a' || id WHERE key = 'new'`)
	key := e.str(t, `SELECT key FROM attributes WHERE name = ?`, name)
	e.on(t, key)
	return key
}

// letter is a PDF printing text, with enough words around it that its text
// layer is taken and not read as a picture.
func letter(text string) []byte { return pdfOf(text + " for your records and our files, with thanks") }

// file uploads a one-page document with the text and waits for it to be filed.
func (e *env) file(t *testing.T, text string) int64 {
	t.Helper()
	id := e.upload(t, "letter.pdf", letter(text))
	e.jobsIdle(t)
	return id
}

// held is what the document has for the attribute: names, an ID as printed, or
// a detail, "" for nothing.
func (e *env) held(t *testing.T, doc int64, key string) string {
	t.Helper()
	return e.str(t, `SELECT COALESCE(
		(SELECT group_concat(COALESCE(NULLIF(j.printed, ''), v.name), ',') FROM document_values j JOIN attribute_values v ON v.id = j.value_id
			WHERE j.document_id = ?1 AND j.attribute_id = a.id),
		(SELECT COALESCE(text, amount || ' ' || currency) FROM document_details WHERE document_id = ?1 AND attribute_id = a.id), '')
		FROM attributes a WHERE a.key = ?2`, doc, key)
}

// account puts an account with these IDs on the household's books.
func (e *env) account(t *testing.T, ids ...string) {
	t.Helper()
	e.exec(t, `INSERT INTO attribute_values (attribute_id, name) SELECT id, ? FROM attributes WHERE key = 'account'`, ids[0])
	for _, id := range ids {
		// By hand, or an account no paper is on would count for nothing.
		e.exec(t, `INSERT INTO attribute_ids (attribute_id, norm, value_id, shown, by_hand)
			SELECT attribute_id, ?, id, ?, 1 FROM attribute_values WHERE name = ?`, idmatch.Norm(id), id, ids[0])
	}
}

func (e *env) lastBody() string {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return e.fake.bodies[len(e.fake.bodies)-1]
}

func (e *env) asked() int {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return len(e.fake.bodies)
}

func (e *env) review(t *testing.T, id int64) api.ReviewResponse {
	t.Helper()
	r, err := store.New(e.db).Review(context.Background(), e.alex, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestABillIsFiledWithItsAccountAmountAndDueDateAndTheNextBillJoinsIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account", "amount", "due")
	e.fake.set("account", idAnswer("1234 5678"))
	e.fake.set("amount", anID{"figure": "132.08", "currency": "GBP"})
	e.fake.set("due", "2027-01-04")

	first := e.file(t, "Acme Energy account 1234 5678 total 132.08 due 4 January 2027")
	for key, want := range map[string]string{"account": "1234 5678", "amount": "132080 GBP", "due": "2027-01-04"} {
		if got := e.held(t, first, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := e.str(t, `SELECT new FROM history WHERE document_id = ? AND field = 'account'`, first); !strings.Contains(got, `"name":"1234 5678","printed":"1234 5678"`) {
		t.Errorf("history of the account = %s", got)
	}

	// The model gives nothing: the ID is known and the server finds it.
	e.fake.set("account", idAnswer(""))
	next := e.file(t, "Acme Energy account 1234-5678 second bill")
	if got := e.held(t, next, "account"); got != "1234-5678" {
		t.Errorf("the next bill has %q, want the ID as it prints it", got)
	}
	if got := e.str(t, `SELECT COUNT(DISTINCT value_id) || ' of ' || COUNT(*) FROM document_values`); got != "1 of 2" {
		t.Errorf("accounts over documents = %s, want 1 of 2", got)
	}
	if !strings.Contains(e.lastBody(), `\"known_ids\":{\"account\":[\"1234-5678\"]}`) {
		t.Errorf("the model was not told the known ID the bill prints")
	}
}

func TestACardNumberHoldingAnAccountsDigitsNeitherFilesNorAsks(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "4111 1111")
	e.fake.set("account", idAnswer("4111 1111"))
	for _, card := range []string{"4111 1111 1111 1111", "**** 4111 1111 ****"} {
		id := e.file(t, "Umbrella Bank statement of card "+card)
		e.status(t, id, "ready")
		if got := e.held(t, id, "account"); got != "" {
			t.Errorf("%s: filed under %q", card, got)
		}
		if strings.Contains(e.lastBody(), "known_ids\\\"") {
			t.Errorf("%s: the model was told of a known ID", card)
		}
	}
	for _, beside := range []string{"01/12/2026", "8841 2207"} {
		id := e.file(t, "Umbrella Bank account 4111 1111 "+beside)
		if got := e.held(t, id, "account"); got != "4111 1111" {
			t.Errorf("an account beside %s: %q", beside, got)
		}
	}
}

func TestAnAccountIDTheDocumentDoesNotPrintIsNeverSent(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	var ids []string
	for i := range 20 {
		id := fmt.Sprintf("AE-20%03d", 400+i)
		ids = append(ids, id)
		e.account(t, id, fmt.Sprintf("99 %04d 7", i))
	}
	e.file(t, "A letter from the clinic about an appointment")
	body := idmatch.Norm(e.lastBody())
	for i, id := range ids {
		for _, secret := range []string{id, fmt.Sprintf("99 %04d 7", i)} {
			if strings.Contains(body, idmatch.Norm(secret)) {
				t.Errorf("the request holds %q", secret)
			}
		}
	}
	// The same search does find the one that is printed, and only that.
	e.file(t, "Your reference AE 20407 is attached")
	body = idmatch.Norm(e.lastBody())
	for _, id := range ids {
		if got, want := strings.Contains(body, idmatch.Norm(id)), id == "AE-20407"; got != want {
			t.Errorf("request holds %q = %v, want %v", id, got, want)
		}
	}
}

func TestTwoNumbersOnAFirstLetterAreAskedAboutAndBothBecomeOneAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.fake.set("account", idAnswer("1234 5678", "AE-20417"))
	first := e.file(t, "Account 1234 5678 customer AE-20417")
	e.status(t, first, "needs_look")
	if got := e.str(t, `SELECT (SELECT COUNT(*) FROM attribute_values WHERE attribute_id IN (SELECT id FROM attributes WHERE key = 'account')) || ':' || (SELECT COUNT(*) FROM document_values)`); got != "0:0" {
		t.Fatalf("accounts and values while it waits = %s, want none", got)
	}
	r := e.review(t, first)
	if len(r.Doubts) != 1 || r.Doubts[0].Why != whyTwo || r.Doubts[0].Guess == nil {
		t.Fatalf("review = %+v", r.Doubts)
	}
	offered := []string{r.Doubts[0].Guess.ID}
	for _, o := range r.Doubts[0].Others {
		offered = append(offered, o.ID)
	}
	if !slices.Equal(offered, []string{"1234 5678", "AE-20417"}) {
		t.Fatalf("offered %v", offered)
	}

	_, err := store.New(e.db).Edit(context.Background(), e.alex, first,
		api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {IDs: offered}}, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	e.fake.set("account", idAnswer(""))
	later := e.file(t, "Customer AE-20417, a later letter")
	e.status(t, later, "ready")
	if got := e.str(t, `SELECT COUNT(DISTINCT value_id) || ' of ' || COUNT(*) FROM document_values`); got != "1 of 2" {
		t.Errorf("accounts over documents = %s, want 1 of 2", got)
	}
}

func TestADoubtfulAccountIDIsAskedAboutAndASoundOneIsNot(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		known, printed string
		scanned        bool
		why            string
	}{
		"one character off, read from a scan":  {known: "1234 5678", printed: "1234 5679", scanned: true, why: whyNear},
		"one character off, on a digital page": {known: "1234 5678", printed: "1234 5679"},
		"an IBAN whose check digits fail":      {printed: "GB82 WEST 1234 5698 7654 33", why: whyDigits},
		"an IBAN whose check digits add up":    {printed: "GB82 WEST 1234 5698 7654 32"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			if tc.known != "" {
				e.account(t, tc.known)
				// Seen by the reader, so that it can be offered.
				e.fake.set("account", idAnswer(""))
				e.file(t, "Account "+tc.known)
			}
			e.fake.set("account", idAnswer(tc.printed))
			text := "Account " + tc.printed
			var id int64
			if tc.scanned {
				e.fake.mu.Lock()
				e.fake.ocrText = text
				e.fake.mu.Unlock()
				id = e.upload(t, "scan.jpg", jpegPhoto())
				e.jobsIdle(t)
			} else {
				id = e.file(t, text+" for Alex")
			}
			if tc.why == "" {
				e.status(t, id, "ready")
				if got := e.held(t, id, "account"); got != tc.printed {
					t.Fatalf("account = %q, want the new one %q", got, tc.printed)
				}
				return
			}
			e.status(t, id, "needs_look")
			if got := e.held(t, id, "account"); got != "" {
				t.Fatalf("account while it waits = %q", got)
			}
			r := e.review(t, id)
			if len(r.Doubts) != 1 || r.Doubts[0].Why != tc.why {
				t.Fatalf("review = %+v, want %q", r.Doubts, tc.why)
			}
			// Lists show the reason to readers who may not see the known account.
			if tc.why == whyNear {
				if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != "The ID may have been misread." {
					t.Errorf("reason = %q", got)
				}
			}
			// Never the known one it is near: the paper does not print that.
			if offered := r.Doubts[0].Candidates(); len(offered) != 1 || offered[0].ID != tc.printed {
				t.Errorf("offered %+v, want only %q", offered, tc.printed)
			}
		})
	}
}

// The known one may only be there to be paid from.
func TestAPaperThatWaitsOverItsKnownAccountIsAskedAboutBothNumbers(t *testing.T) {
	t.Parallel()
	const which, dim = "Two numbers could be it", "Most of the page is illegible"
	for name, c := range map[string]struct {
		given, other       string // the model's choice and what it doubts it for
		confidence, reason string
		offered            []string
		why, waits, held   string // of the question, of the paper, and the account it is on
	}{
		"the other is likelier":   {"836227104", "512340981", "low", which, []string{"836227104", "512340981"}, which, which, ""},
		"the known is likelier":   {"512340981", "836227104", "low", which, []string{"512340981", "836227104"}, which, which, ""},
		"it gives no reason":      {"836227104", "512340981", "low", "", []string{"836227104", "512340981"}, which, which, ""},
		"something else is wrong": {"836227104", "512340981", "low", dim, []string{"836227104", "512340981"}, dim + ". " + which, dim, ""},
		// With one number to choose, there is nothing to ask and nothing to wait for.
		"the other is not there": {"512340981", "700122339", "low", which, nil, "", "", "512340981"},
		"the reading is sure":    {"836227104", "512340981", "high", "", nil, "", "", "512340981"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.account(t, "512340981")
			e.fake.set("account", idAnswer(c.given, c.other))
			e.fake.set("confidence", c.confidence)
			e.fake.set("reason", c.reason)
			e.fake.set("doubts", []any{anID{"field": "account", "why": which, "printed": c.given, "others": []any{anID{"value": c.other, "printed": c.other}}}})
			id := e.file(t, "Your customer number 836227104. Paid from 512340981")
			r := e.review(t, id)
			var offered []string
			why := ""
			for _, d := range r.Doubts {
				why += d.Why
				for _, o := range d.Candidates() {
					offered = append(offered, o.ID)
				}
			}
			if held := e.held(t, id, "account"); !slices.Equal(offered, c.offered) || why != c.why || r.Reason != c.waits || held != c.held {
				t.Errorf("offered %v for %q, waits with %q, held %q", offered, why, r.Reason, held)
			}
			if len(c.offered) == 0 {
				return
			}
			if _, err := store.New(e.db).Edit(context.Background(), e.alex, id, api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {IDs: []string{"836227104"}}}}); err != nil {
				t.Fatal(err)
			}
			e.status(t, id, "ready")
		})
	}
}

// Its other question could be answered alone, and the account be lost.
func TestAPaperThatWaitsForSomethingElseKeepsItsKnownAccount(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*testing.T, *env, int64){
		"the account is left empty": func(t *testing.T, e *env, _ int64) {
			e.exec(t, `UPDATE attributes SET unsure = 'leave' WHERE key = 'account'`)
			e.fake.set("unreadable", true)
		},
		"no sender":          func(_ *testing.T, e *env, _ int64) { e.fake.set("sender", "") },
		"an impossible date": func(_ *testing.T, e *env, _ int64) { e.fake.set("date", "2062-01-01") },
		"an unread page": func(t *testing.T, e *env, id int64) {
			e.exec(t, `UPDATE documents SET missed_pages = '[2]' WHERE id = ?`, id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.fake.set("sender", "")
			e.fake.set("date", "")
			id := e.file(t, "Your customer number 836227104. Paid from 512340981")
			e.account(t, "512340981")
			e.fake.set("sender", "Acme Energy")
			e.fake.set("date", "2026-02-03")
			e.fake.set("account", idAnswer("836227104", "512340981"))
			e.fake.set("confidence", "low")
			e.fake.set("reason", "Two numbers could be it")
			e.fake.set("doubts", []any{anID{"field": "account", "why": "Two numbers could be it", "printed": "836227104", "others": []any{anID{"value": "512340981", "printed": "512340981"}}}})
			change(t, e, id)
			if _, _, err := e.p.Rerun(context.Background(), e.alex, []int64{id}, "classify", 1); err != nil {
				t.Fatal(err)
			}
			e.jobsIdle(t)
			e.status(t, id, "needs_look")
			if held := e.held(t, id, "account"); held != "512340981" {
				t.Errorf("it is on %q", held)
			}
			if r := e.review(t, id); slices.ContainsFunc(r.Doubts, func(d api.Doubt) bool { return d.Field == "account" }) {
				t.Errorf("asked %+v", r.Doubts)
			}
		})
	}
}

func TestAPaperHardToReadIsNotFiledAlongWithAnAnswerAboutTheAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "512340981")
	e.fake.set("account", idAnswer("836227104", "512340981"))
	e.fake.set("confidence", "low")
	bill := func(n int, reason, why string) int64 {
		e.fake.set("reason", reason)
		e.fake.set("doubts", []any{anID{"field": "account", "why": why, "printed": "836227104", "others": []any{anID{"value": "512340981", "printed": "512340981"}}}})
		return e.file(t, fmt.Sprintf("Bill %d. Your customer number 836227104. Paid from 512340981", n))
	}
	const which, dim = "Two numbers could be it", "Most of the page is illegible"
	first, alike, silent, both := bill(1, which, which), bill(2, which, which), bill(3, dim, ""), bill(4, dim, which)
	number := "836227104"
	if _, err := store.New(e.db).Edit(context.Background(), e.alex, first,
		api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {ID: &number}}, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	e.status(t, alike, "ready")
	e.status(t, silent, "needs_look")
	e.status(t, both, "needs_look")
}

func TestANearAccountIsNotOfferedFromACollectionTheReaderMayNotSee(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "1234 5678")
	other := e.file(t, "Account 1234 5678")
	e.exec(t, `INSERT INTO collections (name) VALUES ('Medical')`)
	e.exec(t, `UPDATE documents SET collection_id = (SELECT id FROM collections WHERE name = 'Medical') WHERE id = ?`, other)

	e.fake.set("account", idAnswer("1234 5679"))
	e.fake.mu.Lock()
	e.fake.ocrText = "Account 1234 5679"
	e.fake.mu.Unlock()
	id := e.upload(t, "scan.jpg", jpegPhoto())
	e.jobsIdle(t)
	e.status(t, id, "needs_look")
	got := e.str(t, `SELECT doubts || '|' || reason FROM documents WHERE id = ?`, id)
	if strings.Contains(got, "1234 5678") {
		t.Errorf("the question holds an ID from another collection: %s", got)
	}
	// Nor may either line say that such an account exists.
	if strings.Contains(got, "you have") || !strings.HasSuffix(got, "|The ID may have been misread.") {
		t.Errorf("the question and reason tell of the withheld account: %s", got)
	}
}

func TestAnotherPrintedIDOfTheNearAccountIsStillOffered(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "1234 5678", "GB82 WEST 1234 5698 7654 32")
	e.fake.set("account", idAnswer(""))
	e.file(t, "Account 1234 5678")
	e.fake.set("account", idAnswer("1234 5679", "98765432"))
	e.fake.set("doubts", []any{anID{"field": "account", "why": "Two numbers", "printed": "", "others": []any{anID{"value": "98765432", "printed": "98765432"}}}})
	e.fake.mu.Lock()
	e.fake.ocrText = "Account 1234 5679, paid from 98765432"
	e.fake.mu.Unlock()
	id := e.upload(t, "scan.jpg", jpegPhoto())
	e.jobsIdle(t)
	got := e.review(t, id).Doubts
	if len(got) != 1 {
		t.Fatalf("asked %+v", got)
	}
	var ids []string
	for _, c := range got[0].Candidates() {
		ids = append(ids, c.ID)
	}
	if !slices.Equal(ids, []string{"1234 5679", "98765432"}) {
		t.Errorf("offered %q for %q", ids, got[0].Why)
	}
}

func TestANearAccountHiddenSinceFilingIsNoLongerToldOf(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "1234 5678")
	e.fake.set("account", idAnswer(""))
	other := e.file(t, "Account 1234 5678")
	e.fake.set("account", idAnswer("1234 5679"))
	e.fake.mu.Lock()
	e.fake.ocrText = "Account 1234 5679"
	e.fake.mu.Unlock()
	id := e.upload(t, "scan.jpg", jpegPhoto())
	e.jobsIdle(t)
	if got := e.review(t, id).Doubts; len(got) != 1 || got[0].Why != whyNear {
		t.Fatalf("asked %+v, want %q while both are in sight", got, whyNear)
	}
	e.exec(t, `INSERT INTO collections (name) VALUES ('Medical')`)
	e.exec(t, `UPDATE documents SET collection_id = (SELECT id FROM collections WHERE name = 'Medical') WHERE id = ?`, other)
	reader := authz.Principal{UserID: e.alex.UserID + 1, Perms: e.alex.Perms, Collections: []int64{0}}
	if err := e.db.R.QueryRow(`SELECT collection_id FROM documents WHERE id = ?`, id).Scan(&reader.Collections[0]); err != nil {
		t.Fatal(err)
	}
	got, err := store.New(e.db).Review(context.Background(), reader, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Doubts) != 1 || got.Doubts[0].Why != "" {
		t.Errorf("asked %+v, which tells of an account out of sight", got.Doubts)
	}
}

func TestAShortKnownIDCountsOnlyWhenTheModelGivesIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	// The account is named by another of its IDs.
	e.account(t, "Q-7", "HOME")
	unread := e.file(t, "The home plan HOME is renewed")
	if got := e.held(t, unread, "account"); got != "" || strings.Contains(e.lastBody(), `\"known_ids\"`) {
		t.Errorf("a word-like ID was looked for: account %q", got)
	}
	e.fake.set("account", idAnswer("HOME"))
	id := e.file(t, "Your plan HOME is renewed")
	if got := e.str(t, `SELECT COUNT(*) || ' ' || (SELECT COUNT(*) FROM attribute_values WHERE attribute_id IN (SELECT id FROM attributes WHERE key = 'account')) FROM document_values WHERE document_id = ?`, id); got != "1 1" {
		t.Errorf("values and accounts = %s, want it on the known one", got)
	}
}

func TestAKnownAccountFromAnotherSenderIsAskedAbout(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.fake.set("account", idAnswer("1234 5678"))
	e.file(t, "Account 1234 5678")
	e.fake.set("sender", "Umbrella Bank")
	e.fake.set("account", idAnswer(""))
	other := e.file(t, "Umbrella Bank quoting 1234 5678")
	e.status(t, other, "needs_look")
	if got := e.held(t, other, "account"); got != "" {
		t.Errorf("account = %q while it waits", got)
	}
	if r := e.review(t, other); len(r.Doubts) != 1 || r.Doubts[0].Why != whySender {
		t.Errorf("review = %+v", r.Doubts)
	}
	// With Sender off there is nothing to compare.
	e.exec(t, `UPDATE attributes SET enabled = 0 WHERE key = 'sender'`)
	third := e.file(t, "Another one quoting 1234 5678")
	e.status(t, third, "ready")
	if got := e.held(t, third, "account"); got != "1234 5678" {
		t.Errorf("account with Sender off = %q", got)
	}
}

func TestOfTwoKnownAccountsPrintedTheModelPicks(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "1234 5678")
	e.account(t, "AE-20417")
	e.fake.set("account", idAnswer("AE-20417"))
	picked := e.file(t, "Accounts 1234 5678 and AE-20417")
	if got := e.held(t, picked, "account"); got != "AE-20417" {
		t.Errorf("account = %q, want the model's pick", got)
	}
	e.fake.set("account", idAnswer(""))
	unpicked := e.file(t, "Both 1234 5678 and AE-20417 again")
	e.status(t, unpicked, "needs_look")
	if got := e.held(t, unpicked, "account"); got != "" {
		t.Errorf("account with no pick = %q", got)
	}
	// Set to leave it empty, nobody is asked.
	e.exec(t, `UPDATE attributes SET unsure = 'leave' WHERE key = 'account'`)
	left := e.file(t, "Once more 1234 5678 and AE-20417")
	e.status(t, left, "ready")
	if got := e.held(t, left, "account"); got != "" {
		t.Errorf("account left unsure = %q", got)
	}
}

func TestAnAttributeOfOnesOwnIsFilledOnlyWhereItApplies(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	team := e.own(t, "Team", "one", false)
	e.exec(t, `INSERT INTO collections (name) VALUES ('School')`)
	e.exec(t, `INSERT INTO collection_rules (collection_id, kind, value, position) SELECT id, 'ai', 'School letters', 1 FROM collections WHERE name = 'School'`)
	e.exec(t, `UPDATE attributes SET everywhere = 0 WHERE key = ?`, team)
	e.exec(t, `INSERT INTO attribute_collections (attribute_id, collection_id)
		SELECT a.id, c.id FROM attributes a, collections c WHERE a.key = ? AND c.name = 'School'`, team)
	var rule int64
	if err := e.db.R.QueryRow(`SELECT id FROM collection_rules`).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	e.fake.set(team, "Under-12s")
	household := e.file(t, "A household paper")
	e.fake.set("matched_collection_rules", []int64{rule})
	school := e.file(t, "A letter from school")
	if got := e.held(t, school, team); got != "Under-12s" {
		t.Errorf("school letter's team = %q", got)
	}
	if got := e.held(t, household, team); got != "" {
		t.Errorf("household paper's team = %q, want none", got)
	}
}

func TestAMergedAwayNameGivesTheKeptValue(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	clubs := e.own(t, "Clubs", "several", false)
	e.file(t, "First bill")
	e.exec(t, `INSERT INTO attribute_values (attribute_id, name) SELECT id, 'Chess' FROM attributes WHERE key = ?`, clubs)
	e.exec(t, `INSERT INTO attribute_aliases (attribute_id, name, value_id) SELECT attribute_id, 'Chess club', id FROM attribute_values WHERE name = 'Chess'`)
	e.exec(t, `INSERT INTO attribute_aliases (attribute_id, name, value_id)
		SELECT a.id, 'Acme Energy Holdings Ltd', s.id FROM attributes a, senders s WHERE a.key = 'sender' AND s.name = 'Acme Energy'`)
	e.fake.set("sender", "Acme Energy Holdings Ltd")
	e.fake.set(clubs, []string{"Chess club"})
	next := e.file(t, "Next bill")
	if got := e.str(t, `SELECT s.name FROM documents d JOIN senders s ON s.id = d.sender_id WHERE d.id = ?`, next); got != "Acme Energy" {
		t.Errorf("sender = %q", got)
	}
	if got := e.str(t, `SELECT new FROM history WHERE document_id = ? AND field = 'sender'`, next); strings.Contains(got, "Holdings") {
		t.Errorf("history names the merged one: %s", got)
	}
	if got := e.held(t, next, clubs); got != "Chess" {
		t.Errorf("clubs = %q", got)
	}
}

func TestWhatIsOffOrSetByHandWhileTheModelWorkedIsLeftAlone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "about", "due")
	e.fake.set("about", "Car")
	e.fake.set("due", "2027-01-04")
	e.fake.duringClassify = func() {
		_, _ = e.db.W.Exec(`UPDATE attributes SET enabled = 0 WHERE key = 'about'`)
		_, _ = e.db.W.Exec(`INSERT INTO document_by_hand (document_id, attribute_id)
			SELECT d.id, a.id FROM documents d, attributes a WHERE a.key = 'due'`)
	}
	id := e.file(t, "A bill for the car")
	e.status(t, id, "ready")
	for _, key := range []string{"about", "due"} {
		if got := e.held(t, id, key); got != "" {
			t.Errorf("%s = %q, want it left alone", key, got)
		}
	}
}

func TestADoubtAsksOnlyWhereTheAttributeIsSetToAsk(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	quiet, asking := e.own(t, "Room", "text", false), e.own(t, "Trip", "text", true)
	e.fake.set(quiet, "Kitchen")
	e.fake.set(asking, "Porto")
	e.fake.set("doubts", []any{anID{"field": quiet, "why": "Unclear", "printed": "", "others": []any{}}})
	left := e.file(t, "First letter")
	e.status(t, left, "ready")
	if got := e.held(t, left, quiet); got != "" {
		t.Errorf("doubted and set to leave it = %q", got)
	}
	e.fake.set("doubts", []any{anID{"field": asking, "why": "Two places are named.", "printed": "", "others": []any{}}})
	asked := e.file(t, "Second letter")
	e.status(t, asked, "needs_look")
	if r := e.review(t, asked); len(r.Doubts) != 1 || r.Doubts[0].Field != asking {
		t.Errorf("review = %+v", r.Doubts)
	}
}

func TestAnUnreadableDocumentWaitsThoughAllItDoubtsIsLeftEmpty(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	quiet := e.own(t, "Room", "text", false)
	e.account(t, "1234 5678")
	e.fake.set(quiet, "Kitchen")
	e.fake.set("confidence", "low")
	e.fake.set("reason", "Most of the page is unreadable")
	e.fake.set("unreadable", true)
	for field, text := range map[string]string{quiet: "A faint letter", "account": "A faint bill for account 1234 5678"} {
		e.fake.set("doubts", []any{anID{"field": field, "why": "Unclear", "printed": "", "others": []any{}}})
		id := e.file(t, text)
		e.status(t, id, "needs_look")
		if r := e.review(t, id); r.Cause != "doubt" || r.Reason != "Most of the page is unreadable" || len(r.Doubts) != 0 {
			t.Errorf("%s: review = %+v", field, r)
		}
		if got := e.held(t, id, quiet); field == quiet && got != "" {
			t.Errorf("doubted and set to leave it = %q", got)
		}
	}
}

func TestASureDocumentWithOneDoubtedTagWaitsWithThatQuestionOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'tag'`)
	// Left out without a doubt: a sure document is filed without it.
	e.fake.set("sender", "")
	e.fake.set("tags", []string{"Home", "Water", "Travel"})
	e.fake.set("doubts", []any{anID{"field": "tag", "names": []string{"Travel"}, "why": "It names a trip once", "printed": "", "others": []any{}}})
	id := e.file(t, "A letter about the house")
	e.status(t, id, "needs_look")
	r := e.review(t, id)
	if r.Cause != "doubt" || r.Reason != "Not sure about Travel. It names a trip once" || len(r.Doubts) != 1 || r.Doubts[0].Field != "tag" || len(r.Doubts[0].People) != 3 {
		t.Errorf("review = %+v", r)
	}

	e.exec(t, `UPDATE attributes SET unsure = 'leave' WHERE key = 'tag'`)
	left := e.file(t, "Another letter about the house")
	e.status(t, left, "ready")
	if got := e.str(t, `SELECT group_concat(t.name, ',') FROM document_tags d JOIN tags t ON t.id = d.tag_id WHERE d.document_id = ?`, left); got != "Home,Water" {
		t.Errorf("tags = %q", got)
	}
}

func TestASureDocumentWhoseMissingSenderIsDoubtedAsksForIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.fake.set("sender", "")
	e.fake.set("doubts", []any{anID{"field": "sender", "names": []string{}, "why": "No name is printed", "printed": "", "others": []any{}}})
	id := e.file(t, "An unsigned note")
	e.status(t, id, "needs_look")
	if r := e.review(t, id); r.Cause != "no_sender" || r.Reason != "No name is printed" || len(r.Doubts) != 1 || r.Doubts[0].Field != "sender" {
		t.Errorf("review = %+v", r)
	}
}

func TestAMissingSenderHoldsADocumentOnlyWhereSenderIsAsked(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change, step string
	}{
		"asked":     {change: `UPDATE attributes SET unsure = 'ask' WHERE key = 'sender'`, step: fixSender},
		"not asked": {change: `UPDATE attributes SET unsure = 'leave' WHERE key = 'sender'`, step: fixRetry},
		"off":       {change: `UPDATE attributes SET enabled = 0 WHERE key = 'sender'`, step: fixRetry},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.exec(t, tc.change)
			e.fake.set("sender", "")
			e.fake.set("confidence", "low")
			id := e.file(t, "An unsigned note")
			e.status(t, id, "needs_look")
			if got := e.str(t, `SELECT step FROM documents WHERE id = ?`, id); got != tc.step {
				t.Errorf("step = %q, want %q", got, tc.step)
			}
		})
	}
}

// fillAll works through the fills, failed calls coming due at once.
func (e *env) fillAll(t *testing.T) {
	t.Helper()
	e.jobsIdle(t)
	for range 20 {
		e.exec(t, `UPDATE attribute_fills SET after = 0`)
		if e.str(t, `SELECT COUNT(*) FROM attribute_fills`) == "0" {
			return
		}
		_, _ = e.p.fillOne(context.Background())
	}
	t.Fatal("the fill never ends")
}

func (e *env) queueFill(t *testing.T, key string) {
	t.Helper()
	e.exec(t, `INSERT INTO attribute_fills (attribute_id, document_id) SELECT a.id, d.id FROM attributes a, documents d WHERE a.key = ?`, key)
}

func TestAFillDoesNotWaitForWorkThatIsBehind(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	first := e.file(t, "Passport of Alex")
	second := e.file(t, "Warranty of the boiler")
	e.on(t, "expires")
	e.fake.set("expires", "2031-05-05")
	e.jobsIdle(t)
	e.queueFill(t, "expires")
	e.exec(t, `INSERT INTO jobs (document_id, kind, state, payload, created_at, updated_at)
		VALUES (?, 'embed', 'running', '{"behind":true}', 1, 1), (?, 'embed', 'queued', '{"behind":true}', 1, 1)`, first, second)
	if wait, err := e.p.fillOne(context.Background()); err != nil || wait != 0 {
		t.Fatalf("wait %v, %v", wait, err)
	}
	if got := e.held(t, first, "expires"); got != "2031-05-05" {
		t.Errorf("expires %q", got)
	}
}

func TestFillingOlderDocumentsChangesOnlyTheEmptyValuesOfThatAttribute(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	empty := e.file(t, "Passport of Alex")
	typed := e.file(t, "Warranty of the boiler")
	emptied := e.file(t, "Ticket for the train")
	e.fake.set("confidence", "low")
	waiting := e.file(t, "A smudged ticket")
	e.status(t, waiting, "needs_look")

	e.on(t, "expires")
	e.exec(t, `INSERT INTO document_details (document_id, attribute_id, text) SELECT ?, id, '2030-01-01' FROM attributes WHERE key = 'expires'`, typed)
	e.exec(t, `INSERT INTO document_by_hand (document_id, attribute_id) SELECT d.id, a.id FROM documents d, attributes a
		WHERE d.id IN (?, ?) AND a.key = 'expires'`, typed, emptied)
	e.fake.set("confidence", "high")
	e.fake.set("expires", "2031-05-05")
	e.fake.set("title", "Another title")
	e.fake.set("sender", "Globex Water")
	snapshot := func() string {
		return e.str(t, `SELECT group_concat(title || '|' || status || '|' || step || '|' || reason || '|' || doubts || '|' || doubt || '|' || COALESCE(sender_id, ''), ';')
			FROM documents ORDER BY id`)
	}
	before := snapshot()
	e.queueFill(t, "expires")

	// Arrivals go first.
	e.jobsIdle(t)
	e.exec(t, `INSERT INTO jobs (document_id, kind, state, created_at, updated_at) VALUES (?, 'embed', 'running', 1, 1)`, empty)
	calls := e.asked()
	if wait, err := e.p.fillOne(context.Background()); err != nil || wait != fillBusy || e.asked() != calls {
		t.Fatalf("with a job due: wait %v, %d calls, %v", wait, e.asked()-calls, err)
	}
	e.exec(t, `DELETE FROM jobs WHERE state = 'running'`)

	// A pipeline started afresh carries on with what was asked.
	again := New(e.p.Deps)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { again.Fill(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	again.WakeFill()
	again.WakeFill()
	e.until(t, `SELECT COUNT(*) FROM attribute_fills`, nil, "0")

	for id, want := range map[int64]string{empty: "2031-05-05", typed: "2030-01-01", emptied: "", waiting: "2031-05-05"} {
		if got := e.held(t, id, "expires"); got != want {
			t.Errorf("document %d expires %q, want %q", id, got, want)
		}
	}
	if after := snapshot(); after != before {
		t.Errorf("the fill changed more:\n%s\n%s", before, after)
	}
}

func TestAFillOfSenderOrTagsLeavesWhatADocumentHas(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.exec(t, `UPDATE attributes SET enabled = 0 WHERE key IN ('sender', 'tag')`)
	empty := e.file(t, "First bill")
	typed := e.file(t, "Second bill")
	e.exec(t, `UPDATE attributes SET enabled = 1 WHERE key IN ('sender', 'tag')`)
	// Emptied by hand.
	e.exec(t, `UPDATE documents SET set_by_person = ? WHERE id = ?`, classify.FieldSender|classify.FieldTags, typed)
	e.queueFill(t, "sender")
	e.queueFill(t, "tag")
	e.fillAll(t)
	for id, want := range map[int64]string{empty: "Acme Energy utilities", typed: ""} {
		got := e.str(t, `SELECT TRIM(COALESCE((SELECT name FROM senders WHERE id = d.sender_id), '') || ' ' ||
			COALESCE((SELECT group_concat(name) FROM tags JOIN document_tags ON tag_id = tags.id WHERE document_id = d.id), ''))
			FROM documents d WHERE id = ?`, id)
		if got != want {
			t.Errorf("document %d has %q, want %q", id, got, want)
		}
	}
}

func TestAFillLeavesEmptyWhatTheModelIsNotSureOf(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	id := e.file(t, "Acme Energy account 1234 5678 and AE-20417")
	e.on(t, "account")
	e.fake.set("account", idAnswer("1234 5678", "AE-20417"))
	e.queueFill(t, "account")
	e.fillAll(t)
	e.status(t, id, "ready")
	if got := e.held(t, id, "account"); got != "" {
		t.Errorf("account = %q, want it left for a person", got)
	}
}

func TestAFailedFillLeavesTheDocumentAsItWas(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer any // nil for a 400
		calls  int
	}{
		// The same form would get the same answer.
		"a 400 is not asked again":            {calls: 1},
		"an answer of no use is tried thrice": {answer: 7, calls: fillTries},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			id := e.file(t, "Passport of Alex")
			e.on(t, "expires")
			if tc.answer != nil {
				e.fake.set("expires", tc.answer)
			} else {
				e.fake.refuse = func(string) bool { return true }
			}
			e.queueFill(t, "expires")
			calls := e.asked()
			e.fillAll(t)
			if got := e.asked() - calls; got != tc.calls {
				t.Errorf("tried %d times, want %d", got, tc.calls)
			}
			e.status(t, id, "ready")
		})
	}
}

func TestAFillWaitsForAKeyAndEndsWhenTheAttributeIsTurnedOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.file(t, "Passport of Alex")
	e.on(t, "expires")
	e.queueFill(t, "expires")
	e.noKey.Store(true)
	for range fillTries + 1 {
		if wait, err := e.p.fillOne(context.Background()); err != nil || wait != fillLook {
			t.Fatalf("without a key: wait %v, %v", wait, err)
		}
	}
	if got := e.str(t, `SELECT COUNT(*) || ' ' || SUM(tries) FROM attribute_fills`); got != "1 0" {
		t.Errorf("fills and tries = %s", got)
	}
	e.exec(t, `UPDATE attributes SET enabled = 0 WHERE key = 'expires'`)
	_, _ = e.p.fillOne(context.Background())
	if got := e.str(t, `SELECT COUNT(*) FROM attribute_fills`); got != "0" {
		t.Errorf("%s fills left for an attribute that is off", got)
	}
}

// refusesAttributes is a provider that takes no form asking for About.
func refusesAttributes(body string) bool { return strings.Contains(body, `"about":{"type"`) }

func (e *env) fault() string {
	for _, s := range e.health.Warnings() {
		if s.Part == health.Attributes {
			return s.Message
		}
	}
	return ""
}

func TestARefusedFormStillFilesEveryDocumentAndFillsTheAddedValuesAfter(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "about")
	e.fake.set("about", "Car")
	e.fake.refuse = refusesAttributes
	// Names the ready-made rules do not use as examples.
	e.fake.set("sender", "Globex Water")
	e.fake.set("people", []string{"Robin"})

	first := e.upload(t, "private-name.pdf", letter("Service of the car"))
	e.status(t, first, "ready")
	e.until(t, `SELECT COUNT(*) FROM form_trials WHERE ok = 0`, nil, "1")
	// Refused in full, taken without the added ones, then tried with made-up text.
	if got := e.asked(); got != 3 {
		t.Fatalf("%d calls for the first document, want 3", got)
	}
	trial := e.lastBody()
	for _, private := range []string{"private-name", "Service of the car", "Globex Water", "Robin"} {
		if strings.Contains(trial, private) {
			t.Errorf("the trial holds %q", private)
		}
	}
	second := e.file(t, "Second service")
	e.status(t, second, "ready")
	if got := e.asked(); got != 4 {
		t.Errorf("%d calls for the second document, want 1", got-3)
	}
	if got := e.fault(); got != "OpenAI refused your attributes" {
		t.Errorf("health says %q", got)
	}

	e.fake.mu.Lock()
	// Asked alone, the attribute is taken.
	e.fake.refuse = func(body string) bool {
		return refusesAttributes(body) && strings.Contains(body, `"title":{"type"`)
	}
	e.fake.mu.Unlock()
	e.fillAll(t)
	for _, id := range []int64{first, second} {
		if got := e.held(t, id, "about"); got != "Car" {
			t.Errorf("document %d about = %q", id, got)
		}
	}

	// A restart still knows.
	e.health.Forget(health.Attributes)
	if err := e.p.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.fault() == "" {
		t.Error("the fault is gone after a restart")
	}

	// A changed model is tried again, and a form that works clears the fault.
	e.fake.mu.Lock()
	e.fake.refuse = nil
	e.fake.mu.Unlock()
	choice := settings.AIChoice{Provider: "openai", Model: "another-model"}
	if err := e.set.Put(context.Background(), settings.KeyAI, settings.AI{OCR: choice, Classify: choice}); err != nil {
		t.Fatal(err)
	}
	e.p.TryForm(context.Background())
	e.until(t, `SELECT COUNT(*) FROM form_trials WHERE ok = 1`, nil, "1")
	third := e.file(t, "Third service")
	if got := e.held(t, third, "about"); got != "Car" || e.fault() != "" {
		t.Errorf("after the change: about %q, health %q", got, e.fault())
	}
}

func TestARefusalOfOneDocumentLeavesTheFormInUse(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "about")
	e.fake.set("about", "Car")
	e.fake.refuse = func(body string) bool { return refusesAttributes(body) && strings.Contains(body, "odd one") }
	odd := e.upload(t, "odd.pdf", letter("The odd one out"))
	e.status(t, odd, "ready")
	e.until(t, `SELECT COUNT(*) FROM form_trials WHERE ok = 1`, nil, "1")
	calls := e.asked()
	next := e.file(t, "An ordinary one")
	if got := e.held(t, next, "about"); got != "Car" || e.asked() != calls+1 || e.fault() != "" {
		t.Errorf("about %q after %d calls, health %q", got, e.asked()-calls, e.fault())
	}
}

func TestAnAccountKeptFromTheReaderIsNotToldOfByWhyTheyAreAsked(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.fake.set("account", idAnswer("1234 5678"))
	e.file(t, "Account 1234 5678")
	e.fake.set("sender", "Umbrella Bank")
	e.fake.set("account", idAnswer(""))
	id := e.file(t, "Umbrella Bank quoting 1234 5678")
	e.exec(t, `INSERT INTO collections (name) VALUES ('School')`)
	e.exec(t, `UPDATE documents SET collection_id = (SELECT id FROM collections WHERE name = 'School') WHERE id = ?`, id)
	var school int64
	if err := e.db.R.QueryRow(`SELECT collection_id FROM documents WHERE id = ?`, id).Scan(&school); err != nil {
		t.Fatal(err)
	}
	const neutral = "Check which account this is."
	if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != neutral {
		t.Errorf("stored reason = %q", got)
	}
	sam := authz.Principal{UserID: e.alex.UserID + 1, Collections: []int64{school}, Perms: authz.View}
	for name, tc := range map[string]struct {
		reader authz.Principal
		why    string
	}{"sees only School": {sam, ""}, "sees everything": {e.alex, whySender}} {
		r, err := store.New(e.db).Review(context.Background(), tc.reader, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Reason != neutral || len(r.Doubts) != 1 || r.Doubts[0].Why != tc.why {
			t.Errorf("%s: reason %q, doubts %+v, want why %q", name, r.Reason, r.Doubts, tc.why)
		}
	}
}

func TestAnIDTheModelGivesIsOfferedBeforeTheKnownAccountOfAnotherSender(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.fake.set("account", idAnswer("1234 5678"))
	e.file(t, "Account 1234 5678")
	e.fake.set("sender", "Umbrella Bank")
	e.fake.set("account", idAnswer("8765 4321"))
	id := e.file(t, "Umbrella Bank account 8765 4321, direct debit to 1234 5678")
	e.status(t, id, "needs_look")
	r := e.review(t, id)
	if len(r.Doubts) != 1 || r.Doubts[0].Why != whyTwo || r.Doubts[0].Guess == nil || len(r.Doubts[0].Others) != 1 {
		t.Fatalf("review = %+v", r.Doubts)
	}
	if got := []string{r.Doubts[0].Guess.ID, r.Doubts[0].Others[0].ID}; !slices.Equal(got, []string{"8765 4321", "1234 5678"}) {
		t.Errorf("offered %v", got)
	}
}

func TestAKnownAccountFromAnotherSenderComesWithTheOtherIDsPrinted(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.fake.set("account", idAnswer("1234 5678"))
	e.file(t, "Account 1234 5678")
	e.fake.set("sender", "Umbrella Bank")
	e.fake.set("account", idAnswer("1234 5678", "8765 4321"))
	e.fake.set("doubts", []any{anID{"field": "account", "why": "It may be neither", "printed": "", "others": []any{}}})
	id := e.file(t, "Umbrella Bank account 8765 4321, direct debit to 1234 5678")
	r := e.review(t, id)
	if len(r.Doubts) != 1 || r.Doubts[0].Why != whySender || r.Doubts[0].Guess == nil || len(r.Doubts[0].Others) != 1 {
		t.Fatalf("review = %+v", r.Doubts)
	}
	if got := []string{r.Doubts[0].Guess.ID, r.Doubts[0].Others[0].ID}; !slices.Equal(got, []string{"1234 5678", "8765 4321"}) {
		t.Errorf("offered %v", got)
	}
}

func TestAKnownAccountTheModelGivesAndDoesNotDoubtIsFiledOnAnotherSendersPaper(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.fake.set("account", idAnswer("1234 5678"))
	e.file(t, "Account 1234 5678")
	e.fake.set("sender", "Umbrella Bank")
	sure := e.file(t, "Umbrella Bank, your policy 1234 5678")
	e.status(t, sure, "ready")
	if got := e.held(t, sure, "account"); got != "1234 5678" {
		t.Errorf("account = %q", got)
	}
	// Once that sender has a paper on the account it is no stranger, so another one.
	e.fake.set("sender", "Hooli Mobile")
	e.fake.set("doubts", []any{anID{"field": "account", "why": "It may be a claim number", "printed": "", "others": []any{}}})
	doubted := e.file(t, "Hooli Mobile, about 1234 5678")
	e.status(t, doubted, "needs_look")
	if got := e.held(t, doubted, "account"); got != "" {
		t.Errorf("doubted, account = %q", got)
	}
}
