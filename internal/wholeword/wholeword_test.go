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
