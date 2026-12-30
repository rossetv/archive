package samepaper

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every paper, name and number here is made up.
const letter = `Northwind Window Company
14 Harbour Lane, Eastford
Customer number 88213
12 March 2024
Dear Mrs Avery,
Thank you for choosing our timber windows for your house. This letter is your guarantee.
We guarantee the frames against rot, warping and splitting for a period of 10 years
from the day of fitting. The sealed glass units are guaranteed against misting between
the panes for 5 years, and all handles, hinges and locks for 2 years. The guarantee
covers parts and labour. It does not cover damage caused by impact, by paint other
than the kind we supplied, or by work that somebody else has carried out on the frames.
To make a claim, write to us and quote your order, which is number 40517, and describe
what has happened. We will visit within 14 days of hearing from you and agree with you
what is to be done. Please keep this letter with the papers of your house, since the
guarantee passes to whoever owns it after you. We hope that you enjoy your new windows
for many years and that you will think of us again when the time comes for the doors.
Yours sincerely,
Robin Castell
Registered office at Quay Street, company 05528841`

const bill = `Brightwater Utilities
Statement for March 2024
Account holder Jordan Avery, 27 Meadow Row, Eastford
Account number 7301 5529
Invoice number 204417
Your water and drainage charges for the period are set out below. Please pay the amount
due by the date shown on your payment slip. If you pay by direct debit you need do
nothing, since we will collect the money from your bank as usual. If you have moved, or
the number of people in your home has changed, please tell us so that we can put your
account right. Help is available to anyone who finds it hard to pay: ring us and ask
about our support scheme, which can lower your charges or spread them over a longer time.
Standing charge 12.40
Water used 31.15
Drainage 22.08
Total due 65.63`

const contract = `Tenancy agreement
This agreement is made between Harbour Homes Limited, the landlord, and Jordan Avery,
the tenant, identity card number 48213907. The landlord lets to the tenant the flat at
9 Orchard Court, Eastford, for a term of 12 months. The rent is 850.00 each month,
payable in advance. The tenant shall pay a deposit of 980.00, which the landlord holds
until the end of the term. The tenant shall keep the flat clean and in good order, shall
not sublet any part of it and shall allow the landlord to enter at reasonable hours to
inspect it and to carry out repairs. Either party may end the agreement by giving two
months of notice in writing once the term has run for half a year.`

// edit changes each old text, which must be there, for the new one.
func edit(t *testing.T, text string, oldNew ...string) string {
	t.Helper()
	for i := 0; i < len(oldNew); i += 2 {
		if !strings.Contains(text, oldNew[i]) {
			t.Fatalf("%q is not in the text", oldNew[i])
		}
		text = strings.Replace(text, oldNew[i], oldNew[i+1], 1)
	}
	return text
}

func same(a, b string) bool {
	ok, _ := Same([]string{a}, []string{b})
	return ok
}

func TestTwoReadingsOfOneLetterAreTheSame(t *testing.T) {
	other := edit(t, letter, "guarantee.\n", "guarantee,\n", "warping", "waping", "Yours sincerely", "Yours sinccrely",
		"Harbour Lane", "HARBOUR  LANE")
	ok, digits := Same([]string{letter}, []string{other})
	if !ok || digits != nil {
		t.Fatalf("same %v, digits %v", ok, digits)
	}
}

func TestAScanThatLostItsLastLineIsTheSame(t *testing.T) {
	cut := letter[:strings.LastIndex(letter, "\n")]
	if !same(letter, cut) || !same(cut, letter) {
		t.Fatal("a letter without its footer was taken for another")
	}
}

func TestOneMisreadDigitIsReportedWithItsPages(t *testing.T) {
	second := edit(t, letter, "40517", "40577")
	ok, digits := Same([]string{"Copy for your own files", letter}, []string{second})
	if !ok || !slices.Equal(digits, []Digit{{A: "40517", B: "40577", PageA: 2, PageB: 1}}) {
		t.Fatalf("same %v, digits %+v", ok, digits)
	}
}

func TestTwoMisreadDigitsAreTooMany(t *testing.T) {
	if same(letter, edit(t, letter, "40517", "40577", "88213", "88273")) {
		t.Fatal("two differing numbers of a short letter were taken for misreads")
	}
}

func TestANumberDifferingByMoreThanADigitIsNotTheSame(t *testing.T) {
	if same(letter, edit(t, letter, "40517", "40599")) {
		t.Fatal("another order number was accepted")
	}
}

func TestScansThatEachLostAnotherNumberAreTheSame(t *testing.T) {
	full := letter + "\n" + bill + "\n" + contract
	first, third := edit(t, full, "9 Orchard", "Orchard"), edit(t, full, "48213907", "")
	for _, pair := range [][2]string{{first, full}, {full, third}, {first, third}, {third, first}} {
		if ok, digits := Same([]string{pair[0]}, []string{pair[1]}); !ok || digits != nil {
			t.Errorf("same %v, digits %v", ok, digits)
		}
	}
	misread := edit(t, third, "40517", "40577")
	if ok, digits := Same([]string{first}, []string{misread}); !ok || len(digits) != 1 {
		t.Errorf("with a misread digit besides: same %v, digits %v", ok, digits)
	}
}

func TestANumberLeftOverOnEachSideMayMakeAnotherPaper(t *testing.T) {
	full := letter + "\n" + bill + "\n" + contract
	short := letter + "\n" + contract
	for name, pair := range map[string][2]string{
		"few numbers":          {edit(t, short, "9 Orchard", "Orchard"), edit(t, short, "48213907", "")},
		"numbers of like size": {full, edit(t, full, "40517", "4099")},
		"a day":                {edit(t, full, "12 March", "March"), edit(t, full, "48213907", "")},
		"a year":               {edit(t, full, "March 2024", "March"), edit(t, full, "9 Orchard", "Orchard")},
		"a month":              {edit(t, full, "March", "Harch"), edit(t, full, "9 Orchard", "Orchard")},
		"two against one":      {edit(t, full, "9 Orchard", "Orchard", "27 Meadow", "Meadow"), edit(t, full, "48213907", "")},
		"two against two":      {edit(t, full, "9 Orchard", "Orchard", "27 Meadow", "Meadow"), edit(t, full, "48213907", "", "204417", "")},
	} {
		if same(pair[0], pair[1]) || same(pair[1], pair[0]) {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTwoMonthsOfOneBillAreNotTheSame(t *testing.T) {
	april := edit(t, bill, "March", "April", "204417", "209852", "31.15", "44.90", "65.63", "79.38")
	if same(bill, april) {
		t.Fatal("April's bill was taken for March's")
	}
}

func TestAnotherMonthNameAloneIsNotTheSame(t *testing.T) {
	for _, months := range [][2]string{
		{"March 2024", "April 2024"},
		{"março 2024", "abril 2024"},
		{"mars 2024", "mai 2024"},
		{"Januar 2024", "März 2024"},
		{"12 Mar 2024", "12 Apr 2024"},
		{"3-ago-2024", "3-set-2024"},
	} {
		if same(edit(t, bill, "March 2024", months[0]), edit(t, bill, "March 2024", months[1])) {
			t.Errorf("%s and %s taken for one bill", months[0], months[1])
		}
	}
}

func TestAContractForAnotherPersonIsNotTheSame(t *testing.T) {
	if same(contract, edit(t, contract, "Jordan Avery", "Sam Whitlock", "48213907", "59920146")) {
		t.Fatal("another person's contract was accepted")
	}
}

func TestANumberOnEachSideThatTheOtherLacksIsNotTheSame(t *testing.T) {
	if same(letter, edit(t, letter, "40517", "405170")) {
		t.Fatal("accepted")
	}
}

func TestManyNumbersMissingFromOneSideIsNotTheSame(t *testing.T) {
	// The wording is all there: only the figures of the charges are gone.
	bare := edit(t, bill, "12.40", "", "31.15", "")
	if same(bill, bare) || same(bare, bill) {
		t.Fatal("a paper missing its amounts was accepted")
	}
}

func TestALongerNewerVersionIsNotTheSame(t *testing.T) {
	longer := contract + `
The tenant is allowed one small pet with the written consent of the landlord, which shall
not be withheld without good reason. The tenant shall pay for any damage done by the pet
and shall have the carpets cleaned by a professional before leaving. Smoking is not
permitted anywhere inside the building, including the shared stairs and the cellar.`
	if same(contract, longer) {
		t.Fatal("a version with a new clause was accepted")
	}
}

func TestFormsWithoutNumbersNeedNearlyEveryWord(t *testing.T) {
	digits := strings.NewReplacer("0", "", "1", "", "2", "", "3", "", "4", "", "5", "", "6", "", "7", "", "8", "", "9", "")
	form := digits.Replace(contract)
	// About one run in ten differs: enough with numbers to go by, not without.
	other := edit(t, form, "Jordan Avery", "Sam Whitlock", "clean and in good order", "tidy and well aired")
	runs, _ := Shares([]string{form}, []string{other})
	if runs < sameRuns || runs >= sameRunsNoNumbers {
		t.Fatalf("the sample shares %.2f, outside what it is meant to show", runs)
	}
	if same(form, other) {
		t.Fatal("accepted")
	}
	if !same(form, form) {
		t.Fatal("a form is not the same as itself")
	}
}

func TestNumbersAreComparedAsAmountsNotAsTyped(t *testing.T) {
	a := edit(t, bill, "65.63", "1 204 365,63", "204417", "20-4417")
	b := edit(t, bill, "65.63", "1.204.365,63", "204417", "204417")
	ok, digits := Same([]string{a}, []string{b})
	if !ok || digits != nil {
		t.Fatalf("same %v, digits %v", ok, digits)
	}
}

func TestShortTextsAreNeverCompared(t *testing.T) {
	words := strings.Fields(letter)
	short, enough := strings.Join(words[:30], " "), strings.Join(words[:60], " ")
	if p, ok := PrintOf([]string{short}); ok || p != nil {
		t.Fatal("a print of a few words")
	}
	if same(short, short) {
		t.Fatal("a few words taken for the same paper")
	}
	if _, ok := PrintOf([]string{enough}); !ok {
		t.Fatal("no print of sixty words")
	}
}

func TestNearTellsOtherPapersApart(t *testing.T) {
	a, _ := PrintOf([]string{letter})
	b, _ := PrintOf([]string{contract})
	if !Near(a, a) || Near(a, b) || Near(a, nil) {
		t.Fatal("Near is wrong about a paper and itself, another, or none")
	}
	older := append([]byte{printVersion + 1}, a[1:]...)
	if Near(a, older) || Near(older, older) {
		t.Fatal("a print of another version was compared")
	}
}

func TestNearNeverRefusesWhatSameAccepts(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	word := func() string { return fmt.Sprintf("w%c%c%c", 'a'+r.IntN(26), 'a'+r.IntN(26), 'a'+r.IntN(26)) }
	accepted := 0
	for i := range 200 {
		words := make([]string, 100+r.IntN(900))
		for j := range words {
			words[j] = word()
		}
		other := slices.Clone(words)
		// Up to about as many misread words as Same still bears.
		for range r.IntN(len(words)/35 + 1) {
			other[r.IntN(len(other))] = word()
		}
		a, b := []string{strings.Join(words, " ")}, []string{strings.Join(other, " ")}
		if ok, _ := Same(a, b); !ok {
			continue
		}
		accepted++
		pa, _ := PrintOf(a)
		pb, _ := PrintOf(b)
		if !Near(pa, pb) {
			t.Fatalf("pair %d: Same accepts and Near refuses", i)
		}
	}
	if accepted < 100 {
		t.Fatalf("only %d pairs accepted: the check says little", accepted)
	}
}

func TestNearIsCheapEnoughForEveryPaper(t *testing.T) {
	words := make([]string, 2000)
	for i := range words {
		words[i] = fmt.Sprint("word", i)
	}
	a, _ := PrintOf([]string{strings.Join(words, " ")})
	b, _ := PrintOf([]string{strings.Join(words[1:], " ")})
	start := time.Now()
	for range 5000 {
		Near(a, b)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("5,000 comparisons took %v", d)
	}
}

const receipt = `Rent receipt
Received from Jordan Avery the sum of 850.00 for the rent of the flat at 9 Orchard Court,
Eastford, let by Harbour Homes Limited. The money was paid by bank transfer and reached us
in full. This receipt is proof of payment and should be kept with your tenancy papers, since
we do not issue a second copy. If anything here is wrong, please write to our office at
Quay Street within 14 days so that we can put it right.
Date: `

func TestADateOneDigitApartIsAnotherPaper(t *testing.T) {
	for _, dates := range [][2]string{
		{"01/03/2024", "01/04/2024"},
		{"1.3.24", "1.4.24"},
		{"2024-03-01", "2024-04-01"},
		{"01 03 2024", "01 04 2024"},
		{"01 / 03 / 2024", "01 / 04 / 2024"},
		{"03/2024", "04/2024"},
		{"2024-03", "2024-04"},
		{"12 March 2024", "17 March 2024"},
		{"12th March", "13th March"},
		{"March 12, 2024", "March 13, 2024"},
		{"March 12, 2024", "March 12, 2025"},
		{"March 2024", "March 2025"},
		{"12 de março de 2024", "12 de março de 2025"},
		{"1er mars", "7er mars"},
		{"12. März 2024", "13. März 2024"},
		{"01/03 2024", "01/04 2024"},
		{"01/03/2024,14:32", "01/04/2024,14:32"},
		{"01/03/2024-1", "01/04/2024-1"},
		{"2024-03-01-14.32", "2024-04-01-14.32"},
		{"01/03/2024-07/03/2024", "01/03/2024-08/03/2024"},
		{"12-13 March", "12-14 March"},
		{"12-19 March", "13-19 March"},
		{"March 12-14", "March 12-15"},
		{"March 1 850", "March 2 850"},
		{"Statement for 2023", "Statement for 2024"},
		{"Invoice 2023-0042", "Invoice 2024-0042"},
		{"March '24", "March '25"},
		{"Due 01/03", "Due 01/04"},
		{"Due 1/3", "Due 1/4"},
		{"Due 01.03", "Due 01.04"},
		{"Due 13/03-19/03", "Due 13/03-18/03"},
		{"20240301", "20240401"},
		{"01032024", "01042024"},
		{"Q1 2024", "Q2 2024"},
		{"Bill for 03/25", "Bill for 04/25"},
	} {
		if same(receipt+dates[0], receipt+dates[1]) {
			t.Errorf("%s and %s taken for one receipt", dates[0], dates[1])
		}
		if !same(receipt+dates[0], receipt+dates[0]) {
			t.Errorf("%s: a receipt is not the same as itself", dates[0])
		}
	}
}

func TestAnAmountOneDigitApartMayStillBeAMisreading(t *testing.T) {
	for _, amounts := range [][2]string{
		{"850.00", "858.00"},
		{"March 12.40", "March 12.48"},
		{"1 204 365", "1 204 366"},
		{"ref 03/4417", "ref 03/4477"},
		{"March 4417", "March 4477"},
		{"March 20245", "March 20246"},
		{"March 1,250.00", "March 2,250.00"},
		{"850.12 March", "850.17 March"},
		{"1950.00", "1960.00"},
		{"ref 1950", "ref 7950"},
		{"01/03/2024 12.20", "01/03/2024 12.28"},
		{"01/03/2024 -12.40", "01/03/2024 -11.40"},
		{"01/03/24 12.40", "01/03/24 12.48"},
		{"2 4 12.40", "2 4 11.40"},
		{"01/03/2024-4417", "01/03/2024-4477"},
		{"12.05", "12.08"},
		{"15.03", "15.08"},
		{"ref 20241399", "ref 20241389"},
		{"ref 120/25", "ref 180/25"},
	} {
		a := edit(t, receipt, "850.00", amounts[0]) + "01/03/2024"
		b := edit(t, receipt, "850.00", amounts[1]) + "01/03/2024"
		if ok, digits := Same([]string{a}, []string{b}); !ok || len(digits) != 1 {
			t.Errorf("%s and %s: same %v, digits %v", amounts[0], amounts[1], ok, digits)
		}
	}
}

func TestTheNumbersOfAVeryLongStatementAreMatchedQuickly(t *testing.T) {
	a := make([]number, 60_000)
	for i := range a {
		a[i] = number{key: fmt.Sprint(100_000 + i), page: 1 + i/50}
	}
	b := slices.Clone(a)
	slices.Reverse(b)
	start := time.Now()
	if restA, restB := unmatched(a, b); len(restA) > 0 || len(restB) > 0 {
		t.Fatalf("%d and %d numbers left over", len(restA), len(restB))
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("matching took %v", d)
	}
}

func TestAFigureReadAsALetterIsStillThatFigure(t *testing.T) {
	a := edit(t, letter, "number 40517", "number 325001")
	for _, read := range []string{"32500l", "325OO1", "3250OI", "32S0O1"} {
		b := edit(t, letter, "number 40517", "number "+read)
		if ok, digits := Same([]string{a}, []string{b}); !ok || len(digits) != 0 {
			t.Errorf("%s: same %v, digits %v", read, ok, digits)
		}
	}
	// A reference or a name is no number with a letter in it.
	for _, word := range []string{"SO-1503", "1503-SO", "O2", "B-1O0"} {
		if _, got := figuresRead(word); got != word {
			t.Errorf("%s read as %s", word, got)
		}
	}
}
