package samepaper

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Each field a letter of its kind would fill in anew is marked with what it is.
const claimFields = `Eastford Mutual Insurance
27 Quay Street, Eastford, telephone 01632 960417
Dear Mrs Avery,
Thank you for sending us the papers about the damage to your home. We have now settled
the claim and set out below how we worked out the sum. The money goes to your bank in
the next few days and you need do nothing more.
Reference {ref 55218}
Policy number {ref 7730146}
Date of this letter {date 12 March 2024}
Date of the damage {date 03/02/2024}
Visit by our surveyor {date 19/02/2024}
Amount settled {sum 85.00}
Items, how many, price of each and price of all
Oak shelf {count 2} {sum 45.00} {sum 90.00}
Hall carpet {count 1} {sum 310.50} {sum 310.50}
Glass pane {count 12} {sum 8.75} {sum 105.00}
Paint {count 6} {sum 14.20} {sum 85.20}
Labour in hours {count 9} {sum 32.00} {sum 288.00}
{sum 878.70} is what all of this comes to before we take off the excess of {sum 250.00} and
what we paid you earlier, which was {sum 543.70} by bank transfer.
Your cover goes on as before until {date 30 June 2025} and the yearly price stays at {sum 412.00}
unless you ask for a change. If you think that we have made a mistake, write to our
complaints team within {count 28} days and quote the reference above. Someone who had no part
in the first decision will look at everything again and answer you in full. Should you
still be unhappy, the ombudsman can judge the matter free of charge.
Yours sincerely,
Robin Castell
Claims department`

var claimField = regexp.MustCompile(`\{(\w+) ([^}]+)\}`)

var claim = claimField.ReplaceAllString(claimFields, "$2")

func TestAnotherNumberInTheSamePlaceIsAnotherPaper(t *testing.T) {
	full := letter + "\n" + bill + "\n" + contract
	for name, pair := range map[string][2]string{
		"reference and amount": {claim, edit(t, claim, "55218", "55219", "settled 85.00", "settled 1,250.00")},
		"amount":               {claim, edit(t, claim, "settled 85.00", "settled 1,250.00")},
		"amount in a row":      {claim, edit(t, claim, "6 14.20 85.20", "6 14.20 1,285.20")},
		"after a misread word": {claim, edit(t, claim, "Amount settled 85.00", "Amount setfled 1,250.00")},
		"first of a page":      {claim[strings.Index(claim, "55218"):], "7" + claim[strings.Index(claim, "55218")+5:]},
		"a balance carried on": {
			edit(t, claim, "excess of 250.00", "excess of 12.00"),
			edit(t, claim, "excess of 250.00", "excess of 543.70", "543.70 by bank", "1,250.00 by bank"),
		},
		"beside a number that moved": {
			edit(t, claim, "excess of 250.00", "excess of 12.00"),
			edit(t, claim, "excess of 250.00", "excess of", "543.70 by bank", "1,250.00 by bank", "Claims department", "Claims department 543.70"),
		},
		// The lost 9 is one digit from the 4, and stood elsewhere.
		"beside a lost number": {full, edit(t, full, "9 Orchard", "Orchard", "within 14", "within 4")},
	} {
		if same(pair[0], pair[1]) || same(pair[1], pair[0]) {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAnAmountEnteredOnAnotherLineIsAnotherPaper(t *testing.T) {
	card := edit(t, claim, "Yours sincerely", "Paid by card 640.00\nPaid in cash\nYours sincerely")
	cash := edit(t, claim, "Yours sincerely", "Paid by card\nPaid in cash 715.00\nYours sincerely")
	if same(card, cash) || same(cash, card) {
		t.Fatal("accepted")
	}
}

func TestScansThatLostNumbersInDifferentPlacesAreTheSame(t *testing.T) {
	for name, lost := range map[string][2][]string{
		"in the text":        {{"7730146", "TTEOIAG"}, {"within 28", "within ZB"}},
		"one that is common": {{"7730146", ""}, {"2 45.00", "45.00"}},
		"with a part in common": {
			{"7730146", "", "Paint 6", "Paint 64"},
			{"7730146", "7-64-30146", "Paint 6", "Paint"},
		},
		"in the rows": {{"878.70", "", "Glass", "Gloss"}, {"Paint 6", "Paint", "Labour", "Lahour"}},
	} {
		a, b := edit(t, claim, lost[0]...), edit(t, claim, lost[1]...)
		if ok, digits := Same([]string{a}, []string{b}); !ok || digits != nil {
			t.Errorf("%s: same %v, digits %v", name, ok, digits)
		}
	}
}

func TestAPageCountMayBeTheNumberAScanLost(t *testing.T) {
	for _, count := range []string{"1/2", "1/1", "12/14"} {
		full := letter + "\n" + bill + "\n" + contract + "\nPage " + count
		cut := edit(t, full, "\nPage "+count, "")
		other := edit(t, full, "48213907", "")
		for _, p := range [][2]string{{cut, other}, {other, cut}} {
			if ok, digits := Same([]string{p[0]}, []string{p[1]}); !ok || digits != nil {
				t.Errorf("%s: same %v, digits %v", count, ok, digits)
			}
		}
	}
}

func TestAnyOtherNumberInALetterMakesAnotherPaperOrADigitToLookAt(t *testing.T) {
	others := map[string][]string{
		"ref":   {"55219", "7730148", "918", "40-2291-7", "120775310"},
		"sum":   {"9.99", "85.01", "95.00", "640.00", "1,250.00", "12,085.00", "104,310.50"},
		"count": {"3", "8", "15", "40", "120"},
		"date":  {"12 March 2025", "13 March 2024", "2 March 2024", "12 May 2024", "04/02/2024", "19/03/2024", "1/2/2024", "30 June 2026", "3 July 2025"},
	}
	fields := claimField.FindAllStringSubmatchIndex(claimFields, -1)
	field := func(f []int) (sort, value string) { return claimFields[f[2]:f[3]], claimFields[f[4]:f[5]] }
	for _, f := range fields {
		// A number that stands elsewhere in the letter already is as likely.
		if sort, value := field(f); !slices.Contains(others[sort], value) {
			others[sort] = append(others[sort], value)
		}
	}
	if n := len(read([]string{claim}).numbers); n < 25 || n > 40 {
		t.Fatalf("the letter has %d numbers", n)
	}
	figures := strings.NewReplacer(".", "", ",", "", "-", "")
	misread := edit(t, claim, "settled", "setfled", "Policy", "Poliey", "Oak shelf", "Oek shclf", "excess", "exccss")
	for _, f := range fields {
		sort, value := field(f)
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			for _, other := range others[sort] {
				was, is := figures.Replace(value), figures.Replace(other)
				if was == is {
					continue
				}
				changed := claimField.ReplaceAllString(claimFields[:f[0]]+other+claimFields[f[1]:], "$2")
				digit := sort != "date" && onlyDigitApart(was, is) >= 0
				for _, pair := range [][2]string{{claim, changed}, {changed, misread}} {
					ok, digits := Same([]string{pair[0]}, []string{pair[1]})
					if ok != digit || digit && len(digits) != 1 {
						t.Errorf("%s instead: same %v, digits %v", other, ok, digits)
					}
				}
			}
		})
	}
}

const deliveryNote = `4821390 / 7 Delivery note of Tilbrook Garden Supplies, Mill Road 118, Eastford
Order 60274 of 14 May 2024, delivered on 21 May 2024 between 9.30 and 11.45
Customer 33182, Jordan Avery, Meadow Row 27
Please check the goods while our driver is with you and sign for them below.
Item, how many, weight of each, price
Clay pots 24 1.35 64.80
Bark chips 3 18.50 29.70
Lawn seed 2 5.25 41.90
Garden twine 16 0.15 22.40
Watering can 3 0.95 37.60
Carriage to your door 12.95
Sum of the goods and carriage 209.35
Paid on ordering 150.00
Left to pay the driver 59.35
The goods stay ours until they have been paid for in full. Plants that fail within 60 days
are replaced free of charge. Quote note 4821390 whenever you write or ring.
Received in good order by the customer, name and signature`

func TestANumberCutToOneFigureAtTheEdgeOfThePageIsTheSamePaper(t *testing.T) {
	r := read([]string{deliveryNote})
	if len(r.numbers) != 35 || len(r.words) < 155 || len(r.words) > 170 {
		t.Fatalf("%d numbers and %d words, not what the sample is meant to have", len(r.numbers), len(r.words))
	}
	cut := edit(t, deliveryNote, "4821390 /", "3 /")
	for _, pair := range [][2]string{{deliveryNote, cut}, {cut, deliveryNote}} {
		if ok, digits := Same([]string{pair[0]}, []string{pair[1]}); !ok || digits != nil {
			t.Errorf("same %v, digits %v", ok, digits)
		}
	}
	// The figure it was cut to may be the one that follows it too.
	if beside := edit(t, deliveryNote, "/ 7", "/ 3"); !same(beside, edit(t, beside, "4821390 /", "3 /")) {
		t.Error("refused beside an equal figure")
	}
	for name, other := range map[string]string{
		"to a figure not in the other": edit(t, deliveryNote, "4821390 /", "8 /"),
		"to a longer number":           edit(t, deliveryNote, "4821390 /", "118 /"),
		"not at the edge":              edit(t, deliveryNote, "note 4821390", "note 3"),
	} {
		if same(deliveryNote, other) || same(other, deliveryNote) {
			t.Errorf("%s: accepted", name)
		}
	}
	once := edit(t, deliveryNote, "note 4821390", "note")
	if other := edit(t, once, "4821390 /", "3 /"); same(once, other) || same(other, once) {
		t.Error("a number that the other paper has nowhere: accepted")
	}
}

func TestAChangedNumberIsNotExcusedByTheEdgesOfOtherPages(t *testing.T) {
	pages := func(first, opening string) []string { return []string{first, opening + " " + claim} }
	for name, pair := range map[string][2][]string{
		"inside the first page": {
			pages(deliveryNote, "3"),
			pages(edit(t, deliveryNote, "note 4821390", "note 3"), "3"),
		},
		"each page opening with the next one's": {
			pages(deliveryNote, "640"),
			pages(edit(t, deliveryNote, "4821390 /", "640 /"), "3"),
		},
	} {
		there, _ := Same(pair[0], pair[1])
		back, _ := Same(pair[1], pair[0])
		if there || back {
			t.Errorf("%s: accepted", name)
		}
	}
}
