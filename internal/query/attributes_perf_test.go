//go:build perf

// Timings are behind the perf tag so that they are never taken under the race
// detector or alongside a full suite. Run it on its own:
//
//	go test -tags perf -run Attribute -v ./internal/query
package query_test

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

const (
	perfDocuments = 5000
	perfBudget    = 250 * time.Millisecond
	perfRuns      = 5
)

// seedPerf fills 5,000 documents over three collections with twelve attributes,
// six of them lists or accounts holding 2,500 values between them, and each
// document with something for every one.
func seedPerf(t *testing.T) (*db.DB, attributes.Set) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	err = d.Write(context.Background(), func(tx *sql.Tx) error {
		rng := rand.New(rand.NewSource(1))
		must := func(q string, a ...any) {
			if _, err := tx.Exec(q, a...); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		must(`INSERT INTO users (id, email, created_at) VALUES (1,'alex@example.com',1),(2,'sam@example.com',1)`)
		must(`INSERT INTO collections (id, name) VALUES (1,'Home'),(2,'Work'),(3,'Tax')`)
		must(`UPDATE attributes SET enabled = 1`)
		// Origin's own two, so that the ids below are free.
		must(`DELETE FROM attribute_values`)
		must(`INSERT INTO attributes (id, key, name, kind, position, made_at) VALUES (100, 'a100', 'Renewal', 'date', 100, 1)`)
		for table, n := range map[string]int{"senders": 500, "types": 40, "people": 10, "tags": 400} {
			for i := 1; i <= n; i++ {
				must(`INSERT INTO `+table+` (id, name) VALUES (?, ?)`, i, fmt.Sprintf("%s %d", table, i))
			}
		}
		attribute := map[string]int64{}
		rows, err := tx.Query(`SELECT key, id FROM attributes`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var key string
			var id int64
			if err := rows.Scan(&key, &id); err != nil {
				return err
			}
			attribute[key] = id
		}
		if err := rows.Close(); err != nil {
			return err
		}
		const accounts, things = 1000, 550
		for i := 1; i <= accounts; i++ {
			must(`INSERT INTO attribute_values (id, attribute_id, name) VALUES (?, ?, ?)`, i, attribute["account"], fmt.Sprintf("AE-%05d", i))
		}
		for i := 1; i <= things; i++ {
			must(`INSERT INTO attribute_values (id, attribute_id, name) VALUES (?, ?, ?)`, accounts+i, attribute["about"], fmt.Sprintf("Thing %d", i))
		}
		sha := strings.Repeat("0", 64)
		day := func() string {
			return time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, rng.Intn(3000)).Format("2006-01-02")
		}
		for id := 1; id <= perfDocuments; id++ {
			must(`INSERT INTO documents (id, collection_id, owner_id, title, doc_date, sender_id, type_id, note, status, sha256, source, created_at, updated_at)
				VALUES (?,?,?,?,?,?,?,'keep','ready',?,'upload',?,1)`,
				id, 1+id%3, 1+id%2, fmt.Sprintf("Doc %d", id), day(), 1+rng.Intn(500), 1+rng.Intn(40), sha, id)
			must(`INSERT INTO document_people VALUES (?, ?)`, id, 1+rng.Intn(10))
			tag := rng.Intn(400)
			must(`INSERT INTO document_tags VALUES (?, ?), (?, ?)`, id, 1+tag, id, 1+(tag+1)%400)
			// The first account is busy, so that a choice of it leaves documents to count.
			account := 1 + rng.Intn(accounts)
			if id%10 == 0 {
				account = 1
			}
			must(`INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (?, ?, ?, 1), (?, ?, ?, 1)`,
				id, attribute["account"], account, id, attribute["about"], accounts+1+rng.Intn(things))
			must(`INSERT INTO document_details (document_id, attribute_id, amount, currency) VALUES (?, ?, ?, 'GBP')`,
				id, attribute["amount"], rng.Intn(500_000))
			for _, key := range []string{"due", "expires", "a100"} {
				must(`INSERT INTO document_details (document_id, attribute_id, text) VALUES (?, ?, ?)`, id, attribute[key], day())
			}
			must(`INSERT INTO document_details (document_id, attribute_id, text) VALUES (?, ?, ?)`, id, attribute["number"], fmt.Sprintf("INV-%d", id))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return d, load(t, d)
}

// statements are those of one answer of facets: the counts the library has
// always had and, when with is set, those of the other attributes.
func statements(t *testing.T, p authz.Principal, f query.Filter, set attributes.Set, with bool) (out []statement) {
	t.Helper()
	add := func(name, sql string, args []any, err error) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, statement{name, sql, args})
	}
	where, args := query.Where(p, f, "d", query.FacetNone)
	add("total", "SELECT COUNT(*) FROM documents d WHERE "+where, args, nil)
	for _, facet := range []query.Facet{query.FacetSender, query.FacetType, query.FacetPerson, query.FacetTag, query.FacetCollection, query.FacetStatus, query.FacetYear} {
		sql, args, err := query.FacetSQL(p, f, facet)
		add(fmt.Sprintf("facet %d", facet), sql, args, err)
	}
	sql, args := query.DateRangeSQL(p, f)
	add("date range", sql, args, nil)
	if !with {
		return out
	}
	for _, key := range []string{"account", "about"} {
		sql, args, err := query.AttributeFacetSQL(p, f, attribute(t, set, key))
		add(key, sql, args, err)
	}
	for _, key := range []string{"amount", "due", "expires", "a100"} {
		sql, args, err := query.RangeFacetSQL(p, f, attribute(t, set, key))
		add(key, sql, args, err)
	}
	return out
}

type statement struct {
	name, sql string
	args      []any
}

// run reads every row of the statement and returns how many there were.
func run(t *testing.T, d *db.DB, s statement) (n int) {
	t.Helper()
	rows, err := d.R.Query(s.sql, s.args...)
	if err != nil {
		t.Fatalf("%s: %v", s.sql, err)
	}
	defer rows.Close()
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return n
}

// median runs the statements perfRuns times and returns the middle duration.
func median(t *testing.T, d *db.DB, all []statement) time.Duration {
	t.Helper()
	var took []time.Duration
	for range perfRuns {
		start := time.Now()
		for _, s := range all {
			run(t, d, s)
		}
		took = append(took, time.Since(start))
	}
	slices.Sort(took)
	return took[len(took)/2]
}

// logPlans says, for a set of statements over the budget, where the time goes.
func logPlans(t *testing.T, d *db.DB, all []statement) {
	t.Helper()
	for _, s := range all {
		t.Logf("%s: %v\n%s", s.name, median(t, d, []statement{s}), s.sql)
		rows, err := d.R.Query("EXPLAIN QUERY PLAN "+s.sql, s.args...)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			t.Logf("    %d %d %s", id, parent, detail)
		}
		rows.Close()
	}
}

func TestAttributeFacetsOf5000DocumentsAnswerWithinTheBudget(t *testing.T) {
	d, set := seedPerf(t)
	for _, who := range []struct {
		name string
		p    authz.Principal
	}{
		{"every collection", authz.Principal{UserID: 1, AllCollections: true}},
		{"one collection", authz.Principal{UserID: 3, Collections: []int64{1}}},
	} {
		for _, c := range []struct{ name, q string }{
			{"bare", ""},
			{"an account and an amount range", "account=1&amount.from=100&amount.to=4000"},
		} {
			f := parseWith(t, set, c.q)
			every := statements(t, who.p, f, set, true)
			for _, s := range every {
				if run(t, d, s) == 0 {
					t.Fatalf("%s, %s: %s is empty", who.name, c.name, s.name)
				}
			}
			before := median(t, d, statements(t, who.p, f, set, false))
			took := median(t, d, every)
			t.Logf("%-18s %-32s median of %d: %v, of which the attributes add %v", who.name, c.name, perfRuns,
				took.Round(time.Millisecond), (took - before).Round(time.Millisecond))
			if took > perfBudget {
				t.Errorf("%s, %s took %v, budget %v", who.name, c.name, took, perfBudget)
				logPlans(t, d, every)
			}
		}
	}
}
