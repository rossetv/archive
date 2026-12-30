//go:build dev

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
)

// folders is how many papers each folder shows to the one signed in with session.
func (s *running) folders(session string) map[string]int {
	s.t.Helper()
	get := func(path string, out any) {
		s.t.Helper()
		req, err := http.NewRequestWithContext(s.ctx, "GET", s.info.URL+path, nil)
		if err != nil {
			s.t.Fatal(err)
		}
		req.Header.Set("Cookie", "__Host-archive="+session)
		res, err := s.client.Do(req)
		if err != nil {
			s.t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			s.t.Fatalf("%s: %d %v %.200s", path, res.StatusCode, err, b)
		}
		if err := json.Unmarshal(b, out); err != nil {
			s.t.Fatalf("%s: %v", path, err)
		}
	}
	var cols api.CollectionsResponse
	get("/api/collections", &cols)
	out := map[string]int{}
	for _, c := range cols.Collections {
		var docs api.DocumentsResponse
		get(fmt.Sprintf("/api/documents?collection=%d", c.ID), &docs)
		out[c.Name] = docs.Total
	}
	return out
}

func (s *running) list(query string) (out api.DocumentsResponse) {
	s.t.Helper()
	s.send("GET", s.info.URL+"/api/documents?"+query, "", &out)
	return out
}

func titles(docs []api.DocumentRow) (out []string) {
	for _, d := range docs {
		out = append(out, d.Title)
	}
	return out
}

func TestHouseholdMakesTheOneTheLibraryIsDrawnWith(t *testing.T) {
	t.Parallel()
	// The browser tests ask every stand-in for twelve documents of the usual kind.
	s := start(t, t.TempDir(), "-household", "-docs", "12")
	// Gone before its folder is removed, or it writes into it meanwhile.
	defer func() {
		s.stop()
		alikeAreNotAsked(t, s.data)
	}()

	var who struct{ Robin struct{ Session string } }
	b, err := os.ReadFile(filepath.Join(s.data, "standin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &who); err != nil {
		t.Fatal(err)
	}

	if got := s.list("").Total; got != 148 {
		t.Errorf("%d papers", got)
	}
	if got, want := s.folders(s.info.Alex.Session), (map[string]int{"Household": 115, "Car": 17, "Medical": 5, "Sam’s school": 7, "Allotment": 4}); !maps.Equal(got, want) {
		t.Errorf("folders: %v", got)
	}
	if got := s.folders(who.Robin.Session); !maps.Equal(got, map[string]int{"Household": 115}) {
		t.Errorf("Robin's folders: %v", got)
	}

	var people api.TaxonomyResponse
	s.send("GET", s.info.URL+"/api/taxonomy/person", "", &people)
	held := map[string]int{}
	for _, v := range people.Values {
		held[v.Name] = v.Count
	}
	if len(held) != 3 || held["Alex"] <= held["Sam"] || held["Sam"] <= held["Robin"] {
		t.Errorf("people: %v", held)
	}

	if got := s.list("added=7d").Total; got != 5 {
		t.Errorf("%d added this week", got)
	}
	var ready []string
	for _, d := range s.list("sort=added").Documents {
		if d.Via.How == "email" && d.Via.From == "" {
			t.Errorf("%s came by email from nobody", d.Title)
		}
		if d.Status == "ready" && len(ready) < 3 {
			ready = append(ready, d.Title)
		}
	}
	if fmt.Sprint(ready) != fmt.Sprint([]string{"Bank statement Dec 2026", "Eye test, 14 January", "Kettle"}) {
		t.Errorf("just in: %v", ready)
	}

	for title, want := range map[string]struct {
		days   int
		amount string
	}{"Electricity bill Dec 2026": {7, "132.08"}, "Museum trip, 21 January": {15, ""}, "Eye test, 14 January": {17, ""}} {
		id := int64(0)
		for _, d := range s.list("sort=newest").Documents {
			if d.Title == title {
				id = d.ID
			}
		}
		var doc api.DocumentResponse
		s.send("GET", fmt.Sprintf("%s/api/documents/%d", s.info.URL, id), "", &doc)
		var dates []string
		amount := ""
		for _, a := range doc.Attributes {
			if a.Date != "" {
				dates = append(dates, a.Date)
			}
			if a.Amount != nil {
				amount = a.Amount.Figure
			}
		}
		if day := time.Now().AddDate(0, 0, want.days).Format(time.DateOnly); fmt.Sprint(dates) != "["+day+"]" || amount != want.amount {
			t.Errorf("%s: dates %v, amount %q; want %s and %q", title, dates, amount, day, want.amount)
		}
	}

	asked := map[string]string{}
	for _, d := range s.list("status=needs").Documents {
		var review api.ReviewResponse
		s.send("GET", fmt.Sprintf("%s/api/documents/%d/review", s.info.URL, d.ID), "", &review)
		if len(review.Doubts) == 0 {
			t.Errorf("%s asks nothing", d.Title)
			continue
		}
		q := review.Doubts[0]
		asked[d.Title] = q.Field + ": " + review.Reason
		for _, o := range q.Others {
			asked[d.Title] += " | " + o.Value
		}
	}
	if want := map[string]string{
		"Service plan":     "person: Is this for Alex or Sam? | Sam",
		"Refund letter":    "amount: Is the amount £18.20 or £182.00? | £182.00",
		"Scan 27 December": "date: The date on this document could not be used",
	}; !maps.Equal(asked, want) {
		t.Errorf("questions: %v", asked)
	}
}

var dated = regexp.MustCompile(`( (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec))? \d{4}$`)

// piles counts the series of three or more: one sender, type and title but for its date.
func piles(docs []api.DocumentRow) (n int) {
	seen := map[string]int{}
	for _, d := range docs {
		if d.Sender == nil || d.Type == nil {
			continue
		}
		key := d.Sender.Name + "/" + d.Type.Name + "/" + dated.ReplaceAllString(d.Title, "")
		if seen[key]++; seen[key] == 3 {
			n++
		}
	}
	return n
}

func TestFewHasTwentyPapersWithAndWithoutPiles(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		flags []string
		piles int
	}{"piles": {[]string{"-few"}, 2}, "no piles": {[]string{"-few", "-no-piles"}, 0}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := start(t, t.TempDir(), tc.flags...)
			defer s.stop()
			all := s.list("limit=100")
			if all.Total != 20 || piles(all.Documents) != tc.piles {
				t.Errorf("%d papers, %d piles: %v", all.Total, piles(all.Documents), titles(all.Documents))
			}
			if got := s.folders(s.info.Alex.Session); !maps.Equal(got, map[string]int{"Household": 15, "Car": 5}) {
				t.Errorf("folders: %v", got)
			}
			if got := s.list("added=7d").Total; got != 3 {
				t.Errorf("%d added this week", got)
			}
		})
	}
}

func TestManyWritesThatManyPapers(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), "-many", "500")
	defer s.stop()
	all := s.list("limit=100")
	if all.Total != 500 || piles(all.Documents) == 0 {
		t.Fatalf("%d papers, %d piles", all.Total, piles(all.Documents))
	}
	if got := s.list("due.from=" + time.Now().Format(time.DateOnly)).Total; got != 40 {
		t.Errorf("%d still to be paid", got)
	}
	if got := s.list("q=acme").Total; got == 0 {
		t.Error("a sender is not found by search")
	}
	// The stored file under them has a picture to show.
	if b := s.send("GET", fmt.Sprintf("%s/api/documents/%d/thumb", s.info.URL, all.Documents[0].ID), "", nil); len(b) == 0 {
		t.Error("no thumbnail")
	}
}
