package store

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/classify"
)

func TestReviewPlacesAnAnswerOnlyWhereItsWholeFormIsPrinted(t *testing.T) {
	s := newStore(t)
	exec(t, s, `UPDATE attributes SET enabled = 1 WHERE key IN ('amount', 'account', 'due', 'number')`)
	for name, tc := range map[string]struct {
		field, value, printed, page string
		want                        string // the text marked, "" for no page
		place                       string
	}{
		"a date inside a longer one":     {field: "date", value: "2022-04-02", printed: "2/04/2022", page: "on 12/04/2022"},
		"a name inside a longer word":    {field: "sender", value: "Ann", page: "Annual report"},
		"the whole name further on":      {field: "sender", value: "Ann", page: "Annual report, from Ann.", want: "Ann"},
		"a date written out":             {field: "date", value: "2022-04-12", page: "Paid on 12 April 2022.", want: "12 April 2022"},
		"a date with short year":         {field: "date", value: "2022-04-12", page: "Stamp 12.4.22 ok", want: "12.4.22"},
		"a date month then day":          {field: "date", value: "2022-04-12", page: "Dated April 12, 2022", want: "April 12, 2022"},
		"a date only month first":        {field: "date", value: "2022-04-13", page: "Date 4/13/2022", want: "4/13/2022"},
		"a date that may be another":     {field: "date", value: "2022-04-12", page: "Date 4/12/2022"},
		"quoted words win":               {field: "date", value: "2022-04-12", printed: "12/04/2022", page: "12 April 2022 or 12/04/2022", want: "12/04/2022"},
		"an amount's tail":               {field: "amount", value: "€240.00", page: "total 1.240,00 and 1 240.00 and 1'240.00"},
		"an amount in other marks":       {field: "amount", value: "€1,240.00", page: "Total 1.240,00 € due", want: "1.240,00 €"},
		"an amount without currency":     {field: "amount", value: "EUR 240.00", page: "Total 240,00", want: "240,00"},
		"a round amount with its sign":   {field: "amount", value: "£40.00", page: "within 40 days pay £40", want: "£40"},
		"a round number alone":           {field: "amount", value: "£40.00", page: "within 40 days"},
		"an ID parted otherwise":         {field: "account", value: "12345678", page: "Account 1234-5678.", want: "1234-5678"},
		"an ID inside a longer one":      {field: "account", value: "12345678", page: "Account 9912345678."},
		"accents and a line's hyphen":    {field: "sender", value: "Société Générale Insurance", page: "Societe Generale Insur-\nance", want: "Societe Generale Insur-\nance"},
		"a number that looks like money": {field: "number", value: "12345", page: "Invoice 12345", want: "12345"},
		"a date worded with of":          {field: "date", value: "2022-04-12", page: "on the 12th of April 2022", want: "12th of April 2022"},
		"a quote too short to search":    {field: "type", value: "Curriculum vitae", printed: "CV", page: "CV attached"},
		"a type by chance":               {field: "type", value: "Invoice", page: "An INVOICE follows"},
		"a type that no page names":      {field: "type", value: "Invoice", page: "Please pay by Friday", place: "not_printed"},
		"a type the model quoted":        {field: "type", value: "Invoice", printed: "Tax bill", page: "TAX BILL", want: "TAX BILL"},
		"a type quoted but not there":    {field: "type", value: "Invoice", printed: "Tax bill", page: "Tax and water bill"},
	} {
		t.Run(name, func(t *testing.T) {
			doubt := classify.Doubt{Field: tc.field, Why: "w", Others: []classify.Alternative{{Value: tc.value, Printed: tc.printed}}}
			if tc.field == "account" {
				doubt.Others, doubt.Accounts = nil, []classify.Account{{IDs: []string{tc.value}}}
			}
			stored, err := json.Marshal([]classify.Doubt{doubt})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.W.Exec(`UPDATE documents SET doubt = 1, doubts = ? WHERE id = 9`, string(stored)); err != nil {
				t.Fatal(err)
			}
			exec(t, s, `DELETE FROM pages WHERE document_id = 9`)
			if _, err := s.db.W.Exec(`INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, ?, 'layer')`, tc.page); err != nil {
				t.Fatal(err)
			}
			got := located(t, s, tc.field)
			want := api.Candidate{Printed: tc.want, Place: tc.place}
			if tc.want != "" {
				want.Page = 1
			}
			printed := ""
			if got.Page != 0 {
				printed = got.Printed
			}
			if got.Page != want.Page || printed != want.Printed || got.Place != want.Place {
				t.Errorf("page %d, printed %q, place %q; want %d, %q, %q", got.Page, printed, got.Place, want.Page, want.Printed, want.Place)
			}
		})
	}
}

func TestReviewSaysAScannedPageGivesNoPlace(t *testing.T) {
	s := newStore(t)
	exec(t, s, `UPDATE documents SET doubt = 1, doubts = '[{"field":"sender","why":"w","others":[{"value":"Acme Energy"}]}]' WHERE id = 9`)
	exec(t, s, `INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, 'From Acme Energy', 'ai')`)
	if got := located(t, s, "sender"); got.Page != 1 || got.Place != "scan" {
		t.Errorf("page %d, place %q", got.Page, got.Place)
	}
}

func TestReviewDoesNotSayOfAPaperNotReadWholeWhatItDoesNotPrint(t *testing.T) {
	s := newStore(t)
	exec(t, s, `UPDATE documents SET doubt = 1, missed_pages = '[2]', doubts = '[{"field":"type","why":"w","others":[{"value":"Invoice"}]}]' WHERE id = 9`)
	exec(t, s, `INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, 'Please pay by Friday', 'layer')`)
	if got := located(t, s, "type"); got.Page != 0 || got.Place != "" {
		t.Errorf("page %d, place %q", got.Page, got.Place)
	}
}

func TestReviewPrefersQuotedWordsOnALaterPage(t *testing.T) {
	s := newStore(t)
	exec(t, s, `UPDATE documents SET doubt = 1, doubts = '[{"field":"sender","why":"w","others":[{"value":"Acme","printed":"ACME Energy Ltd"}]}]' WHERE id = 9`)
	exec(t, s, `INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, 'Acme', 'layer'), (9, 2, 'ACME Energy Ltd', 'layer')`)
	if got := located(t, s, "sender"); got.Page != 2 || got.Printed != "ACME Energy Ltd" {
		t.Errorf("page %d, printed %q", got.Page, got.Printed)
	}
}

// located is the last answer offered for a field of document 9.
func located(t *testing.T, s *Store, field string) api.Candidate {
	t.Helper()
	r, err := s.Review(context.Background(), alex, 9)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range r.Doubts {
		if d.Field != field {
			continue
		}
		if len(d.Others) > 0 {
			return d.Others[len(d.Others)-1]
		}
		if d.Guess != nil {
			return *d.Guess
		}
	}
	t.Fatalf("no answer for %s in %+v", field, r.Doubts)
	return api.Candidate{}
}
