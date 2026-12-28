//go:build dev

package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/search"
)

type embedded struct {
	title, sender, text string
	score               float32
}

// shelf is the stand-in's own papers: the household's, and the ones every run
// files.
func shelf() []embedded {
	var out []embedded
	add := func(title, sender string, pages ...string) {
		out = append(out, embedded{title: title, sender: sender, text: strings.Join(pages, "\n")})
	}
	paperOf := func(p paper) {
		var pages []string
		for i := range p.Pages {
			pages = append(pages, p.text(i+1))
		}
		add(p.Title, p.Sender, pages...)
	}
	for n := 100; n < 220; n++ {
		paperOf(makePaper(n, 1+n%9/8*3))
	}
	paperOf(makePaper(tenancy, 12))
	for _, k := range householdPapers {
		add(k.answer["title"].(string), k.answer["sender"].(string), strings.Join(k.lines, "\n"))
	}
	for _, a := range americanPapers {
		add(a.title, "Vandelay Services", a.title+"\n"+a.note)
	}
	// As the seed files them.
	add("Home insurance renewal Jan 2024", "Initech Insurance", "Initech Insurance\nHome insurance renewal Jan 2024\nReference 1002\nIssued to Alex at 1 Example Street")
	return out
}

func TestVectorsFindTheStandInsPapersByMeaning(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(fakeAI))
	t.Cleanup(srv.Close)
	client := ai.New(ai.OpenAI, "key", ai.WithBaseURL(srv.URL), ai.WithHTTPClient(srv.Client()))
	embed := func(texts []string) [][]float32 {
		v, _, err := client.Embed(t.Context(), "text-embedding-3-small", texts)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	dot := func(a, b []float32) (s float32) {
		for i := range a {
			s += a[i] * b[i]
		}
		return s
	}
	papers := shelf()
	// As they are embedded: title and sender with each chunk.
	var chunks []string
	var of []int
	for i, p := range papers {
		for c, err := range search.Chunks(func(yield func(search.PageText, error) bool) { yield(search.PageText{Page: 1, Text: p.text}, nil) }) {
			if err != nil {
				t.Fatal(err)
			}
			chunks, of = append(chunks, p.title+"\n"+p.sender+"\n"+c.Text), append(of, i)
		}
	}
	vecs := embed(chunks)
	// ranked is the papers nearest first, and the search's own vector.
	ranked := func(query string) ([]embedded, []float32) {
		q := embed([]string{query})[0]
		out := slices.Clone(papers)
		for i, v := range vecs {
			out[of[i]].score = max(out[of[i]].score, dot(q, v))
		}
		slices.SortStableFunc(out, func(a, b embedded) int {
			if a.score > b.score {
				return -1
			}
			if a.score < b.score {
				return 1
			}
			return 0
		})
		return out, q
	}
	// Close enough to be shown is 0.30.
	near := func(query string) []embedded {
		all, _ := ranked(query)
		return all[:slices.IndexFunc(all, func(p embedded) bool { return p.score < 0.30 })]
	}

	t.Run("other words than the page uses", func(t *testing.T) {
		all, q := ranked("cover if the heating breaks")
		first := all[0]
		if !strings.HasPrefix(first.title, "Home insurance renewal") || !strings.Contains(first.text, "Home emergency cover") {
			t.Fatalf("first = %q from %q, %v", first.title, first.sender, first.score)
		}
		sentences := strings.SplitAfter(strings.ReplaceAll(first.text, "\n", " "), ". ")
		best, score := "", float32(0)
		for i, v := range embed(sentences) {
			if s := dot(q, v); s > score {
				best, score = sentences[i], s
			}
		}
		// A passage is quoted from 0.35.
		if !strings.Contains(best, "Home emergency cover includes the boiler") || score < 0.35 {
			t.Errorf("closest passage, %v: %q", score, best)
		}
	})
	t.Run("another language", func(t *testing.T) {
		found := near("Garantie Spülmaschine")
		if len(found) == 0 {
			t.Fatal("nothing found")
		}
		for _, p := range found {
			if p.sender != "Beispiel & Söhne Büro" {
				t.Errorf("%q from %q is close, %v", p.title, p.sender, p.score)
			}
		}
	})
	t.Run("salary finds every payslip", func(t *testing.T) {
		found := near("salary")
		is := func(p embedded) bool { return strings.HasPrefix(p.title, "Payslip") }
		count := func(of []embedded) (n int) {
			for _, p := range of {
				if is(p) {
					n++
				}
			}
			return n
		}
		if count(papers) == 0 || count(found) != count(papers) {
			t.Fatalf("%d payslips close of %d", count(found), count(papers))
		}
		// Nearly every bill says "please pay".
		for _, p := range found {
			if !is(p) && !strings.Contains(p.text, "Salary") {
				t.Errorf("%q is close without a salary, %v", p.title, p.score)
			}
		}
	})
	for _, query := range []string{"pizza", "asdf"} {
		if found := near(query); len(found) > 0 {
			t.Errorf("%s: %d close, first %q, %v", query, len(found), found[0].title, found[0].score)
		}
	}
}
