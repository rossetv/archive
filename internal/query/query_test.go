package query_test

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

// seed makes n documents: collection 1+i%3, owner 1+i%2, sender 1+i%5,
// type 1+i%4, person 1+i%3, status by i%3, date in 2023 or 2024 (every 7th
// has none and falls back to created_at in 2022), tags 1 for i%2==0 and 2 for i%3==0.
func seed(t testing.TB, n int) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	tx, err := d.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	must := func(q string, a ...any) {
		if _, err := tx.Exec(q, a...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must(`INSERT INTO users (id, email, created_at) VALUES (1,'alex@example.com',1),(2,'sam@example.com',1)`)
	must(`INSERT INTO collections (id, name) VALUES (1,'Home'),(2,'Work'),(3,'Tax')`)
	for i := 1; i <= 5; i++ {
		must(`INSERT INTO senders (id, name) VALUES (?,?)`, i, fmt.Sprintf("Sender %d", i))
	}
	for i := 1; i <= 4; i++ {
		must(`INSERT INTO types (id, name) VALUES (?,?)`, i, fmt.Sprintf("Type %d", i))
	}
	for i := 1; i <= 3; i++ {
		must(`INSERT INTO people (id, name) VALUES (?,?)`, i, fmt.Sprintf("Person %d", i))
	}
	must(`INSERT INTO tags (id, name) VALUES (1,'red'),(2,'blue'),(3,'unused')`)
	created := time.Date(2022, 6, 1, 12, 0, 0, 0, time.UTC).Unix()
	sha := strings.Repeat("0", 64)
	statuses := []string{"processing", "ready", "needs_look"}
	for i := 0; i < n; i++ {
		var date any
		if i%7 != 0 {
			date = fmt.Sprintf("%d-%02d-%02d", 2023+i%2, 1+i%12, 1+i%28)
		}
		var trashed any
		if i%10 == 9 {
			trashed = 5
		}
		must(`INSERT INTO documents (collection_id, owner_id, title, doc_date, sender_id, type_id, status, sha256, source, created_at, updated_at, trashed_at)
			VALUES (?,?,?,?,?,?,?,?,'upload',?,?,?)`,
			1+i%3, 1+i%2, fmt.Sprintf("Doc %04d", i), date, 1+i%5, 1+i%4, statuses[i%3], sha, created+int64(i), 1, trashed)
		id := i + 1
		must(`INSERT INTO document_people VALUES (?,?)`, id, 1+i%3)
		if i%4 == 0 {
			must(`INSERT OR IGNORE INTO document_people VALUES (?,2)`, id)
		}
		if i%2 == 0 {
			must(`INSERT INTO document_tags VALUES (?,1)`, id)
		}
		if i%3 == 0 {
			must(`INSERT INTO document_tags VALUES (?,2)`, id)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return d
}

func docIDs(t testing.TB, d *db.DB, p authz.Principal, f query.Filter, sort query.Sort, limit int, c *query.Cursor) []int64 {
	t.Helper()
	w, args := query.Where(p, f, "d", query.FacetNone)
	cc, cargs, err := query.CursorClause("d", sort, c)
	if err != nil {
		t.Fatal(err)
	}
	if cc != "" {
		w += " AND " + cc
		args = append(args, cargs...)
	}
	args = append(args, limit)
	rows, err := d.R.Query(`SELECT d.id FROM documents d WHERE `+w+` ORDER BY `+query.OrderBy("d", sort)+` LIMIT ?`, args...)
	if err != nil {
		t.Fatalf("%s: %v", w, err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

var all = authz.Principal{UserID: 1, AllCollections: true}

func parse(t *testing.T, q string) query.Filter {
	t.Helper()
	v, _ := url.ParseQuery(q)
	f, err := query.Parse(v)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// 50 docs, ids 1..50; id = i+1, so id%10==0 are trashed.
func TestScopeNeverLeaks(t *testing.T) {
	d := seed(t, 50)
	p := authz.Principal{UserID: 1, Collections: []int64{1}}
	for _, id := range docIDs(t, d, p, query.Filter{}, query.SortOldest, 100, nil) {
		i := id - 1
		if i%3 != 0 && i%2 != 0 { // not in collection 1 and not owned by user 1
			t.Fatalf("doc %d is out of scope", id)
		}
		if i%10 == 9 {
			t.Fatalf("trashed doc %d listed as live", id)
		}
	}
}

func TestTrashSplit(t *testing.T) {
	d := seed(t, 50)
	live := docIDs(t, d, all, query.Filter{}, query.SortOldest, 100, nil)
	trash := docIDs(t, d, all, query.Filter{Which: authz.InTrash}, query.SortOldest, 100, nil)
	if len(live) != 45 || len(trash) != 5 {
		t.Fatalf("live %d trash %d", len(live), len(trash))
	}
}

func TestFacetsOrWithinAndAcross(t *testing.T) {
	d := seed(t, 50)
	cases := []struct {
		name, q string
		match   func(i int64) bool
	}{
		{"sender or", "sender=1&sender=2", func(i int64) bool { return i%5 == 0 || i%5 == 1 }},
		{"type or", "type=1&type=3", func(i int64) bool { return i%4 == 0 || i%4 == 2 }},
		{"person", "person=2", func(i int64) bool { return i%3 == 1 || i%4 == 0 }},
		{"any of two people", "person=1&person=2", func(i int64) bool { return i%3 != 2 || i%4 == 0 }},
		{"collection", "collection=3&collection=1", func(i int64) bool { return i%3 == 2 || i%3 == 0 }},
		{"status", "status=ready&status=needs_look", func(i int64) bool { return i%3 != 0 }},
		{"across facets", "sender=1&type=1", func(i int64) bool { return i%5 == 0 && i%4 == 0 }},
		{"tags and", "tag=1&tag=2", func(i int64) bool { return i%2 == 0 && i%3 == 0 }},
		{"one tag", "tag=2", func(i int64) bool { return i%3 == 0 }},
		{"year skips undated", "year=2023", func(i int64) bool { return i%7 != 0 && i%2 == 0 }},
		{"creation year matches nothing", "year=2022", func(i int64) bool { return false }},
		{"no date", "date=none", func(i int64) bool { return i%7 == 0 }},
		{"no date with a year is their union", "date=none&year=2023", func(i int64) bool { return i%7 == 0 || i%2 == 0 }},
		{"year or", "year=2023&year=2024", func(i int64) bool { return i%7 != 0 }},
		{"date range inclusive", "from=2023-03-05&to=2023-03-05", func(i int64) bool { return i%7 != 0 && i%2 == 0 && 1+i%12 == 3 && 1+i%28 == 5 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var want []int64
			for i := int64(0); i < 50; i++ {
				if i%10 != 9 && c.match(i) {
					want = append(want, i+1)
				}
			}
			got := docIDs(t, d, all, parse(t, c.q), query.SortOldest, 100, nil)
			slices.Sort(got)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v want %v", got, want)
			}
		})
	}
}

func TestUndatedDocsAreNotFilteredByCreationDate(t *testing.T) {
	d := seed(t, 50)
	got := docIDs(t, d, all, parse(t, "from=2022-06-01&to=2022-06-02"), query.SortOldest, 100, nil)
	if len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestYearFacetCountsOnlyDatedAndIgnoresNoDate(t *testing.T) {
	d := seed(t, 50)
	for _, q := range []string{"", "date=none", "year=2023"} {
		sum := 0
		for _, r := range facetRows(t, d, all, parse(t, q), query.FacetYear) {
			if r.ID == 2022 {
				t.Fatalf("%q: undated docs counted under their creation year", q)
			}
			sum += r.Count
		}
		if sum != 38 { // 45 live docs minus 7 undated live ones
			t.Fatalf("%q: year counts sum to %d", q, sum)
		}
	}
}

type facetRow struct {
	ID    int64
	Name  string
	Count int
}

func facetRows(t *testing.T, d *db.DB, p authz.Principal, f query.Filter, facet query.Facet) []facetRow {
	t.Helper()
	sql, args, err := query.FacetSQL(p, f, facet)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.R.Query(sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	defer rows.Close()
	var out []facetRow
	for rows.Next() {
		var r facetRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Count); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestFacetCountsSkipOwnSelection(t *testing.T) {
	d := seed(t, 50)
	f := parse(t, "sender=1&type=1")
	senders := facetRows(t, d, all, f, query.FacetSender)
	// Type 1 is i%4==0; senders are i%5, so every sender still appears despite sender=1.
	if len(senders) != 5 {
		t.Fatalf("sender facet hides siblings: %v", senders)
	}
	sum := 0
	for _, r := range senders {
		sum += r.Count
	}
	want := len(docIDs(t, d, all, parse(t, "type=1"), query.SortOldest, 100, nil))
	if sum != want {
		t.Fatalf("sender counts %d, list for type=1 has %d", sum, want)
	}
	// The count for a value equals what the list shows after choosing it.
	for _, r := range senders {
		n := len(docIDs(t, d, all, parse(t, fmt.Sprintf("type=1&sender=%d", r.ID)), query.SortOldest, 100, nil))
		if n != r.Count {
			t.Fatalf("sender %d: facet %d list %d", r.ID, r.Count, n)
		}
	}
}

func TestFacetsOnlyShowInScopeValuesWithDocuments(t *testing.T) {
	d := seed(t, 50)
	if _, err := d.W.Exec(`INSERT INTO senders (id, name) VALUES (9, 'Nobody Sent')`); err != nil {
		t.Fatal(err)
	}
	p := authz.Principal{UserID: 1, Collections: []int64{1}}
	for _, facet := range []query.Facet{query.FacetSender, query.FacetType, query.FacetPerson, query.FacetCollection, query.FacetTag, query.FacetYear, query.FacetStatus} {
		rows := facetRows(t, d, p, query.Filter{}, facet)
		total := 0
		for _, r := range rows {
			if r.Count < 1 || r.Name == "Nobody Sent" || r.Name == "unused" {
				t.Fatalf("facet %d row %v", facet, r)
			}
			total += r.Count
		}
		if facet == query.FacetCollection {
			if total != len(docIDs(t, d, p, parse(t, "collection=1"), query.SortOldest, 100, nil)) {
				t.Fatalf("collection total %d", total)
			}
		}
	}
	years := facetRows(t, d, all, query.Filter{}, query.FacetYear)
	if len(years) != 2 || years[0].ID != 2024 || years[1].Name != "2023" {
		t.Fatalf("years %v", years)
	}
	status := facetRows(t, d, all, parse(t, "status=ready"), query.FacetStatus)
	if len(status) != 3 {
		t.Fatalf("status facet ignored own selection wrongly: %v", status)
	}
	trash := facetRows(t, d, all, query.Filter{Which: authz.InTrash}, query.FacetStatus)
	n := 0
	for _, r := range trash {
		n += r.Count
	}
	if n != 5 {
		t.Fatalf("trash facet %d", n)
	}
}

func TestDateRange(t *testing.T) {
	d := seed(t, 50)
	sql, args := query.DateRangeSQL(all, parse(t, "year=2024&from=2024-01-01"))
	var lo, hi string
	if err := d.R.QueryRow(sql, args...).Scan(&lo, &hi); err != nil {
		t.Fatal(err)
	}
	if lo != "2023-01-09" || hi < "2024-01-01" {
		t.Fatalf("range %s..%s should ignore year and date selection", lo, hi)
	}
}

func TestExtraClauseComposes(t *testing.T) {
	d := seed(t, 50)
	w, args := query.Where(all, parse(t, "sender=1"), "d", query.FacetNone,
		query.Clause{SQL: "d.id IN (?,?,?)", Args: []any{1, 2, 6}})
	rows, err := d.R.Query(`SELECT d.id FROM documents d WHERE `+w+` ORDER BY d.id`, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []int
	for rows.Next() {
		var id int
		_ = rows.Scan(&id)
		got = append(got, id)
	}
	if !slices.Equal(got, []int{1, 6}) {
		t.Fatalf("got %v", got)
	}
}

func TestPagingIsStableWhenRowsAreInserted(t *testing.T) {
	for _, sort := range []query.Sort{query.SortNewest, query.SortOldest, query.SortAdded, query.SortTitle} {
		t.Run(string(sort), func(t *testing.T) {
			d := seed(t, 50)
			want := docIDs(t, d, all, query.Filter{}, sort, 100, nil)
			var got []int64
			var c *query.Cursor
			for page := 0; ; page++ {
				ids := docIDs(t, d, all, query.Filter{}, sort, 10, c)
				if len(ids) == 0 {
					break
				}
				got = append(got, ids...)
				last := ids[len(ids)-1]
				var key string
				if err := d.R.QueryRow(`SELECT CAST(`+query.KeyExpr("d", sort)+` AS TEXT) FROM documents d WHERE d.id = ?`, last).Scan(&key); err != nil {
					t.Fatal(err)
				}
				rt, err := query.DecodeCursor(query.Cursor{Key: key, ID: last}.Encode())
				if err != nil {
					t.Fatal(err)
				}
				c = rt
				if page == 0 { // a new document that sorts first lands between pages
					if _, err := d.W.Exec(`INSERT INTO documents (collection_id, owner_id, title, doc_date, sha256, source, created_at, updated_at)
						VALUES (1,1,'AAA first','2030-01-01',?, 'upload', 9999999999, 1)`, strings.Repeat("0", 64)); err != nil {
						t.Fatal(err)
					}
				}
			}
			got = slices.DeleteFunc(got, func(id int64) bool { return id == 51 }) // inserted mid-paging; may only appear after the cursor
			if !slices.Equal(got, want) {
				t.Fatalf("paging skipped or repeated rows:\n got %v\nwant %v", got, want)
			}
		})
	}
}

func TestCursorAndSortValidation(t *testing.T) {
	if c, err := query.DecodeCursor(""); c != nil || err != nil {
		t.Fatal("empty cursor is the first page")
	}
	for _, bad := range []string{"!!!", "bm90anNvbg", "eyJpIjotMX0"} {
		if _, err := query.DecodeCursor(bad); err == nil {
			t.Errorf("cursor %q accepted", bad)
		}
	}
	if _, _, err := query.CursorClause("d", query.SortAdded, &query.Cursor{Key: "abc"}); err == nil {
		t.Error("non-numeric added cursor accepted")
	}
	if s, _ := query.ParseSort("", true); s != query.SortBest {
		t.Error("search defaults to best")
	}
	if s, _ := query.ParseSort("", false); s != query.SortNewest {
		t.Error("default is newest")
	}
	if _, err := query.ParseSort("best", false); err == nil {
		t.Error("best without a search accepted")
	}
	if _, err := query.ParseSort("x; drop", false); err == nil {
		t.Error("unknown sort accepted")
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	long := strings.Repeat("a", 201)
	many := ""
	for i := 1; i <= 51; i++ {
		many += fmt.Sprintf("&tag=%d", i)
	}
	for _, q := range []string{"sender=0", "sender=-1", "type=abc", "status=done", "year=24", "date=soon", "from=2024-13-01",
		"to=2024-1-1", "from=2024-02-01&to=2024-01-01", "q=" + long, many} {
		v, _ := url.ParseQuery(q)
		if _, err := query.Parse(v); err == nil {
			t.Errorf("%.40q accepted", q)
		}
	}
	f := parse(t, "q=%20hello%20&sender=2&sender=2&sender=3&status=ready&year=2024&from=2024-01-01")
	if f.Q != "hello" || !slices.Equal(f.Senders, []int64{2, 3}) || f.From != "2024-01-01" {
		t.Fatalf("%+v", f)
	}
}

func TestAPileKeyIsReadBackAsWritten(t *testing.T) {
	want := query.Pile{Sender: 11, Type: 3, Stem: "rechnung nr. 5"}
	if f := parse(t, "pile="+url.QueryEscape(want.Key())+"&pile="+url.QueryEscape(want.Key())+"&loose=1"); !reflect.DeepEqual(f.Piles, []query.Pile{want}) || !f.Loose {
		t.Errorf("%+v", f)
	}
	for _, q := range []string{"pile=11", "pile=11.3.", "pile=-1.3.bill", "pile=11.3." + strings.Repeat("a", 401), "loose=0"} {
		v, _ := url.ParseQuery(q)
		if _, err := query.Parse(v); err == nil {
			t.Errorf("%.40q accepted", q)
		}
	}
}

func TestFiveThousandDocumentsAnswerQuickly(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	d := seed(t, 5000)
	p := authz.Principal{UserID: 1, Collections: []int64{1, 2}}
	f := parse(t, "sender=1&sender=2&tag=1&year=2023&year=2024")
	start := time.Now()
	if len(docIDs(t, d, p, f, query.SortNewest, 50, nil)) == 0 {
		t.Fatal("empty list")
	}
	for _, facet := range []query.Facet{query.FacetSender, query.FacetType, query.FacetPerson, query.FacetCollection, query.FacetTag, query.FacetYear, query.FacetStatus} {
		if len(facetRows(t, d, p, f, facet)) == 0 {
			t.Fatalf("facet %d empty", facet)
		}
	}
	if el := time.Since(start); !raceEnabled && el > 200*time.Millisecond {
		t.Fatalf("list and facets took %v", el)
	}
}

func TestTagCountsMatchResultOfSelectingTag(t *testing.T) {
	d := seed(t, 60)
	for _, q := range []string{"", "tag=1", "tag=1&tag=2", "type=1&tag=2"} {
		f := parse(t, q)
		for _, r := range facetRows(t, d, all, f, query.FacetTag) {
			sel := q + "&tag=" + fmt.Sprint(r.ID)
			want := len(docIDs(t, d, all, parse(t, sel), query.SortOldest, 1000, nil))
			if r.Count != want {
				t.Fatalf("%q: tag %d counts %d, selecting it lists %d", q, r.ID, r.Count, want)
			}
		}
	}
}

func TestParseAcceptsTheAPINameForNeedsLook(t *testing.T) {
	f, err := query.Parse(url.Values{"status": {"needs", "needs_look"}})
	if err != nil || len(f.Statuses) != 1 || f.Statuses[0] != "needs_look" {
		t.Errorf("%v %+v", err, f.Statuses)
	}
}
