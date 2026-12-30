package idmatch

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTwoIDsDifferingOnlyInSpacingAndCapitalsAreOne(t *testing.T) {
	for _, s := range []string{"ae-20417", "AE 20417", "Ae.204.17", "AE\u00a020417", "AE\u201320417"} {
		if got := Norm(s); got != "AE20417" {
			t.Errorf("Norm(%q) = %q", s, got)
		}
	}
	if Norm("AB/12345") == Norm("AB12345") {
		t.Error("a slash should tell two IDs apart")
	}
}

func TestOnlyLongIDsWithDigitsAreLookedFor(t *testing.T) {
	for id, want := range map[string]bool{
		"1234 5678": true,
		"AE-20417":  true,
		"ABC123":    true,
		"HOME":      false,
		"HOMEOWNER": false,
		"AB-123":    false,
		"ABCDE12":   false,
		"12/345":    false,
	} {
		if got := Searchable(id); got != want {
			t.Errorf("Searchable(%q) = %v", id, got)
		}
	}
}

func TestFindReturnsKnownIDsAsTheTextPrintsThem(t *testing.T) {
	for _, c := range []struct {
		name, text string
		known      []string
		want       []string
	}{
		{"groups of four", "Account 1234 5678 9012.", []string{"123456789012"}, []string{"1234 5678 9012"}},
		{"another separator", "Ref: 1234-5678", []string{"1234 5678"}, []string{"1234-5678"}},
		{"written together", "no.ae20417, due", []string{"AE-20417"}, []string{"ae20417"}},
		{"in the order printed, once each", "AE 20417\n1234.5678\nAE-20417", []string{"12345678", "AE20417"}, []string{"AE 20417", "1234.5678"}},
		{"one inside another", "GB 1234 5678", []string{"GB12345678", "12345678"}, []string{"GB 1234 5678", "1234 5678"}},
		{"a longer number", "912345678 123456789", []string{"12345678"}, nil},
		{"a longer word", "XAE20417 AE20417B", []string{"AE20417"}, nil},
		{"a slash in the text only", "AB/12345", []string{"AB12345"}, nil},
		{"a slash in the known ID only", "AB12345", []string{"AB/12345"}, nil},
		{"a slash in both", "Policy AB / 12345", []string{"ab/12345"}, []string{"AB / 12345"}},
		{"two separators together", "1234  5678 and 1234 - 5678", []string{"12345678"}, nil},
		{"across lines", "Total 1234\n5678 units", []string{"12345678"}, nil},
		{"a short or word-like ID", "HOME 12345", []string{"HOME", "12345"}, nil},
		{"a bad byte read as the ID's U+FFFD", "ID 123456\xff", []string{"123456\ufffd"}, []string{"123456\xff"}},
	} {
		if got := Find(c.text, c.known); !slices.Equal(got, c.want) {
			t.Errorf("%s: Find(%q, %q) = %q, want %q", c.name, c.text, c.known, got, c.want)
		}
	}
}

func TestAnIDPartedMoreWidelyThanItWasWrittenIsFound(t *testing.T) {
	for _, c := range []struct{ text, known, want string }{
		{"Account 1234  5678.", "1234 5678", "1234  5678"},
		{"Account 1234 - 5678.", "1234 5678", "1234 - 5678"},
		{"Account 1234\u00a0\u00a0\u00a05678.", "1234-5678", "1234\u00a0\u00a0\u00a05678"},
		{"1234    5678", "1234 5678", ""},
		{"1234\t\t5678", "1234 5678", ""},
		{"Order 1234. 5678 units", "1234 5678", ""},
		{"1234 -\n5678", "1234 5678", ""},
		{"12  345678", "1234 5678", ""},
	} {
		if got := strings.Join(Find(c.text, []string{c.known}), "|"); got != c.want {
			t.Errorf("Find(%q, %q) = %q, want %q", c.text, c.known, got, c.want)
		}
	}
}

func TestAnIDIsNotReadOutOfAPaymentCardsNumber(t *testing.T) {
	for _, c := range []struct{ text, known string }{
		{"Card 4111 1111 1111 1111.", "4111 1111"},
		{"Card 4242 4242 4242 4242", "4242 4242 4242"},
		{"Card 5555 5555 5555 4444", "5555 4444"},
		{"Card 6205 5000 0000 0000 004", "6205 5000"},
		{"Card 6205 5000 0000 0000 004 12 27", "6205 5000"},
		{"Card 6205 5000 0000 0000 004 2026", "6205 5000"},
		{"Page 2 6205 5000 0000 0000 004 2026", "6205 5000"},
		{"Card 3622 720627 1667", "720627"},
		{"Card 3782 822463 10005", "822463"},
		{"Card 3782 822463 10005", "3782-822463"},
		{"Card 4111-1111-1111-1111", "4111 1111"},
		{"Card 4111\u00a01111 1111 1111", "4111 1111"},
		{"Card 4111  1111  1111  1111", "4111 1111"},
		{"Card **** 1234 5678 ****", "1234 5678"},
		{"Card XXXX XXXX 1234 5678", "1234 5678"},
		{"Card ********12345678", "12345678"},
		{"4111 1111 1111 1111 01/12/2026", "4111 1111"},
		{"4111 1111 1111 1111 45.00", "4111 1111"},
		{"4111 1111 1111 1111 251 points", "4111 1111"},
		{"4111 1111 1111 1111 2026", "4111 1111"},
		{"3700 0000 0003 2026", "3700 0000"},
		{"Page 2 4111 1111 1111 1111", "4111 1111"},
	} {
		if got := Find(c.text, []string{c.known}); got != nil {
			t.Errorf("Find(%q, %q) = %q", c.text, c.known, got)
		}
		if Printed(c.text, c.known) {
			t.Errorf("Printed(%q, %q)", c.text, c.known)
		}
	}
}

func TestAnIDInsideAnIBANIsFoundOnlyAsItsAccountNumber(t *testing.T) {
	const german, british = "DE35 0000 0012 3456 7890 12", "GB65 ACME 0000 0012 3456 78"
	for _, c := range []struct {
		text, known string
		want        bool
	}{
		{"Pay to " + german + ".", "3456 7890", false},
		{"Pay to " + german + ".", "0000 0012", false},
		{"Pay to " + strings.ToLower(german), "3456-7890", false},
		{"Pay to " + british, "345678", false},
		{"Pay to " + british, "0012345678", true},
		{"Pay to " + british, "00-00-00 12345678", true},
		{"Pay to " + british, british, true},
		{"Pay to " + german + ", customer 3456 7890", "3456 7890", true},
		{german + " 2026-01", "7890 12 2026", true},
		{"DE36 0000 0012 3456 7890 12", "3456 7890", true}, // its check digits fail
		{"HU47 1111 2222 3333 4444 0000 0000", "11112222-33334444", true},
		{"HU84 1111 2222 3333 4444 5555 6666", "11112222-33334444", false}, // a longer number
		{"HU47 1111 2222 3333 4444 0000 0000", "2222 3333", false},
		{"IS31 0111 2200 3333 5555 6666 77", "0111-22-003333", true},
		{"MU21 ACME 0011 2222 3333 4444 000M UR", "222233334444", true},
		{"SC50 ACME 0011 2222 3333 4444 5555 SCR", "2222 3333 4444 5555", true},
	} {
		if got := Printed(c.text, c.known); got != c.want {
			t.Errorf("Printed(%q, %q) = %v", c.text, c.known, got)
		}
	}
}

func TestAnIDIsFoundWhateverStandsBesideIt(t *testing.T) {
	for _, c := range []struct{ text, known string }{
		{"1234 5678 01/12/2026", "1234 5678"},
		{"1234 5678 01 12 2026", "1234 5678"},
		{"Account no. Customer no.\n1234 5678 8841 2207", "1234 5678"},
		{"Account no. Customer no.\n1234 5678 8841 2207", "8841 2207"},
		{"3700 5678 8841 2208", "3700 5678"},
		{"1234 5678 2025 0042", "1234 5678"},
		{"1234 5678 1234 5678", "1234 5678"},
		{"1234 5678 9012 1500", "1234 5678 9012"},
		{"1000 0000 0000 0008", "1000 0000"},
		{"01/12/2026 1234 5678", "1234 5678"},
		{"1234 5678 90-12-34", "1234 5678"},
		{"90 12 34 1234 5678", "1234 5678"},
		{"90-12-34 12345678", "12345678"},
		{"12-34-56-12345678", "12345678"},
		{"1234 5678 45.00", "1234 5678"},
		{"1234 5678 1 234.50", "1234 5678"},
		{"Page 2 1234 5678 3 of 4", "1234 5678"},
		{"3700 0000 0003 2026", "3700 0000 0003"},
		{"December 2026 3700 0000 0003", "3700 0000 0003"},
		{"3700 0000 0003 2026-12-01", "3700 0000 0003"},
		{"3700 0000 0000 1500.00", "3700 0000 0000"},
		{"3700 0000 0000 1,500.00", "3700 0000 0000"},
		{"\u00a33700 3700 0000 0004", "3700 0000 0004"},
		{"4111 1111\t1111\t1111", "4111 1111"},
		{"4111 1111  1111 1111", "4111 1111"},
		{"4111 1111\n1111 1111", "4111 1111"},
		{"Card 4111 1111 1111 1111, account 4111 1111.", "4111 1111"},
		{"Card 4111 1111 1111 1111", "4111 1111 1111 1111"},
		{"Card 3700 0000 0000 0009 250 points", "3700 0000 0000 0009"},
		{"Card **** **** **** 0017", "0017"},
		{"Card XXXX XXXX XXXX 0017", "XXXX 0017"},
		{"EE00 3700 2210 2014 5685", "2210 2014 5685"},
		{"0000 0012 3456 7890 1234", "3456 7890"},
		{"AE1234 5678 9012 3456", "AE1234 5678"},
	} {
		if !Printed(c.text, c.known) {
			t.Errorf("Printed(%q, %q) = false", c.text, c.known)
		}
	}
}

func TestPrintedLooksForAnyIDHoweverShort(t *testing.T) {
	if !Printed("Your home policy", "HOME") {
		t.Error("HOME is printed")
	}
	if Printed("Homeowner policy", "HOME") {
		t.Error("HOME is only part of a longer word")
	}
	if Printed("Your policy", "") {
		t.Error("an empty ID is printed nowhere")
	}
}

func TestNearIsOneCharacterOff(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"1234 5678", "1234 5679", true},
		{"1234 5678", "1234 567", true},
		{"1234 5678", "01234 5678", true},
		{"1234 5678", "1234 05678", true},
		{"1234 5678", "1234 5687", true},
		{"123456", "12345", false},
		{"1234 5678", "1234-5678", false},
		{"1234 5678", "1234 5699", false},
		{"1234 5678", "1432 5678", false},
		{"1234 5678", "123456", false},
	} {
		for _, p := range [][2]string{{c.a, c.b}, {c.b, c.a}} {
			if got := Near(p[0], p[1]); got != c.want {
				t.Errorf("Near(%q, %q) = %v", p[0], p[1], got)
			}
		}
	}
}

func TestBadIBANIsAnIBANWhoseCheckDigitsFail(t *testing.T) {
	for id, want := range map[string]bool{
		"GB65 ACME 0000 0012 3456 78":                  false,
		"gb65-acme-00000012345678":                     false,
		"GB65 ACME 0000 0012 3456 79":                  true,
		"GB56 ACME 0000 0012 3456 78":                  true,
		"AE-20417":                                     false,
		"ZZ65 ACME 0000 0012 3456 78":                  false,
		"GB65 ACME 0000 0012 3456":                     false,
		"DE65 0000 0012 3456 7890 12":                  true,
		"DE35 0000 0012 3456 7890 12":                  false,
		"1234 5678 9012 3456":                          false,
		"GB65 ACME 0000 00":                            false,
		"GB65 ACME 0000 0012 3456 78 0000 0000 0000 0": false,
		"GB65 ACME 0000 0012/3456 78":                  false,
	} {
		if got := BadIBAN(id); got != want {
			t.Errorf("BadIBAN(%q) = %v", id, got)
		}
	}
}

// Text comes from PDFs and scans, so it may be any bytes at all.
func FuzzNoTextOrIDMakesAnyFunctionPanic(f *testing.F) {
	for _, c := range [][2]string{
		{"", ""},
		{"", "123456"},
		{"123456", ""},
		{"123456\xff", "123456\ufffd"},
		{"123456\ufffd", "123456\xff"},
		{"AB 12345\xe2\x82", "AB12345\u20ac"},
		{"AB12345\xf0\x9f", "AB12345"},
		{"\xff\xfe123456", "\x80123456"},
		{"GB65\xff", "GB65 ACME 0000 0012 3456 7\xff"},
		{"123456 - \xc3", "123456\xc3"},
		{"\xc34929 123456 0017\xff", "123456"},
	} {
		f.Add(c[0], c[1])
	}
	f.Fuzz(func(t *testing.T, text, id string) {
		_ = Norm(text)
		Searchable(id)
		Find(text, []string{id})
		Printed(text, id)
		Near(text, id)
		BadIBAN(id)
	})
}

func TestFindScansALongTextOnceForThousandsOfIDs(t *testing.T) {
	var known []string
	for i := range 2000 {
		known = append(known, fmt.Sprintf("AE-%06d", i))
	}
	line := "Acme Energy, account 1234 5678, usage 004 217 kWh, ref AE 99 and so on.\n"
	text := strings.Repeat(line, 1_500_000/len(line)) + "AE 001999"
	start := time.Now()
	got := Find(text, known)
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v", took)
	}
	if !slices.Equal(got, []string{"AE 001999"}) {
		t.Errorf("Find = %q", got)
	}
}
