package search_test

import (
	"fmt"
	"iter"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/search"
)

func pagesOf(texts ...string) iter.Seq2[search.PageText, error] {
	return func(yield func(search.PageText, error) bool) {
		for i, s := range texts {
			if !yield(search.PageText{Page: i + 1, Text: s}, nil) {
				return
			}
		}
	}
}

func texts(t *testing.T, pages ...string) []string {
	t.Helper()
	got, err := search.Passages(pagesOf(pages...))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range got {
		out = append(out, p.Text)
	}
	return out
}

func TestPassagesAreSentencesPutBackTogether(t *testing.T) {
	got := texts(t, "Home emergency cover includes the boiler,\nplumbing and drains, up to\n1,000 pounds per claim.\n"+
		"Claims are paid quickly. Tell us within a week:\nby post or online\nWarranty\n\nholder is Alex")
	want := []string{
		"Home emergency cover includes the boiler, plumbing and drains, up to 1,000 pounds per claim.",
		"Claims are paid quickly.",
		"Tell us within a week:",
		"by post or online",
		"holder is Alex",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestASentenceIsNotCutAtAnAbbreviation(t *testing.T) {
	got := texts(t, "PASSPORT Type P No. A1234567 was issued to Mr. Smith. Write to Dr. Jones of St. Anne’s under Ref. ABC today. "+
		"The answer is no. Nothing more is owed.")
	want := []string{
		"PASSPORT Type P No. A1234567 was issued to Mr. Smith.",
		"Write to Dr. Jones of St. Anne’s under Ref. ABC today.",
		"The answer is no.",
		"Nothing more is owed.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestPassagesLeaveOutWhatIsNotWorthQuoting(t *testing.T) {
	for _, line := range []string{
		"Warranty",
		"21 July 2026",
		"12 Mar Globex Water direct debit 48.20 1,203.50",
		"Reference REF-0171 Page 1 of 4",
		"Account number: 12345678",
		"Invoice number: IN-20927",
		"Customer number 5531",
		"Dear Householder,",
		"1 Example Street",
		"About: 1 Example Street",
		"Lines are open Monday to Friday, eight until six.",
		"Keep this document for your records.",
		"You can manage your account online at any time.",
		"Calls may be recorded for training.",
		"We will never ask for your password by telephone.",
		"If you are finding it hard to pay, please talk to us.",
		"If anything here looks wrong, write to us within thirty days.",
	} {
		if got := texts(t, line); got != nil {
			t.Errorf("kept %q", got)
		}
	}
	for _, line := range []string{
		"Basic pay 2,750.00",
		"Amount due: £371.50",
		"Капли глазные 10 мл, 1 шт.",
		"Your heating will be serviced in May.",
	} {
		if got := texts(t, line); !slices.Equal(got, []string{line}) {
			t.Errorf("%q gives %q", line, got)
		}
	}
}

func TestPassagesAreNotRepeatedNorTooLongNorTooMany(t *testing.T) {
	if got := texts(t, "Total for March is 12 pounds.", "Total for March is 14 pounds."); len(got) != 1 {
		t.Errorf("the same line twice: %q", got)
	}
	long := texts(t, strings.Repeat("cover ", 40))
	if len(long) != 1 || utf8.RuneCountInString(long[0]) > 160 || !strings.HasSuffix(long[0], "cover…") {
		t.Errorf("long line gives %q", long)
	}
	var many strings.Builder
	for i := range 400 {
		fmt.Fprintf(&many, "Item %c%c is kept.\n", 'a'+i/26, 'a'+i%26)
	}
	if got := texts(t, many.String()); len(got) != 300 {
		t.Errorf("%d passages of 400 lines", len(got))
	}
}

func TestPassagesKeepRowsAndAddressesOffTheLineBefore(t *testing.T) {
	for page, want := range map[string][]string{
		"Opening balance brought forward\n01 Jan Globex Water 12.00\n02 Jan Initech Energy 13.00\nmonthly direct debit": {
			"Opening balance brought forward", "monthly direct debit",
		},
		"Your policy documents\n1 Example Street": {"Your policy documents"},
		"Your premium is payable by\n15 May 2025": {"Your premium is payable by 15 May 2025"},

		"03 Acme Energy Direct Debit 128.40\n07 Salary credit 2,314.77\n12 O'Example Plumbing boiler repair 186.00\n21 Hooli Mobile 23.00": nil,
		"Terms and details\n07 Salary credit 2,314.77":            {"Terms and details"},
		"Your cover lasts for\n12 months from the day it starts.": {"Your cover lasts for 12 months from the day it starts."},

		"Money in and out\n2025-01-03 Globex Water 12.00":          {"Money in and out"},
		"Money in and out\n03-Jan Globex Water 12.00":              {"Money in and out"},
		"Jan 3 Globex Water 12.00":                                 nil,
		"January 3, 2025 Globex Water 12.00\nby transfer":          {"by transfer"},
		"Your payment will be taken on\n12 March 2024 of £86.40":   {"Your payment will be taken on 12 March 2024 of £86.40"},
		"You paid us, in the period from\n1 May to 31 May, £12.00": {"You paid us, in the period from 1 May to 31 May, £12.00"},
		"As we agreed,\n12 March 2024 is when we take £86.40":      {"As we agreed, 12 March 2024 is when we take £86.40"},
	} {
		if got := texts(t, page); !slices.Equal(got, want) {
			t.Errorf("%q gives %q", page, got)
		}
	}
}
