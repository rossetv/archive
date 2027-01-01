package pipeline

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/store"
)

// putOn puts the paper on the account that e.account made with this first ID.
func (e *env) putOn(t *testing.T, doc int64, account string) {
	t.Helper()
	e.exec(t, `INSERT INTO document_values (document_id, attribute_id, value_id, one, printed)
		SELECT ?, attribute_id, id, 1, name FROM attribute_values WHERE name = ?`, doc, account)
}

func (e *env) guessed(t *testing.T, doc int64, keys ...string) {
	t.Helper()
	if err := e.db.Write(context.Background(), func(tx *sql.Tx) error {
		return store.SetUnsure(context.Background(), tx, doc, store.Unsure{Guessed: keys})
	}); err != nil {
		t.Fatal(err)
	}
}

// untouched makes accounts as filing does, no person having had a hand in them.
func (e *env) untouched(t *testing.T, ids ...string) {
	t.Helper()
	e.account(t, ids...)
	e.exec(t, `UPDATE attribute_ids SET by_hand = 0 WHERE norm = ?`, idmatch.Norm(ids[0]))
}

// onAGuess is an account that only a guess put a paper on.
func (e *env) onAGuess(t *testing.T, id string) int64 {
	t.Helper()
	e.untouched(t, id)
	doc := e.filed(t, e.alex.UserID, "Acme Energy", "Statement", "Statement")
	e.putOn(t, doc, id)
	e.guessed(t, doc, "account")
	return doc
}

func (e *env) accounts(t *testing.T) string {
	t.Helper()
	return e.str(t, `SELECT COUNT(*) FROM attribute_values WHERE attribute_id = (SELECT id FROM attributes WHERE key = 'account')`)
}

func TestAnAccountCountsOnceASurePaperOrAPersonStandsBehindIt(t *testing.T) {
	t.Parallel()
	const id = "512340981"
	paper := func(e *env, t *testing.T) int64 {
		doc := e.filed(t, e.alex.UserID, "Acme Energy", "Statement", "Statement")
		e.putOn(t, doc, id)
		return doc
	}
	change := func(kind, column string) func(*env, *testing.T) {
		return func(e *env, t *testing.T) {
			e.exec(t, `INSERT INTO value_changes (batch, at, via_claude, kind, action, old_id, old_name, new_id, documents)
				SELECT 'b', 1, 0, ?, 'merge', 0, '', 0, 0`, kind)
			e.exec(t, `UPDATE value_changes SET `+column+` = (SELECT id FROM attribute_values WHERE name = ?)`, id)
		}
	}
	for name, c := range map[string]struct {
		do    func(*env, *testing.T)
		known bool
	}{
		"no paper and untouched": {func(*env, *testing.T) {}, false},
		"on a guess alone":       {func(e *env, t *testing.T) { e.guessed(t, paper(e, t), "account") }, false},
		"on a sure paper":        {func(e *env, t *testing.T) { paper(e, t) }, true},
		"on a sure paper besides the guess": {func(e *env, t *testing.T) {
			e.guessed(t, paper(e, t), "account")
			paper(e, t)
		}, true},
		"on a sure paper in the Trash": {func(e *env, t *testing.T) {
			e.exec(t, `UPDATE documents SET trashed_at = 1 WHERE id = ?`, paper(e, t))
		}, true},
		"on a guess a person has since set": {func(e *env, t *testing.T) {
			doc := paper(e, t)
			e.guessed(t, doc, "account")
			e.exec(t, `INSERT INTO document_by_hand (document_id, attribute_id) SELECT ?, id FROM attributes WHERE key = 'account'`, doc)
		}, true},
		"an ID added by hand": {func(e *env, t *testing.T) { e.exec(t, `UPDATE attribute_ids SET by_hand = 1`) }, true},
		"given a name": {func(e *env, t *testing.T) {
			e.exec(t, `UPDATE attribute_values SET own_name = 'The flat' WHERE name = ?`, id)
		}, true},
		"named otherwise than by an ID": {func(e *env, t *testing.T) {
			e.exec(t, `UPDATE attribute_values SET name = 'The flat' WHERE name = ?`, id)
		}, true},
		"with another name": {func(e *env, t *testing.T) {
			e.exec(t, `INSERT INTO attribute_aliases (attribute_id, name, value_id) SELECT attribute_id, 'Flat', id FROM attribute_values WHERE name = ?`, id)
		}, true},
		"changed from":                    {change("account", "old_id"), true},
		"changed into":                    {change("account", "new_id"), true},
		"a change of another kind's list": {change("sender", "old_id"), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.untouched(t, id)
			c.do(e, t)
			set, err := attributes.Load(context.Background(), e.db.R)
			if err != nil {
				t.Fatal(err)
			}
			x, _ := set.ByKey("account")
			book, err := readIDs(context.Background(), e.db.R, x)
			if err != nil {
				t.Fatal(err)
			}
			if got := book.known[book.owner[idmatch.Norm(id)]]; got != c.known {
				t.Errorf("known = %v, want %v", got, c.known)
			}
		})
	}
}

func TestAnAccountOnAGuessAloneIsNotToldToTheModel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	doc := e.onAGuess(t, "AE-20417")
	e.file(t, "Your reference AE-20417")
	if strings.Contains(e.lastBody(), `known_ids\":`) {
		t.Error("a number that was only guessed is sent as known")
	}
	e.exec(t, `DELETE FROM document_guessed WHERE document_id = ?`, doc)
	e.file(t, "Again your reference AE-20417")
	if !strings.Contains(e.lastBody(), `known_ids\":`) {
		t.Error("a number a sure paper has is not sent as known")
	}
}

func TestANumberOneOffAGuessedAccountIsNoMisreading(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.onAGuess(t, "1234 5678")
	e.fake.set("account", idAnswer("1234 5679"))
	e.fake.mu.Lock()
	e.fake.ocrText = "Account 1234 5679"
	e.fake.mu.Unlock()
	id := e.upload(t, "scan.jpg", jpegPhoto())
	e.jobsIdle(t)
	e.status(t, id, "ready")
	if got := e.held(t, id, "account"); got != "1234 5679" {
		t.Errorf("account = %q", got)
	}
}

func TestANumberGuessedAgainIsTheSameAccount(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		has, prints string
		also        func(*env, *testing.T)
	}{
		// Spaced otherwise than the name, so that only the number can match.
		"as before":              {"512340981", "5123 40981", nil},
		"by the end of its IBAN": {testIBAN, "12345678", nil},
		// Renamed, it counts: the name is the person's.
		"after a rename": {"512340981", "5123 40981", func(e *env, t *testing.T) {
			e.exec(t, `UPDATE attribute_values SET own_name = 'The flat' WHERE name = ?`, "512340981")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			e.onAGuess(t, c.has)
			if c.also != nil {
				c.also(e, t)
			}
			e.fake.set("account", idAnswer(c.prints))
			id := e.file(t, "Account "+c.prints)
			e.status(t, id, "ready")
			if got := e.accounts(t); got != "1" || e.held(t, id, "account") != c.prints {
				t.Errorf("%s accounts, the paper on %q", got, e.held(t, id, "account"))
			}
		})
	}
}

func TestAGuessedAccountDoesNotCountAsASecondKnownNumber(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "AE-20417")
	e.onAGuess(t, testIBAN)
	// The guessed one is named first, by the end of its IBAN.
	e.fake.set("account", idAnswer("12345678", "AE-20417"))
	id := e.file(t, "Account 12345678, reference AE-20417")
	if got := e.held(t, id, "account"); got != "AE-20417" {
		t.Errorf("account = %q, want the one known", got)
	}
}

func TestAGuessedNumberBesideANewOneStillLeavesTheQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.onAGuess(t, "AE-20417")
	e.fake.set("account", idAnswer("99887766", "AE 20417"))
	id := e.file(t, "Account 99887766, reference AE 20417")
	e.status(t, id, "needs_look")
}

func TestAGuessedAccountLeavesADoubtAboutTheKnownOneAsItWas(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	e.on(t, "account")
	e.account(t, "AE-20417")
	e.onAGuess(t, testIBAN)
	e.fake.set("account", idAnswer("12345678", "AE-20417"))
	id := e.doubted(t, "Account 12345678, reference AE-20417", unsureOf("account"))
	e.status(t, id, "ready")
	if got := e.held(t, id, "account"); got != "AE-20417" {
		t.Errorf("account = %q, want the one known", got)
	}
}

func TestOfTwoNewNumbersTheOneGuessedBeforeIsNoSurerTheNextTime(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.on(t, "account")
	const point, customer = "70012233", "512340981"
	e.fake.set("account", idAnswer(point, customer))
	for n := range 2 {
		id := e.file(t, fmt.Sprintf("Bill %d from Acme Energy. Supply point %s Customer %s", n, point, customer))
		e.status(t, id, "ready")
		if got := e.held(t, id, "account"); got != point || e.guesses(t, id) != "account" {
			t.Errorf("bill %d: account %q, guesses %q", n, got, e.guesses(t, id))
		}
	}
	e.exec(t, `UPDATE attributes SET unsure = 'ask' WHERE key = 'account'`)
	e.status(t, e.file(t, "Bill 3 from Acme Energy. Supply point "+point+" Customer "+customer), "needs_look")
}

func TestTheGuessedAccount(t *testing.T) {
	t.Parallel()
	const number = "99887766"
	// theirs puts one paper of the new paper's sender on the account.
	theirs := func(e *env, t *testing.T, account string) int64 {
		doc := e.filed(t, e.alex.UserID, "Acme Energy", "Statement", "Statement")
		e.putOn(t, doc, account)
		return doc
	}
	others := func(e *env, t *testing.T) {
		e.account(t, number)
		e.putOn(t, e.filed(t, e.alex.UserID, "Borealis Grid", "Statement", "Statement"), number)
		theirsNot := e.filed(t, e.alex.UserID, "Acme Energy", "Statement", "Statement")
		e.account(t, "AE-20417")
		e.putOn(t, theirsNot, "AE-20417")
	}
	// Two IBANs that end in the number the paper prints.
	twoFit := func(e *env, t *testing.T) {
		e.account(t, testIBAN)
		e.account(t, likeIBAN)
	}
	type paper struct {
		why       string
		ids       []string
		offers    []string
		typed     bool // its page is no picture
		wrongID   bool
		senderOff bool
		before    func(*env, *testing.T)
		guessed   []string // details of this paper
		want      string   // the ID filed on, "" for none
		on        string   // the account that is, by its first ID, "" for a new one
	}
	printed := func(why string) paper { return paper{why: why, ids: []string{number}, want: number} }
	empty := func(why string) paper { return paper{why: why, ids: []string{number}} }
	cases := map[string]paper{
		"may be misread":                empty(whyMisread),
		"one off a known one":           empty(whyNear),
		"check digits do not add up":    empty(whyDigits),
		"an account of another sender":  empty(whySender),
		"two numbers, the model's main": printed(whyTwo),
		"several numbers":               printed(whySeveral),
		"the model doubted it":          printed(reasonUnsure),
		"wrong number":                  {why: whyTwo, ids: []string{number}, wrongID: true},
		"main not printed":              {why: whyTwo, ids: []string{"55555555"}, offers: []string{number, "44444444"}, want: number},
		"no main":                       {why: whyTwo, offers: []string{number}, want: number},
		"nothing to file":               {why: reasonUnsure},
		"a known account": {why: whyTwo, ids: []string{number}, want: number, on: number,
			before: func(e *env, t *testing.T) { e.account(t, number) }},
		"one off a known one, on a scan": {why: whyTwo, ids: []string{number},
			before: func(e *env, t *testing.T) { e.account(t, "99887767") }},
		"one off a known one, on a typed page": {why: whyTwo, ids: []string{number}, want: number, typed: true,
			before: func(e *env, t *testing.T) { e.account(t, "99887767") }},
		"one off a guessed one": {why: whyTwo, ids: []string{number}, want: number,
			before: func(e *env, t *testing.T) { e.onAGuess(t, "99887767") }},
		"itself only guessed before, and one off a known one": {why: whyTwo, ids: []string{number},
			before: func(e *env, t *testing.T) { e.onAGuess(t, number); e.account(t, "99887767") }},
		"an IBAN with bad check digits": {why: whyTwo, ids: []string{"GB82 WEST 1234 5698 7654 33"}},
		"only others' papers are on it": {why: whyTwo, ids: []string{number}, before: others},
		"others' papers, Sender off":    {why: whyTwo, ids: []string{number}, before: others, senderOff: true, want: number, on: number},
		"the end of two, one the sender's": {why: whyFits, ids: []string{"12345678"}, want: "12345678", on: testIBAN,
			before: func(e *env, t *testing.T) { twoFit(e, t); theirs(e, t, testIBAN) }},
		"the end of two, beside two other numbers": {why: whyTwo, ids: []string{"12345678"}, want: "12345678", on: testIBAN,
			before: func(e *env, t *testing.T) { twoFit(e, t); theirs(e, t, testIBAN) }},
		"the end of two, neither the sender's": {why: whyFits, ids: []string{"12345678"}, before: twoFit},
		"the end of two, both the sender's": {why: whyFits, ids: []string{"12345678"},
			before: func(e *env, t *testing.T) { twoFit(e, t); theirs(e, t, testIBAN); theirs(e, t, likeIBAN) }},
		"the end of two, the sender's only guessed on one": {why: whyFits, ids: []string{"12345678"},
			before: func(e *env, t *testing.T) { twoFit(e, t); e.guessed(t, theirs(e, t, testIBAN), "account") }},
		"the end of two, the other paper's sender guessed": {why: whyFits, ids: []string{"12345678"},
			before: func(e *env, t *testing.T) { twoFit(e, t); e.guessed(t, theirs(e, t, testIBAN), "sender") }},
		"the end of two, this paper's sender guessed": {why: whyFits, ids: []string{"12345678"}, guessed: []string{"sender"},
			before: func(e *env, t *testing.T) { twoFit(e, t); theirs(e, t, testIBAN) }},
		"the end of two, Sender off": {why: whyFits, ids: []string{"12345678"}, senderOff: true,
			before: func(e *env, t *testing.T) { twoFit(e, t); theirs(e, t, testIBAN) }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 2)
			e.on(t, "account")
			if c.before != nil {
				c.before(e, t)
			}
			doc := e.filed(t, e.alex.UserID, "Acme Energy", "Statement", "New")
			e.guessed(t, doc, c.guessed...)
			text := docText{all: "Numbers 99887766, 12345678, 44444444 and GB82 WEST 1234 5698 7654 33"}
			source := "ai"
			if c.typed {
				source = "text"
			}
			text.pages = []pageText{{text.all, source}}
			var offers []choice
			for _, id := range c.offers {
				offers = append(offers, choice{id: id})
			}

			var got choice
			var account string
			if err := e.db.Write(context.Background(), func(tx *sql.Tx) error {
				set, err := attributes.Load(context.Background(), tx)
				if err != nil {
					return err
				}
				cases, _, err := accountCases(context.Background(), tx, set, text)
				if err != nil {
					return err
				}
				a := &applier{p: e.p, ctx: context.Background(), tx: tx, id: doc}
				got, err = a.guessAccount(cases[0], text, classify.Value{IDs: c.ids}, c.wrongID, c.why, offers, !c.senderOff,
					authz.Principal{UserID: e.alex.UserID, Perms: authz.View, AllCollections: true})
				if err != nil || got.value == 0 {
					return err
				}
				return tx.QueryRow(`SELECT name FROM attribute_values WHERE id = ?`, got.value).Scan(&account)
			}); err != nil {
				t.Fatal(err)
			}
			if got.id != c.want || account != c.on {
				t.Errorf("filed on %q of account %q, want %q of %q", got.id, account, c.want, c.on)
			}
		})
	}
}

func TestUndoTakesBackAnIBANThatAGuessTaughtOnceItWasSure(t *testing.T) {
	t.Parallel()
	e := guessing(t)
	e.on(t, "account")
	e.onAGuess(t, "12345678")
	e.fake.set("account", idAnswer(testIBAN))
	id := e.doubted(t, "Statement, account "+testIBAN, unsureOf("account"))
	s := store.New(e.db)
	said := func() (entry int64, out string) {
		t.Helper()
		doc, err := s.Get(context.Background(), e.alex, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range doc.History {
			if h.Field == "account" {
				entry, out = h.ID, out+h.What+"\n"
			}
		}
		return entry, out
	}
	_, before := said()
	e.fake.set("doubts", []anID{})
	e.fileAgain(t, id)
	entry, after := said()
	if after != before {
		t.Errorf("the History says %q, and said %q", after, before)
	}
	if _, err := s.Undo(context.Background(), e.alex, entry); err != nil {
		t.Fatal(err)
	}
	if got := e.str(t, `SELECT group_concat(norm) FROM attribute_ids`); got != idmatch.Norm("12345678") || e.held(t, id, "account") != "" {
		t.Errorf("after the undo the account has %q, the paper %q", got, e.held(t, id, "account"))
	}
}
