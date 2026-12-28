package textcheck

import (
	"fmt"
	"strings"
	"testing"
)

const clean = "Invoice 2024-001 from Acme Energy for the period January to March. " +
	"The total amount due is 120.50 euro, payable within thirty days of receipt."

func TestUsable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		pages []string
		ok    bool
	}{
		{"clean text", []string{clean, clean}, true},
		{"no pages", nil, false},
		{"empty pages", []string{"", "  \n"}, false},
		{"one blank page among full ones is fine on average", []string{clean, clean, ""}, true},
		{"replacement characters", []string{strings.Repeat("ab\uFFFD\uFFFDcd ", 20)}, false},
		{"private use glyphs", []string{strings.Repeat("\uE001\uE002\uE003 ", 30)}, false},
		{"symbols only", []string{strings.Repeat("-- == ## ** ", 20)}, false},
		{"no spaces", []string{strings.Repeat("theinvoicetotalamountduewithinthirtydaysofreceipt", 3) + " x", strings.Repeat("anotherverylongrunofletterswithoutanyspacesatall", 2)}, false},
		{"one long token is tolerated", []string{clean + " " + strings.Repeat("a", 50)}, true},
		{"single letters", []string{strings.Repeat("T o t a l d u e ", 10)}, false},
		{"quartz ligature", []string{"Please attend the mee;ng on Monday to discuss the budget for next year."}, false},
		{"semicolons after words are fine", []string{"Items: apples; pears; plums are on the shopping list for Monday."}, true},
		{"semicolon separated invoice", []string{"Invoice 1042 from Acme Energy dated 2026-01-05\nItem;Qty;Price;Total\nWidget;2;9.99;19.98\nGadget;1;24.50;24.50\nsku;qty;price\nSubtotal 44.48 VAT 8.90 Total due 53.38 payable within thirty days of the invoice date by bank transfer to the account shown below. Thank you for your business and please quote the invoice number with your payment. Late payments may incur a fee as set out in our terms and conditions of sale."}, true},
		{"many mangled ligatures", []string{"The no;fica;on says the mee;ng about the solu;on is on Monday at nine"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ok, reason := Usable(c.pages)
			if ok != c.ok {
				t.Fatalf("Usable = %v (%q), want %v", ok, reason, c.ok)
			}
			if !ok && reason == "" {
				t.Fatal("rejected without a reason")
			}
		})
	}
}

func TestNeedsReading(t *testing.T) {
	t.Parallel()
	garbled := strings.Repeat("ab\uFFFD\uFFFDcd ", 20)
	scan := append([]string{clean}, make([]string, 9)...)
	cases := []struct {
		name  string
		pages []string
		want  string
	}{
		{"two full pages and a page number", []string{clean, clean, "Page 3 of 3"}, "[false false false]"},
		{"one good page and one blank", []string{clean, ""}, "[false false]"},
		{"one prose page and nine empty ones from a scan", scan, "[false true true true true true true true true true]"},
		{"a garbled page of a typed document", []string{clean, clean, garbled}, "[false false true]"},
		{"nothing but blank pages", []string{"", ""}, "[true true]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := fmt.Sprint(NeedsReading(c.pages, nil)); got != c.want {
				t.Fatalf("NeedsReading = %s, want %s", got, c.want)
			}
		})
	}
}

func TestNeedsReadingReadsEmptyPagesThatHoldAPicture(t *testing.T) {
	t.Parallel()
	pictures := map[int]bool{3: true, 4: true}
	// Too long to be only a stamp on a scan.
	full := strings.Repeat(clean+" ", 3)
	asked := 0
	got := NeedsReading([]string{full, full, full, "", "", "Page 6 of 6"}, func(i int) bool { asked++; return pictures[i] })
	if fmt.Sprint(got) != "[false false false true true false]" {
		t.Fatalf("NeedsReading = %v", got)
	}
	if asked != 3 {
		t.Fatalf("asked about %d pages, want only the 3 without a full text layer", asked)
	}
}
