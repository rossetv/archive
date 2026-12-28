//go:build dev

package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestEachSetOfAttributesHasItsHousehold(t *testing.T) {
	t.Parallel()
	for set, on := range map[string][]string{
		settingsSet: {"Sender", "Type", "People", "Tags", "Note", "Account", "Team", "Club"},
		librarySet:  {"Sender", "Type", "People", "Tags", "Note", "Account", "Amount", "Due", "Expires", "About", "Number"},
	} {
		t.Run(set, func(t *testing.T) {
			t.Parallel()
			s := start(t, t.TempDir(), "-attributes", set)
			// Gone before its folder is removed, or it writes into it meanwhile.
			defer s.stop()

			var attrs api.AttributesResponse
			s.send("GET", s.info.URL+"/api/attributes", "", &attrs)
			var got []string
			held := map[string]int{}
			for _, a := range attrs.Attributes {
				held[a.Name] = a.Documents
				if a.On {
					got = append(got, a.Name)
				}
				if a.Name == "Team" && set == settingsSet && (a.Advice == nil || a.Advice.Verdict != "improve" || a.Advice.Rewrite == "") {
					t.Errorf("Team's verdict: %+v", a.Advice)
				}
			}
			slices.Sort(got)
			slices.Sort(on)
			if !slices.Equal(got, on) {
				t.Errorf("on: %v", got)
			}
			// An attribute that is off shows no count.
			if set == settingsSet && (held["Team"] != 14 || held["Club"] != 9) {
				t.Errorf("Team on %d, Club on %d", held["Team"], held["Club"])
			}

			var accounts api.TaxonomyResponse
			s.send("GET", s.info.URL+"/api/taxonomy/account", "", &accounts)
			i := slices.IndexFunc(accounts.Values, func(v api.Value) bool { return slices.Contains(v.IDs, "AE-20417") })
			if i < 0 {
				t.Fatalf("no account with the customer number: %+v", accounts.Values)
			}
			if v := accounts.Values[i]; v.Of != "Acme Energy" || v.Count != 14 || !slices.Contains(v.IDs, "1234 5678") {
				t.Errorf("the account: %+v", v)
			}
			if !slices.ContainsFunc(accounts.Values, func(v api.Value) bool { return v.Own == "Joint account" }) {
				t.Errorf("no joint account: %+v", accounts.Values)
			}

			var waiting api.DocumentsResponse
			s.send("GET", s.info.URL+"/api/documents?status=needs&q=%22service+plan%22", "", &waiting)
			if len(waiting.Documents) != 1 {
				t.Fatalf("waiting letters: %d", len(waiting.Documents))
			}
			var review api.ReviewResponse
			s.send("GET", fmt.Sprintf("%s/api/documents/%d/review", s.info.URL, waiting.Documents[0].ID), "", &review)
			if len(review.Doubts) != 1 || review.Doubts[0].Field != "account" || review.Doubts[0].Guess == nil || len(review.Doubts[0].Others) != 1 {
				t.Errorf("the question: %+v", review.Doubts)
			}

			if set != librarySet {
				return
			}
			var bills api.DocumentsResponse
			s.send("GET", s.info.URL+"/api/documents?from=2026-12-11&to=2026-12-11", "", &bills)
			if len(bills.Documents) != 1 {
				t.Fatalf("newest bills: %d", len(bills.Documents))
			}
			var bill api.DocumentResponse
			s.send("GET", fmt.Sprintf("%s/api/documents/%d", s.info.URL, bills.Documents[0].ID), "", &bill)
			values := map[string]api.AttributeValue{}
			for _, v := range bill.Attributes {
				values[v.Key] = v
			}
			if a, d := values["amount"].Amount, values["due"].Date; a == nil || a.Figure != "132.08" || a.Currency != "GBP" || d != "2027-01-04" {
				t.Errorf("the newest bill: %+v", bill.Attributes)
			}
			if _, ok := values["about"]; ok {
				t.Errorf("the newest bill has an About")
			}
		})
	}
}
