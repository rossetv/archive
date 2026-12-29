package wholeword

import "testing"

func TestFindTellsAWholeValueFromPartOfAnother(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		text, want string
		found      string // the text matched, "" for none
	}{
		"after a line's last number":     {"Page 1 of 2\n150.00", "150.00", "150.00"},
		"after a date on the line above": {"Invoice 12/04/22\n150.00", "150.00", "150.00"},
		"after an amount with a comma":   {"1,000.00 250.00", "250.00", "250.00"},
		"after an amount":                {"100.00 120.00", "120.00", "120.00"},
		"after a date on the same line":  {"Due 12/04/22 150.00", "150.00", "150.00"},
		"an ID on its own line":          {"Ref 22\n943 476 5919", "943 476 5919", "943 476 5919"},
		"spaced thousands":               {"total 1 240.00", "240.00", ""},
		"the head of spaced thousands":   {"pay £240 000 now", "£240", ""},
		"a short head of thousands":      {"pay £40 000 now", "£40", ""},
		"inside a longer word":           {"Annual report", "Ann", ""},
		"inside a longer number":         {"on 12/04/2022", "2/04/2022", ""},
		"the tail of a grouped amount":   {"total 1,240.00", "240.00", ""},
		"the tail after an apostrophe":   {"total 1'240.00", "240.00", ""},
		"the tail of decimals":           {"rate 12.40", "40", ""},
		"a short year before a number":   {"04 Apr 22 100.00", "04 Apr 22", "04 Apr 22"},
		"a long month, short year":       {"12 April 22 150.00", "12 April 22", "12 April 22"},
		"month first, short year":        {"Apr 12, 22 150.00", "Apr 12, 22", "Apr 12, 22"},
		"a flat before a street number":  {"Flat 2 100 High Street", "Flat 2", "Flat 2"},
		"bare digits heading thousands":  {"pay 40 000 now", "40", ""},
		"a code heading thousands":       {"pay EUR 240 000", "EUR 240", ""},
		"a sign apart heading thousands": {"pay \u00a3 240 000", "\u00a3 240", ""},
		"a grouped head of more":         {"pay 1 240 000", "1 240", ""},
		"spaced thousands after a minus": {"total -1 240.00", "240.00", ""},
		"spaced thousands after Rs.":     {"Rs.1 240.00", "240.00", ""},
		"digits of a form on two lines":  {"Qty 1\n240.00", "1 240.00", ""},
		"a form on one line":             {"Qty 1 240.00", "1 240.00", "1 240.00"},
		"a whole amount":                 {"pay £240 now", "£240", "£240"},
		"a dash ending the line before":  {"Amount due -\n£240.00", "£240.00", "£240.00"},
		"a range's first date":           {"01/04/2022-30/04/2022", "01/04/2022", "01/04/2022"},
		"a range's last date":            {"01/04/2022-30/04/2022", "30/04/2022", "30/04/2022"},
		"a worded range, first":          {"1 April 2022-30 April 2022", "1 April 2022", "1 April 2022"},
		"a worded range, last":           {"1 April 2022\u201330 April 2022", "30 April 2022", "30 April 2022"},
		"a dash inside a number":         {"12-240.00", "240.00", ""},
		"a date inside a longer number":  {"ref 5-01/04/2022-7", "01/04/2022", ""},
		"a line break for a space":       {"Acme\nEnergy", "Acme Energy", "Acme\nEnergy"},
	} {
		got := ""
		if from, to, ok := New(tc.text).Find(tc.want); ok {
			got = tc.text[from:to]
		}
		if got != tc.found {
			t.Errorf("%s: Find(%q) in %q = %q, want %q", name, tc.want, tc.text, got, tc.found)
		}
	}
}
