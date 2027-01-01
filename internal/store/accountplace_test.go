package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
)

// waterBill prints two numbers, of which the second is the customer's.
func waterBill(customer string) string {
	return "Harbour Water\nSupply point 7001 2233 4455\nYour customer number: " + customer + "\nTotal 40.00"
}

// numbered adds a document of sender 10 with this text, which waits only to be
// told its account. more is run on it, with its id as ?1.
func numbered(t *testing.T, s *Store, id int64, text string, more ...string) int64 {
	t.Helper()
	for _, q := range append([]string{
		`INSERT INTO documents (id, collection_id, owner_id, title, doc_date, sender_id, status, step, reason, doubts, sha256, source, created_at, updated_at)
			VALUES (?1, 1, 1, 'Bill', '2022-04-02', 10, 'needs_look', 'retry', 'Two numbers are printed on it.',
			'[{"field":"account","why":"Two numbers are printed on it.","accounts":[{"value":0,"ids":["7001 2233 4455"]}]}]', printf('%064d', ?1), 'upload', 1, 1)`,
		`UPDATE documents SET doubt = 1 WHERE id = ?1`,
		`INSERT INTO pages (document_id, page, text, source) VALUES (?1, 1, '` + text + `', 'ai')`,
	}, more...) {
		if _, err := s.db.W.Exec(q, id); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return id
}

// shows says, as p does on the Review card, which number is the account.
func shows(t *testing.T, s *Store, p authz.Principal, id int64, number string) api.DocumentResponse {
	t.Helper()
	c := api.AttributeChange{ID: &number}
	if number == "" {
		c = api.AttributeChange{Clear: true}
	}
	out, err := s.Edit(context.Background(), p, id, api.PatchRequest{Attributes: map[string]api.AttributeChange{"account": c}, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func onAccount(t *testing.T, s *Store, id int64) string {
	t.Helper()
	return one[string](t, s, `SELECT d.status || ' ' || COALESCE((SELECT v.printed FROM document_values v JOIN attributes a ON a.id = v.attribute_id
		WHERE v.document_id = d.id AND a.key = 'account'), '') FROM documents d WHERE d.id = ?`, id)
}

// accounts is all that undoing an answer about one has to bring back.
func accounts(t *testing.T, s *Store) string {
	t.Helper()
	return one[string](t, s, `SELECT group_concat(id || status || step || reason || doubts || doubt, char(10)) FROM documents`) +
		one[string](t, s, `SELECT COALESCE(group_concat(document_id || ' ' || attribute_id || ' ' || value_id || ' ' || printed), '') FROM document_values`) +
		one[string](t, s, `SELECT COALESCE(group_concat(norm || ' ' || value_id), '') FROM attribute_ids`) +
		one[string](t, s, `SELECT COALESCE(group_concat(document_id || ' ' || attribute_id), '') FROM document_by_hand`)
}

// placedOn is what a new document of the sender is given, "" where it is not told.
func placedOn(t *testing.T, s *Store, id int64) (given string, value int64) {
	t.Helper()
	err := s.db.Write(context.Background(), func(tx *sql.Tx) error {
		set, err := attributes.Load(context.Background(), tx)
		if err != nil {
			return err
		}
		a, ok := set.ByKey("account")
		if !ok {
			t.Fatal("no account attribute")
		}
		given, value, err = PlacedAccount(context.Background(), tx, a, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return given, value
}

const waitsForIt = "needs_look "

// billed is dated with accounts turned on.
func billed(t *testing.T) *Store {
	t.Helper()
	s := dated(t)
	exec(t, s, "UPDATE attributes SET enabled = 1 WHERE key = 'account'")
	return s
}

func TestAnAccountShownOnOnePaperFilesTheSendersOthersAndOneUndoTakesAllOfItBack(t *testing.T) {
	ctx := context.Background()
	s := billed(t)
	numbered(t, s, 101, waterBill("512 340 981"))
	numbered(t, s, 102, waterBill("512 340 981"))
	numbered(t, s, 103, "Harbour Water, final notice\n| YOUR CUSTOMER NUMBER | 836227104 |\nSupply point 7001 2233 4455")
	left := map[int64]string{
		110: "Harbour Water\nSupply point 7001 2233 4455\n512 340 981",
		111: waterBill("512 340 981"),
		112: waterBill("512 340 981"),
		113: waterBill("512 340 981") + "\nYour customer number: 836 227 104",
		114: waterBill("512 340 981 22"),
		115: waterBill("512 340 982"),
		116: waterBill("512 340 981"),
	}
	for id, text := range left {
		numbered(t, s, id, text)
	}
	exec(t, s, `UPDATE documents SET sender_id = 11 WHERE id = 111`)
	exec(t, s, `UPDATE documents SET doubts = json_insert(doubts, '$[#]', json('{"field":"tag","why":"Two fit"}')) WHERE id = 112`)
	exec(t, s, `UPDATE documents SET reason = 'The name on it is smudged' WHERE id = 116`)
	exec(t, s, `UPDATE documents SET doubt = 1 WHERE id = 116`)
	was := accounts(t, s)

	got := shows(t, s, boss, 101, "512 340 981")
	if o := got.FiledAlong; o == nil || o.Others != 2 || o.DayFirst != nil || o.Against {
		t.Fatalf("filed_along = %+v", o)
	}
	for id, want := range map[int64]string{101: "ready 512 340 981", 102: "ready 512 340 981", 103: "ready 836227104"} {
		if now := onAccount(t, s, id); now != want {
			t.Errorf("document %d is %q, want %q", id, now, want)
		}
	}
	for id, text := range left {
		if now := onAccount(t, s, id); now != waitsForIt {
			t.Errorf("document %d is %q, want it waiting: %q", id, now, text)
		}
	}
	doc, err := s.Get(ctx, boss, 102)
	if err != nil {
		t.Fatal(err)
	}
	if h := doc.History; len(h) != 1 || h[0].Who != "Alex" || !h[0].CanUndo || !strings.Contains(h[0].What, accountRead) {
		t.Errorf("history: %+v", h)
	}

	out, err := s.UndoBatch(ctx, boss, got.FiledAlong.Batch)
	if err != nil || out.Count != 3 {
		t.Fatalf("undone %d, %v", out.Count, err)
	}
	if now := accounts(t, s); now != was {
		t.Errorf("undone it is\n%s\nwant\n%s", now, was)
	}
	if doc, err := s.Get(ctx, boss, 101); err != nil || doc.FiledAlong != nil {
		t.Errorf("still offered: %+v, %v", doc.FiledAlong, err)
	}
	// Given again, it files them again.
	if o := shows(t, s, boss, 101, "512 340 981").FiledAlong; o == nil || o.Others != 2 {
		t.Errorf("given again, filed_along = %+v", o)
	}
}

func TestAnAnswerAboutAnAccountNeitherChangesNorCountsWhatThePersonMayNotSee(t *testing.T) {
	s := billed(t)
	for id := int64(101); id <= 103; id++ {
		numbered(t, s, id, waterBill("512 340 981"))
	}
	exec(t, s, "UPDATE documents SET collection_id = 2, owner_id = 2 WHERE id = 103")
	alone := authz.Principal{UserID: 1, Perms: authz.View | authz.Edit, Collections: []int64{1}}
	if o := shows(t, s, alone, 101, "512 340 981").FiledAlong; o == nil || o.Others != 1 {
		t.Errorf("filed_along = %+v", o)
	}
	if now := onAccount(t, s, 103); now != waitsForIt {
		t.Errorf("one out of sight is %q", now)
	}
}

func TestAPaperTakenOffAnAccountAloneStaysWithThePerson(t *testing.T) {
	s := billed(t)
	for id := int64(101); id <= 103; id++ {
		numbered(t, s, id, waterBill("512 340 981"))
	}
	shows(t, s, boss, 101, "512 340 981")
	takeBack(t, s, 102, "account")
	numbered(t, s, 104, waterBill("512 340 981"))
	if o := shows(t, s, boss, 104, "512 340 981").FiledAlong; o != nil {
		t.Errorf("filed_along = %+v", o)
	}
	if now := onAccount(t, s, 102); now != waitsForIt {
		t.Errorf("the one taken back is %q", now)
	}
}

func TestAnAccountPutRightIsAgainstWhatItFiledUntilPutBack(t *testing.T) {
	s := billed(t)
	numbered(t, s, 101, waterBill("512 340 981"))
	numbered(t, s, 102, waterBill("836 227 104"))
	shows(t, s, boss, 101, "512 340 981")
	for _, number := range []string{"7001 2233 4455", "512 340 981"} {
		doc := shows(t, s, boss, 101, number)
		if o := doc.FiledAlong; o == nil || o.Others != 1 || o.Against != (number == "7001 2233 4455") {
			t.Errorf("on %s, filed_along = %+v", number, o)
		}
	}
}

// How later papers of a sender are read once one was answered.
func TestTheAccountOfALaterPaperIsReadWhereItWasShown(t *testing.T) {
	const known, iban = "512 340 981", "GB29 NWBK 6016 1331 9268 19"
	for name, c := range map[string]struct {
		text  string
		first func(t *testing.T, s *Store)
		want  string
		known bool
	}{
		"the same number": {text: waterBill("512340981"), want: "512340981", known: true},
		"an IBAN misread": {text: waterBill("836 227 104") + "\nIBAN: GB29 NWBK 6016 1375 0268 19", first: func(t *testing.T, s *Store) {
			exec(t, s, "UPDATE documents SET sender_id = 11 WHERE id = 101")
			numbered(t, s, 105, "IBAN: "+iban)
			shows(t, s, boss, 105, iban)
		}},
		"after a misread one was typed right": {text: waterBill("836 227 104"), want: "836 227 104", known: true, first: func(t *testing.T, s *Store) {
			numbered(t, s, 105, waterBill("512 340 987"))
			shows(t, s, boss, 105, known)
		}},
		"a new one":                     {text: waterBill("836 227 104"), want: "836 227 104"},
		"other words":                   {text: "Reference: 836 227 104"},
		"not of that length":            {text: waterBill("836 227 1045")},
		"two there":                     {text: waterBill("836 227 104") + "\nYour customer number: 512 340 981"},
		"two there, spaced differently": {text: waterBill("512 340 981") + "\nYour customer number: 836-227-104"},
		"two there, one in one piece":   {text: waterBill("836227104") + "\nYour customer number: 5123 409 81"},
		"twice the same there":          {text: waterBill("836 227 104") + "\nYour customer number: 836227104", want: "836 227 104"},
		"one digit off, on one scan":    {text: waterBill("512 340 987")},
		"one digit off, on two papers":  {text: waterBill("512 340 987"), want: "512 340 987", first: func(t *testing.T, s *Store) { numbered(t, s, 105, waterBill("512 340 987")) }},
		"one digit off, the other paper's sender a guess": {text: waterBill("512 340 987"), first: func(t *testing.T, s *Store) {
			numbered(t, s, 105, waterBill("512 340 987"))
			unsure(t, s, 105, Unsure{Guessed: []string{"sender"}})
		}},
		"one digit off, not scanned": {text: waterBill("512 340 987"), want: "512 340 987", first: func(t *testing.T, s *Store) {
			exec(t, s, "UPDATE pages SET source = 'layer' WHERE document_id = 200")
		}},
		"somebody else's account": {text: waterBill("836 227 104"), first: func(t *testing.T, s *Store) {
			numbered(t, s, 105, waterBill("836 227 104"), "UPDATE documents SET sender_id = 11 WHERE id = ?1")
			shows(t, s, boss, 105, "836 227 104")
		}},
		"the end of a known IBAN": {text: waterBill("331 926 819"), first: func(t *testing.T, s *Store) {
			numbered(t, s, 105, "Pay to "+iban)
			shows(t, s, boss, 105, iban)
		}},
		"after an answer that it is none": {text: waterBill("836 227 104"), first: func(t *testing.T, s *Store) {
			numbered(t, s, 105, waterBill("836 227 104"))
			exec(t, s, "INSERT INTO document_by_hand SELECT 105, id FROM attributes WHERE key = 'account'")
		}},
		"after an answer that it is the other": {text: waterBill("836 227 104"), first: func(t *testing.T, s *Store) {
			numbered(t, s, 105, waterBill("836 227 104"))
			shows(t, s, boss, 105, "7001 2233 4455")
		}},
		"after an answer that it is the other, spaced differently": {text: waterBill("640 118 253"), first: func(t *testing.T, s *Store) {
			numbered(t, s, 105, waterBill("836-227-104"))
			shows(t, s, boss, 105, "7001 2233 4455")
		}},
		"after an answer that it is none, spaced differently": {text: waterBill("640 118 253"), first: func(t *testing.T, s *Store) {
			numbered(t, s, 105, waterBill("8362 271 04"))
			exec(t, s, "INSERT INTO document_by_hand SELECT 105, id FROM attributes WHERE key = 'account'")
		}},
		"once the answer is taken back": {text: waterBill("836 227 104"), first: func(t *testing.T, s *Store) { takeBack(t, s, 101, "account") }},
		"once Claude changed it": {text: waterBill("836 227 104"), first: func(t *testing.T, s *Store) {
			exec(t, s, "UPDATE history SET via_claude = 1 WHERE document_id = 101 AND field = 'account'")
		}},
		"with no sender": {text: waterBill("836 227 104"), first: func(t *testing.T, s *Store) { exec(t, s, "UPDATE documents SET sender_id = NULL WHERE id = 200") }},
	} {
		t.Run(name, func(t *testing.T) {
			s := billed(t)
			numbered(t, s, 101, waterBill(known))
			shows(t, s, boss, 101, known)
			numbered(t, s, 200, c.text)
			if c.first != nil {
				c.first(t, s)
			}
			if got, value := placedOn(t, s, 200); got != c.want || (value != 0) != c.known {
				t.Errorf("given %q of account %d, want %q", got, value, c.want)
			}
		})
	}
}

func TestWhereANumberStandsOnItsLine(t *testing.T) {
	for _, c := range []struct{ line, id, words string }{
		{"Your customer number: 512 340 981", "512 340 981", "your customer number"},
		{"| **Número de cliente** | 512340981 | 02/04/2022 |", "512340981", "numero de cliente"},
		{"Page 2 of 3, a very long line of words before Account No. 512-340-981.", "512-340-981", "line of words before account no"},
		{"Policy W1234567", "W1234567", "policy"},
		{"Account 512340981\t40.00", "512340981", "account"},
		{"Account 512340981 for your records", "512340981", "account"},
		{"Account 512340981 – Mr Example", "512340981", "account"},
		{"No 512340981", "512340981", ""},
		{"Account 12 512340981", "512340981", ""},
		{"512340981 is your account", "512340981", ""},
		{"Account 512340981/01", "512340981", ""},
		{"Account 512340981 / 01", "512340981", ""},
		{"Account 512340981-A", "512340981", ""},
		{"Account 512340981/A", "512340981", ""},
		{"Account 512340981_22", "512340981", ""},
		{"Account 512340981+22", "512340981", ""},
		{"Account A-512340981", "512340981", ""},
		{"Account A/512340981", "512340981", ""},
		{"Account A 512340981", "512340981", ""},
		{"Account A-512340981", "A-512340981", "account"},
		{"Account A – 512340981", "512340981", ""},
		{"Account n° 512340981", "512340981", "account"},
		{"Cliente n.º 512340981", "512340981", "cliente"},
		{"Contrato N.º 512340981 e outro", "512340981", "contrato"},
		{"Client n 512340981 a partir de hoje", "512340981", "client"},
		{"Account N: 512340981", "512340981", "account"},
		{"Account 512340981 A", "512340981", ""},
		{"Account 512340981 22", "512340981", ""},
		{"Account 512340981,50", "512340981", ""},
		{"Account 5123409812", "512340981", ""},
		{"Account 512\t340981", "512340981", ""},
		{"Account:\n512340981", "512340981", ""},
	} {
		p := places{}
		p.learn(c.line, c.id)
		var words []string
		p.each(c.line, func(id, said string, _ bool) {
			if id != c.id {
				t.Errorf("%q: found %q", c.line, id)
			}
			words = append(words, said)
		})
		if want := slices.DeleteFunc([]string{c.words}, func(w string) bool { return w == "" }); !slices.Equal(words, want) {
			t.Errorf("%q: %q stands after %q, want %q", c.line, c.id, words, want)
		}
	}
}

// Only a number parted as the one that was shown is another of its kind.
func TestADateOrAnotherNumberInThePlaceOfAnAccountIsNone(t *testing.T) {
	for _, c := range []struct{ shown, printed, want string }{
		{"512 340 981", "836 227 104", "836 227 104"},
		{"512 340 981", "836227104", "836227104"},
		{"512-340-981", "836–227–104", "836–227–104"},
		{"512340981", "836227104", "836227104"},
		{"512340981", "836 227 104", ""},
		{"512 340 981", "836-227-104", ""},
		{"512 340 981", "8362271 04 November 2022", ""},
		{"512 340 981", "8362271 22 Example Street", ""},
		{"512 340 981", "8362271\t12\tunits", ""},
		{"512 340 981", "836 227 104 22", ""},
		{"512 340 981", "836 227 104-A", ""},
		{"51234098", "02.04.2022", ""},
		{"51234098", "2022-04-02", ""},
		{"51234098", "02 04 2022", ""},
		{"512340", "5123.40", ""},
		{"512340", "5,123.40", ""},
		{"512340981", "A-836227104", ""},
		{"512 340 981", "K-836 227 104", ""},
	} {
		p := places{}
		p.learn(waterBill(c.shown), c.shown)
		var there spotted
		there.look(p, waterBill(c.printed))
		if there.several || there.id != c.want {
			t.Errorf("after %q, %q is read as %q, want %q", c.shown, c.printed, there.id, c.want)
		}
	}
}

func TestAnAccountAndADateAnsweredTogetherAreEachToldWhenPutRight(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ field, to string }{{"account", "7001 2233 4455"}, {"date", february}} {
		s := billed(t)
		stamped(t, s, 101, april, stampLine+"\n"+waterBill("512 340 981"),
			`UPDATE documents SET doubts = json_insert(doubts, '$[#]', json('{"field":"account","why":"Two numbers are printed on it."}')) WHERE id = ?1`)
		stamped(t, s, 102, april, stampLine)
		numbered(t, s, 103, waterBill("836 227 104"))
		date, number := april, "512 340 981"
		put := func() *api.FiledAlong {
			t.Helper()
			out, err := s.Edit(ctx, boss, 101, api.PatchRequest{Date: &date, Attributes: map[string]api.AttributeChange{"account": {ID: &number}}, Confirm: true})
			if err != nil {
				t.Fatal(err)
			}
			return out.FiledAlong
		}
		if o := put(); o == nil || o.Others != 2 || o.DayFirst != nil || o.Against {
			t.Fatalf("filed_along = %+v", o)
		}
		if c.field == "date" {
			date = c.to
		} else {
			number = c.to
		}
		if o := put(); o == nil || !o.Against {
			t.Errorf("with the %s put right, filed_along = %+v", c.field, o)
		}
	}
}

func TestADateIsStillSettledOnceAnAccountWasTakenBack(t *testing.T) {
	s := billed(t)
	numbered(t, s, 101, waterBill("512 340 981"))
	numbered(t, s, 102, waterBill("512 340 981")+"\nRECEIVED 04/02/2022 by post\nRECEIVED 25/02/2022 by post")
	shows(t, s, boss, 101, "512 340 981")
	takeBack(t, s, 102, "account")
	other, _ := classify.Exchanged(april)
	exec(t, s, `UPDATE documents SET reason = 'The date reads two ways', doubts = '[{"field":"date","why":"The date reads two ways","others":[{"value":"`+other+`"}]}]' WHERE id = 102`)
	exec(t, s, `UPDATE documents SET doubt = 1 WHERE id = 102`)
	if now := arrives(t, s, 102); now != isFebruary {
		t.Errorf("it is %q, want %q", now, isFebruary)
	}
}

func TestAnAnswerThroughClaudeFilesNoOtherPaper(t *testing.T) {
	s := billed(t)
	numbered(t, s, 101, waterBill("512 340 981"))
	shows(t, s, boss, 101, "512 340 981")
	numbered(t, s, 102, waterBill("512 340 981"))
	numbered(t, s, 103, waterBill("512 340 981"))
	claude := boss
	claude.ViaClaude = true
	if o := shows(t, s, claude, 103, "512 340 981").FiledAlong; o != nil || onAccount(t, s, 102) != waitsForIt {
		t.Errorf("filed_along = %+v, the other is %q", o, onAccount(t, s, 102))
	}
}

func TestOnlyTheLatestAnswersTeach(t *testing.T) {
	s := billed(t)
	number := func(id int64) string { return fmt.Sprintf("%d 340 981", id) }
	numbered(t, s, 101, waterBill(number(101)))
	shows(t, s, boss, 101, "7001 2233 4455")
	for id := int64(102); id < 102+taughtBy; id++ {
		if id == 101+taughtBy {
			numbered(t, s, 200, waterBill("836 227 104"))
			if got, _ := placedOn(t, s, 200); got != "" {
				t.Errorf("given %q while an answer speaks against it", got)
			}
		}
		numbered(t, s, id, waterBill(number(id)))
		shows(t, s, boss, id, number(id))
	}
	if got, _ := placedOn(t, s, 200); got != "836 227 104" {
		t.Errorf("given %q once that answer is an old one", got)
	}
}

func TestAGuessedSenderTeachesNoAccountPlaceAndTakesNone(t *testing.T) {
	for name, guessed := range map[string]int64{"on the answered paper": 101, "on the other": 102} {
		t.Run(name, func(t *testing.T) {
			s := billed(t)
			numbered(t, s, 101, waterBill("512 340 981"))
			numbered(t, s, 102, waterBill("836 227 104"))
			unsure(t, s, guessed, Unsure{Guessed: []string{"sender"}})
			shows(t, s, boss, 101, "512 340 981")
			if now := onAccount(t, s, 102); now != waitsForIt {
				t.Errorf("filed along: %q", now)
			}
			if given, _ := placedOn(t, s, 102); given != "" {
				t.Errorf("given %q", given)
			}
			exec(t, s, fmt.Sprintf(knownSender, guessed))
			if given, _ := placedOn(t, s, 102); given != "836 227 104" {
				t.Errorf("with the sender set, given %q", given)
			}
		})
	}
}

// accountOf900 makes account 900 with these papers on it.
func accountOf900(t *testing.T, s *Store, docs ...int64) {
	t.Helper()
	exec(t, s, `INSERT INTO attribute_values (id, attribute_id, name) SELECT 900, id, '512340981' FROM attributes WHERE key = 'account'`)
	for _, doc := range docs {
		exec(t, s, fmt.Sprintf(`INSERT INTO document_values (document_id, attribute_id, value_id, one)
			SELECT %d, id, 900, 1 FROM attributes WHERE key = 'account'`, doc))
	}
}

// strange is whether account 900 has only the papers of other senders than doc's.
func strange(t *testing.T, s *Store, doc int64) (yes bool) {
	t.Helper()
	if err := s.db.Write(context.Background(), func(tx *sql.Tx) error {
		set, err := attributes.Load(context.Background(), tx)
		if err != nil {
			return err
		}
		a, _ := set.ByKey("account")
		yes, err = OnlyOthers(context.Background(), tx, a, doc, 900)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return yes
}

func TestAGuessedSenderNeitherVouchesForAnAccountNorIsVouchedFor(t *testing.T) {
	s := billed(t)
	for id := int64(101); id <= 103; id++ {
		numbered(t, s, id, "Harbour Water")
	}
	exec(t, s, `UPDATE documents SET sender_id = 11 WHERE id = 101`)
	accountOf900(t, s, 101, 102)
	if strange(t, s, 103) {
		t.Error("the sender's own paper did not vouch")
	}
	unsure(t, s, 102, Unsure{Guessed: []string{"sender"}})
	if !strange(t, s, 103) {
		t.Error("a guessed sender vouched")
	}
	exec(t, s, fmt.Sprintf(knownSender, 102))
	unsure(t, s, 103, Unsure{Guessed: []string{"sender"}})
	if !strange(t, s, 103) {
		t.Error("a guessed sender was vouched for")
	}
}

func TestAGuessedAccountNeitherVouchesForTheSenderNorSpeaksAgainstIt(t *testing.T) {
	s := billed(t)
	for id := int64(101); id <= 103; id++ {
		numbered(t, s, id, "Harbour Water")
	}
	exec(t, s, `UPDATE documents SET sender_id = 11 WHERE id = 101`)
	accountOf900(t, s, 101, 102)
	unsure(t, s, 102, Unsure{Guessed: []string{"account"}})
	if !strange(t, s, 103) {
		t.Error("the sender's paper that is only guessed to be on the account vouched")
	}
	exec(t, s, `DELETE FROM document_values WHERE document_id = 102`)
	unsure(t, s, 101, Unsure{Guessed: []string{"account"}})
	if strange(t, s, 103) {
		t.Error("another sender's paper that is only guessed to be on the account counted")
	}
}

// The sender's earlier answer still holds, but this one is given on a paper that may not be the sender's.
func TestAnAnswerOnAPaperWithAGuessedSenderFilesNoOtherByItsAccount(t *testing.T) {
	s := billed(t)
	numbered(t, s, 101, waterBill("512 340 981"))
	shows(t, s, boss, 101, "512 340 981")
	numbered(t, s, 102, waterBill("836 227 104"), guessedSender)
	numbered(t, s, 103, waterBill("640 118 253"))
	shows(t, s, boss, 102, "836 227 104")
	if now := onAccount(t, s, 103); now != waitsForIt {
		t.Errorf("filed along: %q", now)
	}
}
