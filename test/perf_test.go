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
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/search"
)

const (
	perfDocuments = 10000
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

// seedLibrary fills the library with documents that look like a household's:
// twelve attributes on, six of them lists or accounts holding 2,500 values between
// them, an amount and a date on each document, dates over eight years, two pages of
// text. It returns an account that a tenth of the documents are on.
func (r *rig) seedLibrary(owner person, collections []int64) (busyAccount int64) {
	r.t.Helper()
	rng := rand.New(rand.NewSource(1))
	names := func(table, prefix string, n int) []int64 {
		ids := make([]int64, n)
		for i := range ids {
			ids[i] = r.exec(fmt.Sprintf(`INSERT INTO %s (name) VALUES (?)`, table), fmt.Sprintf("%s %d", prefix, i))
		}
		return ids
	}
	senders, types, people, tags := names("senders", "Sender", 500), names("types", "Type", 40), names("people", "Person", 10), names("tags", "tag", 400)
	r.exec(`UPDATE attributes SET enabled = 1`)
	r.exec(`INSERT INTO attributes (key, name, kind, enabled, position, made_at) VALUES ('a100', 'Renewal', 'date', 1, 100, 1)`)
	attribute := map[string]int64{}
	for _, key := range []string{"account", "about", "amount", "due", "expires", "a100", "number"} {
		var id int64
		must(r.t, r.app.DB.R.QueryRow(`SELECT id FROM attributes WHERE key = ?`, key).Scan(&id))
		attribute[key] = id
	}
	value := func(key, name string) int64 {
		return r.exec(`INSERT INTO attribute_values (attribute_id, name) VALUES (?, ?)`, attribute[key], name)
	}
	accounts, things := make([]int64, 1000), make([]int64, 550)
	for i := range accounts {
		name := fmt.Sprintf("AE-%05d", i)
		accounts[i] = value("account", name)
		r.exec(`INSERT INTO attribute_ids (attribute_id, norm, value_id, shown) VALUES (?, ?, ?, ?)`,
			attribute["account"], idmatch.Norm(name), accounts[i], name)
	}
	for i := range things {
		things[i] = value("about", fmt.Sprintf("Thing %d", i))
	}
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
			var id int64
			// The sender the filter names and one account are busy, so that filtering by them leaves documents to count.
			from, account := rng.Intn(len(senders)), accounts[rng.Intn(len(accounts))]
			if i%10 == 0 {
				from, account = 6, accounts[0]
			}
			// Regular post: a sender writes one type under titles alike but for their date,
			// each title its own, so that none is remembered from another.
			title := fmt.Sprintf("%s %d %s %d", perfWords[from%len(perfWords)], day.Day(), day.Month(), day.Year())
			err := ins.QueryRow(collections[i%len(collections)], owner.ID, title, day.Format("2006-01-02"),
				senders[from], types[from%len(types)], sha, day.Unix(), day.Unix()).Scan(&id)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO document_values (document_id, attribute_id, value_id, one, printed)
				SELECT ?1, ?2, id, 1, name FROM attribute_values WHERE id = ?3 UNION ALL SELECT ?1, ?4, ?5, 1, ''`,
				id, attribute["account"], account, attribute["about"], things[rng.Intn(len(things))]); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO document_details (document_id, attribute_id, amount, currency) VALUES (?, ?, ?, 'GBP')`,
				id, attribute["amount"], rng.Intn(500_000)); err != nil {
				return err
			}
			for _, key := range []string{"due", "expires", "a100"} {
				if _, err := tx.Exec(`INSERT INTO document_details (document_id, attribute_id, text) VALUES (?, ?, ?)`,
					id, attribute[key], start.AddDate(0, 0, rng.Intn(8*365)).Format("2006-01-02")); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`INSERT INTO document_details (document_id, attribute_id, text) VALUES (?, ?, ?)`,
				id, attribute["number"], fmt.Sprintf("INV-%d", i)); err != nil {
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
	return accounts[0]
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

func TestPerfLibraryOf10000DocumentsAnswersWithinTheBudget(t *testing.T) {
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	cols := []int64{r.collection("Household"), r.collection("Work"), r.collection("Archive")}
	jo := r.person("Jo", "jo@example.com", everyday, false, cols[0])
	seeding := time.Now()
	busy := r.seedLibrary(alex, cols)
	underAccount := "account=" + itoa(busy) + "&amount.from=100&amount.to=400"
	t.Logf("seeded %d documents in %v", perfDocuments, time.Since(seeding).Round(time.Millisecond))

	// What the desk and the piles ask, timed straight after a start and before
	// anything has stemmed a title, then as later calls.
	r.stop()
	r.boot()
	for _, who := range []struct {
		name string
		u    person
	}{{"owner of everything", alex}, {"one collection", jo}} {
		web := r.signedIn(who.u)
		var piles api.PilesResponse
		timed := func(name, path string) {
			t.Helper()
			var res *resp
			start := time.Now()
			res = web.get(path)
			first := time.Since(start)
			took := median(func() { res = web.get(path) })
			res.want(t, 200)
			t.Logf("%-22s %-52s first: %v, median of %d: %v", who.name, name, first.Round(time.Millisecond), perfRuns, took.Round(time.Millisecond))
			if first > perfBudget || took > perfBudget {
				t.Errorf("%s: %s took %v first and %v after, budget %v", who.name, name, first, took, perfBudget)
			}
		}
		largest := "/api/piles?collection=" + itoa(cols[0])
		timed("piles of the largest folder", largest)
		timed("the desk", "/api/desk?today=2022-01-01")
		web.get(largest).want(t, 200).into(t, &piles)
		if len(piles.Piles) < 100 {
			t.Fatalf("%s: %d piles", who.name, len(piles.Piles))
		}
		big := slices.MaxFunc(piles.Piles, func(a, b api.Pile) int { return a.Count - b.Count })
		timed(fmt.Sprintf("listing a pile of %d", big.Count), "/api/documents?pile="+url.QueryEscape(big.Key))
		timed("listing the loose documents", "/api/documents?loose=1")
		timed("facets of the loose documents", "/api/facets?loose=1")
		var desk api.DeskResponse
		web.get("/api/desk?today=2022-01-01").want(t, 200).into(t, &desk)
		if desk.ComingTotal < 1000 || len(desk.Coming) != 50 || len(desk.Newest) != 5 {
			t.Fatalf("%s: the desk has %d of %d dates and %d newest", who.name, len(desk.Coming), desk.ComingTotal, len(desk.Newest))
		}
	}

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
		web.get("/api/documents?account="+itoa(busy)).want(t, 200).into(t, &lib)
		if lib.Total == 0 || lib.Total >= who.want/5 {
			t.Fatalf("%s: the account filter left %d of %d documents", who.name, lib.Total, who.want)
		}
		facets := func(filter string) (out api.FacetsResponse) {
			web.get("/api/facets?"+filter).want(t, 200).into(t, &out)
			return out
		}
		// Each end of the range has to leave some of the account's documents out.
		from, to := facets("account="+itoa(busy)+"&amount.from=100"), facets("account="+itoa(busy)+"&amount.to=400")
		both := facets(underAccount)
		if both.Total == 0 || from.Total >= lib.Total || to.Total >= lib.Total || both.Total >= from.Total || both.Total >= to.Total {
			t.Fatalf("%s: of the account's %d documents the amounts left %d from, %d to and %d between", who.name, lib.Total, from.Total, to.Total, both.Total)
		}
		if len(both.Attributes) != 6 {
			t.Fatalf("%s: %d attribute filters", who.name, len(both.Attributes))
		}
		for _, c := range []struct {
			name, path string
			budget     time.Duration
		}{
			{"listing by account", "/api/documents?account=" + itoa(busy), perfBudget},
			{"facets under an account and an amount range", "/api/facets?" + underAccount, perfBudget},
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

	// Whether a reader of one collection may search by an account's typed name
	// depends on every document of that account, so give one half the library.
	r.exec(`UPDATE document_values SET value_id = ?1 WHERE document_id % 2 = 0
		AND attribute_id = (SELECT attribute_id FROM attribute_values WHERE id = ?1)`, busy)
	r.exec(`UPDATE attribute_values SET own_name = 'Narrowboat' WHERE id = ?`, busy)
	must(t, r.app.DB.Write(t.Context(), func(tx *sql.Tx) error {
		for id := 2; id <= perfDocuments; id += 2 {
			if err := search.IndexDetails(t.Context(), tx, int64(id), search.Meta{Typed: []string{"Narrowboat"}}); err != nil {
				return err
			}
		}
		return nil
	}))
	// The account is on other collections too, so only the owner is found the name.
	var all, some api.DocumentsResponse
	r.signedIn(alex).get("/api/documents?q=narrowboat&sort=best").want(t, 200).into(t, &all)
	web := r.signedIn(jo)
	var res *resp
	took := median(func() { res = web.get("/api/documents?q=narrowboat&sort=best") })
	res.want(t, 200).into(t, &some)
	if all.Total != perfDocuments/2 || some.Total != 0 {
		t.Fatalf("the typed name found %d documents for the owner and %d for a reader of one collection", all.Total, some.Total)
	}
	t.Logf("%-22s %-52s median of %d: %v", "one collection", "keyword search, a named account on many documents", perfRuns, took.Round(time.Millisecond))
	if took > perfBudget {
		t.Errorf("the search with a named account took %v, budget %v", took, perfBudget)
	}

	// What is typed is read on each key, so it is timed over pages of full length.
	rng := rand.New(rand.NewSource(2))
	page := func() string {
		w := make([]string, 500)
		for i := range w {
			w[i] = perfWords[rng.Intn(len(perfWords))]
		}
		return strings.Join(w, " ")
	}
	must(t, r.app.DB.Write(t.Context(), func(tx *sql.Tx) error {
		for id := 1; id <= perfDocuments; id++ {
			if err := search.IndexPages(t.Context(), tx, int64(id), []search.PageText{{Page: 1, Text: page()}, {Page: 2, Text: page()}}); err != nil {
				return err
			}
		}
		return nil
	}))
	for _, who := range []struct {
		name string
		u    person
	}{{"owner of everything", alex}, {"one collection", jo}} {
		web := r.signedIn(who.u)
		for _, c := range []struct{ name, typed string }{
			{"read, a misspelt word", "insurence"},                                     //nolint:misspell // misspelt on purpose
			{"read, a misspelt word and a year", "how much was the insurence in 2023"}, //nolint:misspell // misspelt on purpose
		} {
			var got api.SearchReadResponse
			took := median(func() { res = web.get("/api/search/read?q=" + url.QueryEscape(c.typed)) })
			res.want(t, 200).into(t, &got)
			if len(got.Mended) != 1 || got.Mended[0].To != "insurance" || len(got.Documents) == 0 {
				t.Fatalf("%s: %q was read as %+v", who.name, c.typed, got)
			}
			t.Logf("%-22s %-52s median of %d: %v", who.name, c.name, perfRuns, took.Round(time.Millisecond))
			if took > perfBudget {
				t.Errorf("%s: %s took %v, budget %v", who.name, c.name, took, perfBudget)
			}
		}
	}
}
