//go:build perf

// The library-size check is behind the perf tag so that timings are never taken
// under the race detector or alongside a full suite. Run it on its own:
//
//	go test -tags perf -run Perf -v ./test
package test

import (
	"database/sql"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/search"
)

const (
	perfDocuments = 5000
	// The spec asks for "well under a second" on the target machine. Listing,
	// facets and a selective search measure in single or low double-digit
	// milliseconds, so a quarter of a second is a wide margin for a busy machine
	// that still catches a query that has started to scan.
	perfBudget = 250 * time.Millisecond
	// A word on about half of all pages must still come back inside the
	// spec's second; it measures near half of that on a loaded laptop, so the
	// ceiling is the spec's own and not tighter.
	perfBroadBudget = time.Second
	perfRuns        = 5
)

var perfWords = strings.Fields("invoice energy water boiler mortgage statement insurance policy tax return receipt warranty lease school medical bank transfer payment annual summary notice")

// seedLibrary fills the library with documents that look like a household's: a few
// dozen senders, some types, people and tags, dates over eight years, two pages of text.
func (r *rig) seedLibrary(owner person, collections []int64) {
	r.t.Helper()
	rng := rand.New(rand.NewSource(1))
	names := func(table, prefix string, n int) []int64 {
		ids := make([]int64, n)
		for i := range ids {
			ids[i] = r.exec(fmt.Sprintf(`INSERT INTO %s (name) VALUES (?)`, table), fmt.Sprintf("%s %d", prefix, i))
		}
		return ids
	}
	senders, types, people, tags := names("senders", "Sender", 60), names("types", "Type", 12), names("people", "Person", 5), names("tags", "tag", 80)
	// 150 distinct words: any of the first twenty is on about half of all pages.
	vocabulary := slices.Clone(perfWords)
	for i := len(vocabulary); i < 150; i++ {
		vocabulary = append(vocabulary, fmt.Sprintf("word%d", i))
	}
	text := func(rare bool) string {
		w := make([]string, 120)
		for i := range w {
			w[i] = vocabulary[rng.Intn(len(vocabulary))]
		}
		if rare {
			w[rng.Intn(len(w))] = "zeppelin"
		}
		return strings.Join(w, " ")
	}
	err := r.app.DB.Write(r.t.Context(), func(tx *sql.Tx) error {
		ins, err := tx.Prepare(`INSERT INTO documents (collection_id, owner_id, title, doc_date, sender_id, type_id, status, filename, mime, sha256, pages, source, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 'ready', 'x.pdf', 'application/pdf', ?, 2, 'upload', ?, ?) RETURNING id`)
		if err != nil {
			return err
		}
		tag, err := tx.Prepare(`INSERT INTO document_tags (document_id, tag_id) VALUES (?, ?)`)
		if err != nil {
			return err
		}
		person, err := tx.Prepare(`INSERT INTO document_people (document_id, person_id) VALUES (?, ?)`)
		if err != nil {
			return err
		}
		start := time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC)
		for i := range perfDocuments {
			day := start.AddDate(0, 0, rng.Intn(8*365))
			sha := fmt.Sprintf("%064x", i+1)
			title := fmt.Sprintf("%s %d", perfWords[rng.Intn(len(perfWords))], i)
			var id int64
			err := ins.QueryRow(collections[i%len(collections)], owner.ID, title, day.Format("2006-01-02"),
				senders[rng.Intn(len(senders))], types[rng.Intn(len(types))], sha, day.Unix(), day.Unix()).Scan(&id)
			if err != nil {
				return err
			}
			if _, err := person.Exec(id, people[rng.Intn(len(people))]); err != nil {
				return err
			}
			picked := map[int64]bool{}
			for range 2 {
				picked[tags[rng.Intn(len(tags))]] = true
			}
			for t := range picked {
				if _, err := tag.Exec(id, t); err != nil {
					return err
				}
			}
			if err := search.IndexMeta(r.t.Context(), tx, id, title, "", nil, ""); err != nil {
				return err
			}
			if err := search.IndexPages(r.t.Context(), tx, id, []search.PageText{{Page: 1, Text: text(i%500 == 0)}, {Page: 2, Text: text(false)}}); err != nil {
				return err
			}
		}
		return nil
	})
	must(r.t, err)
}

// median runs the call perfRuns times and returns the middle duration.
func median(call func()) time.Duration {
	var d []time.Duration
	for range perfRuns {
		start := time.Now()
		call()
		d = append(d, time.Since(start))
	}
	slices.Sort(d)
	return d[len(d)/2]
}

func TestPerfLibraryOf5000DocumentsAnswersWithinTheBudget(t *testing.T) {
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	cols := []int64{r.collection("Household"), r.collection("Work"), r.collection("Archive")}
	jo := r.person("Jo", "jo@example.com", everyday, false, cols[0])
	seeding := time.Now()
	r.seedLibrary(alex, cols)
	t.Logf("seeded %d documents in %v", perfDocuments, time.Since(seeding).Round(time.Millisecond))

	for _, who := range []struct {
		name string
		u    person
		want int
	}{{"owner of everything", alex, perfDocuments}, {"one collection", jo, (perfDocuments + 2) / 3}} {
		web := r.signedIn(who.u)
		var lib api.DocumentsResponse
		web.get("/api/documents").want(t, 200).into(t, &lib)
		if lib.Total != who.want {
			t.Fatalf("%s: library total %d, want %d", who.name, lib.Total, who.want)
		}
		// A filter that matches nothing, or everything, would time the wrong work.
		web.get("/api/documents?year=2023&sender=7").want(t, 200).into(t, &lib)
		if lib.Total == 0 || lib.Total >= who.want/10 {
			t.Fatalf("%s: year and sender filter left %d of %d documents", who.name, lib.Total, who.want)
		}
		for _, c := range []struct {
			name, path string
			budget     time.Duration
		}{
			{"listing", "/api/documents", perfBudget},
			{"listing, newest first, filtered by year and sender", "/api/documents?year=2023&sender=7", perfBudget},
			{"facets", "/api/facets", perfBudget},
			{"facets under a filter", "/api/facets?year=2023&type=3", perfBudget},
			{"keyword search, rare word (10 documents)", "/api/documents?q=zeppelin&sort=best", perfBudget},
			{"keyword search, two common words", "/api/documents?q=boiler+energy&sort=best", perfBroadBudget},
			{"keyword search, common word", "/api/documents?q=invoice&sort=best", perfBroadBudget},
			{"keyword search, word typed so far", "/api/documents?q=inv&sort=best", perfBudget},
		} {
			var res *resp
			took := median(func() { res = web.get(c.path) })
			res.want(t, 200)
			t.Logf("%-22s %-52s median of %d: %v", who.name, c.name, perfRuns, took.Round(time.Millisecond))
			if took > c.budget {
				t.Errorf("%s: %s took %v, budget %v", who.name, c.name, took, c.budget)
			}
		}
	}
}
