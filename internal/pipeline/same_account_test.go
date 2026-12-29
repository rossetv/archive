package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
)

// Made up, with check digits that add up.
const (
	testIBAN   = "GB65 ACME 0000 0012 3456 78"
	sortIBAN   = "GB30 ACME 1122 3344 5566 77"
	branchIBAN = "GB62 ACME 1122 3388 7766 55"
	irishIBAN  = "IE03 ACME 1122 3344 5566 77"
	otherIBAN  = "BG60 ACME 1122 3344 5566 77"
)

func TestAnIBANAndTheNumberItEndsInAreOneAccount(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ids   []string
		held  string // "" where it asks
		offer []string
	}{
		"the number first":        {[]string{"12345678", testIBAN}, "12345678", nil},
		"the IBAN first":          {[]string{testIBAN, "12345678"}, testIBAN, nil},
		"with the sort code":      {[]string{"00-00-00 / 12345678", testIBAN}, "00-00-00 / 12345678", nil},
		"leading zeros":           {[]string{testIBAN, "0012345678"}, testIBAN, nil},
		"both forms and the IBAN": {[]string{"12345678", "00-00-00 12345678", testIBAN}, "12345678", nil},
		"another number":          {[]string{testIBAN, "87654321"}, "", []string{testIBAN, "87654321"}},
		"a third number":          {[]string{"12345678", testIBAN, "87654321"}, "", []string{"12345678", "87654321"}},
		"too short a tail":        {[]string{testIBAN, "45678"}, "", []string{testIBAN, "45678"}},
		"the sort code alone":     {[]string{sortIBAN, "11-22-33"}, sortIBAN, nil},
		"an Irish sort code":      {[]string{"11 22 33", irishIBAN}, "11 22 33", nil},
		"no sort code in it":      {[]string{otherIBAN, "11-22-33"}, "", []string{otherIBAN, "11-22-33"}},
		"another place in it":     {[]string{sortIBAN, "22-33-44"}, "", []string{sortIBAN, "22-33-44"}},
		"two numbers":             {[]string{"12345678", "345678"}, "", []string{"12345678", "345678"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.fake.set("account", idAnswer(c.ids[0], c.ids[1:]...))
			text := "Account"
			for _, id := range c.ids {
				text += " " + id + " and"
			}
			id := e.file(t, text)
			if got, offered := e.held(t, id, "account"), e.offered(t, id); got != c.held || !slices.Equal(offered, c.offer) {
				t.Errorf("held %q, offered %v", got, offered)
			}
		})
	}
}

func TestADoubtBetweenTheTwoWritingsOfOneAccountIsNoQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	doubt := func(others ...string) {
		offered := []any{}
		for _, o := range others {
			offered = append(offered, map[string]any{"value": o, "printed": o})
		}
		e.fake.set("doubts", []any{anID{"field": "account", "why": "Two numbers are printed", "printed": "", "others": offered}})
	}
	e.fake.set("account", idAnswer("12345678", testIBAN))
	doubt(testIBAN)
	e.status(t, e.file(t, "Account 12345678, or "+testIBAN), "ready")

	// The sort code is in both IBANs of the branch, so it settles nothing.
	e.fake.set("account", idAnswer("11-22-33"))
	doubt(sortIBAN, branchIBAN)
	e.status(t, e.file(t, "Branch 11-22-33, "+sortIBAN+" or "+branchIBAN), "needs_look")
}

const (
	likeIBAN = "GB50 ACME 9988 7712 3456 78" // ends as testIBAN does
	sixIBAN  = "GB38 ACME 0000 0000 1122 33" // ends in the digits of a sort code
	zeroIBAN = "GB92 ACME 0000 0098 1234 56" // ends in 00123456 without its zeros
)

func TestAPaperWithOneWritingOfAKnownAccountJoinsIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		known [][]string // the accounts on the books, each by its IDs
		ids   []string   // what the paper prints, the model's choice first
		on    int        // the account it lands on, from 1; 0 for none of them
		offer []string   // nil where it does not ask
	}{
		"the number of a known IBAN":        {[][]string{{testIBAN}}, []string{"12345678"}, 1, nil},
		"the number with its sort code":     {[][]string{{sortIBAN}}, []string{"11-22-33 44556677"}, 1, nil},
		"the IBAN of a known number":        {[][]string{{"12345678"}}, []string{testIBAN}, 1, nil},
		"another number than the reference": {[][]string{{"AE-20417"}, {testIBAN}}, []string{"12345678", "AE-20417"}, 2, nil},
		"two IBANs ending alike":            {[][]string{{testIBAN}, {likeIBAN}}, []string{"12345678"}, 0, []string{testIBAN, likeIBAN, "12345678"}},
		"two numbers that end an IBAN":      {[][]string{{"12345678"}, {"012345678"}}, []string{testIBAN}, 0, []string{"12345678", "012345678", testIBAN}},
		"a sort code alone":                 {[][]string{{sortIBAN}}, []string{"11-22-33"}, 0, nil},
		"a sort code that ends an IBAN":     {[][]string{{sixIBAN}}, []string{"11-22-33"}, 0, nil},
		"a number with another IBAN":        {[][]string{{"12345678", likeIBAN}}, []string{testIBAN}, 0, nil},
		"digits inside another IBAN":        {[][]string{{"0000 0098"}}, []string{zeroIBAN}, 0, nil},
		"an IBAN ending as another account": {[][]string{{"0012345678", likeIBAN}}, []string{testIBAN}, 0, nil},
		"its number apart as well":          {[][]string{{"0012345678", likeIBAN}}, []string{"0012345678"}, 1, nil},
		"zeros before a number":             {[][]string{{zeroIBAN}}, []string{"00123456"}, 0, nil},
		"an IBAN short of the zeros":        {[][]string{{"00123456"}}, []string{zeroIBAN}, 0, nil},
		"the number also with a sort code":  {[][]string{{testIBAN}, {"11-22-33 12345678"}}, []string{"12345678"}, 0, []string{testIBAN, "11-22-33 12345678", "12345678"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			for _, ids := range c.known {
				e.account(t, ids...)
			}
			e.fake.set("account", idAnswer(c.ids[0], c.ids[1:]...))
			id := e.file(t, "Account "+strings.Join(c.ids, " and "))

			if on, offered := e.landed(t, id, c.known), e.offered(t, id); on != c.on || !slices.Equal(offered, c.offer) {
				t.Errorf("on account %d, offered %v", on, offered)
			}
		})
	}
}

func TestANumberWithAnotherSortCodeThanTheIBANsIsAskedAbout(t *testing.T) {
	t.Parallel()
	const apart = "Sort code 99-88-77, account number 44556677"
	for name, c := range map[string]struct {
		known [][]string
		ids   []string // the model's, its choice first
		text  string
		on    int // the known account it lands on, from 1
		offer []string
	}{
		"the number of a known IBAN":      {[][]string{{sortIBAN}}, []string{"44556677"}, apart, 0, []string{sortIBAN, "99-88-77 44556677"}},
		"a number known with its IBAN":    {[][]string{{"44556677", sortIBAN}}, []string{"44556677"}, apart, 0, []string{"44556677", "99-88-77 44556677"}},
		"beside the known IBAN":           {[][]string{{sortIBAN}}, []string{"44556677"}, sortIBAN + " or " + apart, 0, []string{sortIBAN, "99-88-77 44556677"}},
		"beside a new IBAN":               {nil, []string{sortIBAN, "44556677"}, sortIBAN + " or " + apart, 0, []string{sortIBAN, "99-88-77 44556677"}},
		"chosen beside a new IBAN":        {nil, []string{"44556677", sortIBAN}, sortIBAN + " or " + apart, 0, []string{sortIBAN, "99-88-77 44556677"}},
		"a number the model passed over":  {[][]string{{"44556677", sortIBAN}}, []string{""}, apart, 0, []string{"44556677", "99-88-77 44556677"}},
		"in columns":                      {[][]string{{sortIBAN}}, []string{"4455 6677"}, "Account number Sort code\n4455 6677 998877", 0, []string{sortIBAN, "998877 4455 6677"}},
		"the sort code last":              {[][]string{{sortIBAN}}, []string{"44556677"}, "Account 44556677, sort code 99-88-77", 0, []string{sortIBAN, "99-88-77 44556677"}},
		"the IBAN's own sort code":        {[][]string{{sortIBAN}}, []string{"44556677"}, "Sort code 11-22-33, account number 44556677", 1, nil},
		"the sort code of another number": {[][]string{{sortIBAN}}, []string{"44556677"}, "Collected from account 44556677. Pay us at sort code 99-88-77, account 12121212", 1, nil},
		"a date before the number":        {[][]string{{sortIBAN}}, []string{"44556677"}, "Sent 01-02-26 about account 44556677", 1, nil},
		"an IBAN that holds no sort code": {[][]string{{otherIBAN}}, []string{"44556677"}, apart, 1, nil},
		"an account of its own":           {[][]string{{sortIBAN}, {"99-88-77 44556677"}}, []string{"44556677"}, apart, 2, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			for _, ids := range c.known {
				e.account(t, ids...)
			}
			e.fake.set("account", idAnswer(c.ids[0], c.ids[1:]...))
			id := e.file(t, c.text)

			if on, offered := e.landed(t, id, c.known), e.offered(t, id); on != c.on || !slices.Equal(offered, c.offer) {
				t.Errorf("on account %d, offered %q", on, offered)
			}
		})
	}
}

func TestAnAnswerAboutAnotherSortCodeHoldsForTheNextPaper(t *testing.T) {
	t.Parallel()
	for answer, on := range map[string]int{sortIBAN: 1, "99-88-77 44556677": 2} {
		t.Run(answer, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.account(t, sortIBAN)
			e.fake.set("account", idAnswer("44556677"))
			text := "Sort code 99-88-77, account number 44556677"
			first := e.file(t, text)
			if _, err := store.New(e.db).Edit(context.Background(), e.alex, first,
				api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {IDs: []string{answer}}}, Confirm: true}); err != nil {
				t.Fatal(err)
			}
			next := e.file(t, text+", page two")
			e.status(t, next, "ready")
			if got := e.landed(t, next, [][]string{{sortIBAN}, {"99-88-77 44556677"}}); got != on {
				t.Errorf("the next paper is on account %d, want %d", got, on)
			}
		})
	}
}

func TestAReaderWhoCannotSeeTheAccountIsNotToldOfItsSortCode(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.exec(t, `INSERT INTO collections (name) VALUES ('Medical')`)
	e.exec(t, `INSERT INTO users (email, name, created_at) VALUES ('sam@example.com', 'Sam', 1)`)
	e.account(t, "44556677", sortIBAN)
	e.fake.set("account", idAnswer("44556677"))
	e.exec(t, `UPDATE documents SET collection_id = (SELECT id FROM collections WHERE name = 'Medical'),
		owner_id = (SELECT id FROM users WHERE name = 'Sam') WHERE id = ?`, e.file(t, "Account 44556677"))
	id := e.file(t, "Sort code 99-88-77, account number 44556677")

	kept := authz.Principal{UserID: e.alex.UserID, Perms: authz.View | authz.Edit, Collections: []int64{e.coll}}
	r, err := store.New(e.db).Review(context.Background(), kept, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Doubts) != 1 || r.Doubts[0].Why != "" || r.Reason != store.ReasonCheckAccount {
		t.Errorf("told %+v, reason %q", r.Doubts, r.Reason)
	}
}

// landed is which of the accounts, from 1, the document is on, 0 for none of them.
func (e *env) landed(t *testing.T, doc int64, accounts [][]string) int {
	t.Helper()
	for i, ids := range accounts {
		if e.str(t, `SELECT COUNT(*) FROM document_values j JOIN attribute_values v ON v.id = j.value_id WHERE j.document_id = ? AND v.name = ?`, doc, ids[0]) == "1" {
			return i + 1
		}
	}
	return 0
}

// offered lists the IDs a document's one question offers, the likeliest first.
func (e *env) offered(t *testing.T, doc int64) (ids []string) {
	t.Helper()
	if d := e.review(t, doc).Doubts; len(d) == 1 && d[0].Guess != nil {
		ids = []string{d[0].Guess.ID}
		for _, o := range d[0].Others {
			ids = append(ids, o.ID)
		}
	}
	return ids
}

func TestAnIBANLearntFromAPaperKeepsAnotherOneOffTheAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "12345678")
	for _, iban := range []string{testIBAN, likeIBAN} {
		e.fake.set("account", idAnswer(iban))
		e.file(t, "Account "+iban)
	}
	if got := e.str(t, `SELECT COUNT(DISTINCT value_id) FROM document_values`); got != "2" {
		t.Errorf("accounts = %s, want the second IBAN on its own", got)
	}
}

func TestAnAccountOutOfSightIsNeitherNamedNorGuessedAt(t *testing.T) {
	t.Parallel()
	for name, known := range map[string][]string{
		"the one that fits":     {testIBAN},
		"two, so it has to ask": {testIBAN, likeIBAN},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.exec(t, `INSERT INTO collections (name) VALUES ('Medical')`)
			e.exec(t, `INSERT INTO users (email, name, created_at) VALUES ('sam@example.com', 'Sam', 1)`)
			for _, iban := range known {
				e.account(t, iban)
				e.fake.set("account", idAnswer(""))
				other := e.file(t, "Account "+iban)
				e.exec(t, `UPDATE documents SET collection_id = (SELECT id FROM collections WHERE name = 'Medical'),
					owner_id = (SELECT id FROM users WHERE name = 'Sam') WHERE id = ?`, other)
			}
			e.fake.set("account", idAnswer("12345678"))
			id := e.file(t, "Account 12345678")

			seen := e.str(t, `SELECT reason || COALESCE((SELECT group_concat(new) FROM history WHERE document_id = documents.id), '') FROM documents WHERE id = ?`, id)
			kept := authz.Principal{UserID: e.alex.UserID, Perms: authz.View | authz.Edit, Collections: []int64{e.coll}}
			review, err := store.New(e.db).Review(context.Background(), kept, id)
			if err != nil {
				t.Fatal(err)
			}
			r, err := json.Marshal(review)
			if err != nil {
				t.Fatal(err)
			}
			got := idmatch.Norm(seen + string(r))
			for _, iban := range known {
				if strings.Contains(got, idmatch.Norm(iban)) {
					t.Errorf("an account out of sight is told of: %s %s", seen, r)
				}
			}
			if len(known) == 2 {
				e.status(t, id, "needs_look")
				if got := e.str(t, `SELECT reason FROM documents WHERE id = ?`, id); got != store.ReasonCheckAccount {
					t.Errorf("reason = %q", got)
				}
			}
		})
	}
}

func TestADoubtedNumberOfAnotherAccountThanTheOnePrintedIsAskedAbout(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "AE-20417")
	e.account(t, testIBAN)
	e.fake.set("account", idAnswer("12345678", "AE-20417"))
	e.fake.set("doubts", []any{anID{"field": "account", "why": "It may be the other one", "printed": "", "others": []any{}}})
	id := e.file(t, "Account 12345678, reference AE-20417")
	e.status(t, id, "needs_look")
	if got := e.held(t, id, "account"); got != "" {
		t.Errorf("filed on %q", got)
	}
}

func TestUndoTakesBackAnIBANThatAPaperTaught(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	s := store.New(e.db)
	ctx := context.Background()
	// The account is the person's own making: their undo is to drop it again.
	e.fake.set("account", idAnswer(""))
	first := e.file(t, "A letter")
	if _, err := s.Edit(ctx, e.alex, first, api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": {IDs: []string{"12345678"}}}}); err != nil {
		t.Fatal(err)
	}
	e.fake.set("account", idAnswer(testIBAN))
	taught := e.file(t, "Account "+testIBAN)

	undo := func(doc int64) {
		t.Helper()
		var entry int64
		if _, err := fmt.Sscan(e.str(t, `SELECT MAX(id) FROM history WHERE document_id = ? AND field = 'account'`, doc), &entry); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Undo(ctx, e.alex, entry); err != nil {
			t.Fatal(err)
		}
	}
	ids := func() string {
		return e.str(t, `SELECT COALESCE((SELECT group_concat(shown) FROM attribute_ids), '')`)
	}
	undo(taught)
	if got := ids(); got != "12345678" {
		t.Errorf("IDs after the paper's undo = %q", got)
	}
	undo(first)
	if got := ids(); got != "" {
		t.Errorf("IDs after both undos = %q", got)
	}
}

func TestAnIBANGoesWithTheLastPaperThatUsedIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		teacherFirst, byHand bool
		want                 string
	}{
		"the teaching paper undone first": {true, false, "12345678"},
		"the teaching paper undone last":  {false, false, "12345678"},
		"added in Settings since":         {true, true, "12345678,GB65 ACME 0000 0012 3456 78"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.account(t, "12345678")
			e.fake.set("account", idAnswer(testIBAN))
			papers := []int64{e.file(t, "Account "+testIBAN), e.file(t, "Again "+testIBAN)}
			if !c.teacherFirst {
				slices.Reverse(papers)
			}
			if c.byHand {
				e.exec(t, `UPDATE attribute_ids SET by_hand = 1 WHERE shown = ?`, testIBAN)
			}
			e.undoAccount(t, papers[0])
			if got := e.ids(t); got != "12345678,"+testIBAN {
				t.Errorf("IDs while a paper prints it = %q", got)
			}
			e.undoAccount(t, papers[1])
			if got := e.ids(t); got != c.want {
				t.Errorf("IDs with both undone = %q", got)
			}
		})
	}
}

func TestUndoKeepsAnIBANThatAPersonGaveOnAnotherPaper(t *testing.T) {
	t.Parallel()
	for name, undone := range map[string]bool{"their answer stands": false, "their answer is undone too": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.account(t, "12345678")
			e.fake.set("account", idAnswer(testIBAN))
			e.undoAccount(t, e.file(t, "Account "+testIBAN))

			e.fake.set("account", idAnswer(""))
			theirs := e.file(t, "A letter")
			if _, err := store.New(e.db).Edit(context.Background(), e.alex, theirs, api.PatchRequest{
				Attributes: map[string]api.AttributeChange{"account": {IDs: []string{"12345678", testIBAN}}}}); err != nil {
				t.Fatal(err)
			}
			e.fake.set("account", idAnswer(testIBAN))
			again := e.file(t, "Again "+testIBAN)
			want := "12345678," + testIBAN
			if undone {
				e.undoAccount(t, theirs)
				want = "12345678"
			}
			e.undoAccount(t, again)
			if got := e.ids(t); got != want {
				t.Errorf("IDs = %q, want %q", got, want)
			}
		})
	}
}

func TestPuttingBackAPaperThatTaughtAnIBANReturnsItToTheAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "12345678")
	e.fake.set("account", idAnswer(testIBAN))
	paper := e.file(t, "Account "+testIBAN)
	e.undoAccount(t, paper) // the undo, written down as Claude's is
	e.undoAccount(t, paper) // and the undo of that
	if got := e.str(t, `SELECT group_concat(v.name) FROM document_values j JOIN attribute_values v ON v.id = j.value_id WHERE j.document_id = ?`, paper); got != "12345678" {
		t.Errorf("on %q", got)
	}
	if got := e.ids(t); got != "12345678,"+testIBAN {
		t.Errorf("IDs = %q", got)
	}
}

func (e *env) ids(t *testing.T) string {
	t.Helper()
	return e.str(t, `SELECT COALESCE(group_concat(shown), '') FROM (SELECT shown FROM attribute_ids ORDER BY value_id, norm)`)
}

// undoAccount takes back the newest change of the paper's account, and writes
// that down, so that it can be taken back in turn.
func (e *env) undoAccount(t *testing.T, doc int64) {
	t.Helper()
	var entry int64
	if _, err := fmt.Sscan(e.str(t, `SELECT MAX(id) FROM history WHERE document_id = ? AND field = 'account'`, doc), &entry); err != nil {
		t.Fatal(err)
	}
	claude := e.alex
	claude.ViaClaude = true
	if _, _, err := store.New(e.db).UndoAsOne(context.Background(), claude, entry); err != nil {
		t.Fatal(err)
	}
}
