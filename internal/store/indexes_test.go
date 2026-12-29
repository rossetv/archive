package store

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

// manyKinds is a store with ties and gaps in every order: shared, missing and
// repeated dates, titles and creation times, trash, and documents still
// waiting for the rules.
func manyKinds(t *testing.T) *Store {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	must := func(q string, a ...any) {
		if _, err := d.W.Exec(q, a...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must(`INSERT INTO users (id, email, created_at) VALUES (1,'alex@example.com',1),(2,'sam@example.com',1),(3,'robin@example.com',1)`)
	must(`INSERT INTO collections (id, name) VALUES (1,'Home'),(2,'Work'),(3,'Tax')`)
	must(`INSERT INTO senders (id, name) VALUES (1,'Acme'),(2,'Bolt')`)
	must(`INSERT INTO types (id, name) VALUES (101,'Bill'),(102,'Letter')`)
	must(`INSERT INTO people (id, name) VALUES (1,'Alex'),(2,'Sam')`)
	must(`INSERT INTO tags (id, name) VALUES (1,'red'),(2,'blue')`)
	dates := []any{nil, "2020-01-01", "2020-01-01", "2021-05-05", "2022-07-07"}
	titles := []string{"erica", "Érica", "Bill 2", "Bill 10", "Zed"}
	statuses := []string{"ready", "ready", "needs_look", "processing"}
	for i := 1; i <= 60; i++ {
		var trashed any
		if i%11 == 0 {
			trashed = 5
		}
		must(`INSERT INTO documents (id, collection_id, owner_id, title, doc_date, sender_id, type_id, status, sha256, source, created_at, updated_at, trashed_at, awaiting_rules)
			VALUES (?,?,?,?,?,?,?,?,?,'upload',?,1,?,?)`,
			i, 1+i%3, 1+i%2, titles[i%len(titles)], dates[i%len(dates)], 1+i%2, 101+i%7%2, statuses[i%len(statuses)],
			strings.Repeat("0", 64), 1000+i/4, trashed, i%13/12)
		must(`INSERT INTO document_tags VALUES (?,?)`, i, 1+i%9%2)
		must(`INSERT INTO document_people VALUES (?,?)`, i, 1+i%5%2)
		if i%3 == 0 {
			must(`INSERT OR IGNORE INTO document_people VALUES (?1,1),(?1,2)`, i)
		}
		if i%4 != 0 {
			must(`INSERT INTO fts (rowid, text) VALUES (?, ?)`, i*100000+1, []string{"gamma note", "gamma delta"}[i%5/4])
		}
	}
	return New(d)
}

var readers = []authz.Principal{
	{UserID: 1, AllCollections: true, Perms: authz.View},
	{UserID: 2, Collections: []int64{1, 2}, Perms: authz.View},
	{UserID: 3, Perms: authz.View},
}

var selections = []query.Filter{
	{},
	{Statuses: []string{"ready"}},
	{Senders: []int64{2}},
	{Types: []int64{101}, People: []int64{1}},
	{People: []int64{1, 2}},
	{Tags: []int64{1}},
	{Collections: []int64{2, 3}},
	{Years: []int{2020}, NoDate: true},
	{From: "2020-01-01", To: "2021-12-31"},
	{Q: "gamma"},
	{Q: "delta", Statuses: []string{"ready"}},
	{Q: "absent"},
	{Loose: true},
	{Loose: true, Years: []int{2020}},
	{Loose: true, Senders: []int64{2}, Collections: []int64{1}},
	{Loose: true, Statuses: []string{"ready"}, Tags: []int64{1}, People: []int64{2}},
	{Loose: true, Q: "gamma", Collections: []int64{2}},
}

// unindexed is the answer read straight from the table.
func unindexed(t *testing.T, s *Store, p authz.Principal, f query.Filter, sort query.Sort) []int64 {
	t.Helper()
	var match []query.Clause
	if c, ok := search.MatchClause(p, f.Q); ok {
		match = append(match, c)
	}
	where, args := query.Where(p, f, "d", query.FacetNone, match...)
	ids, err := s.queryIDs(context.Background(), "SELECT d.id FROM documents d NOT INDEXED WHERE "+where+" ORDER BY "+query.OrderBy("d", sort), args)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// Both ways of reading a page, through a sort index and not, must give the
// same documents in the same order, page after page.
func TestEveryOrderIsTheSameWhicheverIndexAnswersIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := manyKinds(t)
	for _, p := range readers {
		for _, f := range selections {
			for _, sort := range []query.Sort{query.SortNewest, query.SortOldest, query.SortAdded, query.SortTitle} {
				name := fmt.Sprintf("user %d, %+v, %s", p.UserID, f, sort)
				want := unindexed(t, s, p, f, sort)
				where, args := query.Where(p, f, "d", query.FacetNone, searchClause(p, f)...)
				for _, total := range []int{0, fewMatches + 1} {
					var got []int64
					var cur *query.Cursor
					for range 100 {
						rows, next, err := s.sortedPage(ctx, p, where, args, sort, cur, 7, total)
						if err != nil {
							t.Fatal(name, err)
						}
						for _, r := range rows {
							got = append(got, r.ID)
						}
						if next == "" {
							break
						}
						if cur, err = query.DecodeCursor(next); err != nil {
							t.Fatal(name, err)
						}
					}
					if !slices.Equal(got, want) {
						t.Errorf("%s, total %d: got %v want %v", name, total, got, want)
					}
				}
				ids, err := s.MatchingIDs(ctx, p, f, sort)
				if err != nil || !slices.Equal(ids.IDs, want) || ids.Total != len(want) {
					t.Errorf("%s, ids: got %v of %d (%v) want %v", name, ids.IDs, ids.Total, err, want)
				}
			}
		}
	}
}

func TestEveryCountIsWhatChoosingTheValueShows(t *testing.T) {
	t.Parallel()
	s := manyKinds(t)
	for _, p := range readers {
		for _, f := range selections {
			got, err := s.Facets(context.Background(), p, f)
			if err != nil {
				t.Fatal(err)
			}
			count := func(g query.Filter) int { return len(unindexed(t, s, p, g, query.SortNewest)) }
			check := func(facet string, values []api.FacetValue, all []string, choose func(string) (query.Filter, bool)) {
				shown := map[string]int{}
				for _, v := range values {
					shown[v.Value] = v.Count
				}
				for _, value := range all {
					g, seen := choose(value)
					want := 0
					if seen {
						want = count(g)
					}
					if shown[value] != want {
						t.Errorf("user %d, %+v: %s %s counts %d, want %d", p.UserID, f, facet, value, shown[value], want)
					}
				}
			}
			byID := func(set func(*query.Filter, []int64)) func(string) (query.Filter, bool) {
				return func(v string) (query.Filter, bool) {
					id, _ := strconv.ParseInt(v, 10, 64)
					g := f
					set(&g, []int64{id})
					return g, true
				}
			}
			check("sender", got.Sender, []string{"1", "2"}, byID(func(g *query.Filter, v []int64) { g.Senders = v }))
			check("type", got.Type, []string{"101", "102"}, byID(func(g *query.Filter, v []int64) { g.Types = v }))
			check("person", got.Person, []string{"1", "2"}, byID(func(g *query.Filter, v []int64) { g.People = v }))
			check("tag", got.Tag, []string{"1", "2"}, byID(func(g *query.Filter, v []int64) { g.Tags = append(slices.Clone(f.Tags), v...) }))
			check("collection", got.Collection, []string{"1", "2", "3"}, func(v string) (query.Filter, bool) {
				id, _ := strconv.ParseInt(v, 10, 64)
				g := f
				g.Collections = []int64{id}
				return g, query.SeesCollection(p, id)
			})
			check("status", got.Status, []string{"ready", "needs", "processing"}, func(v string) (query.Filter, bool) {
				g := f
				g.Statuses = dbStatuses([]string{v})
				return g, true
			})
			check("year", got.Year, []string{"2020", "2021", "2022"}, func(v string) (query.Filter, bool) {
				y, _ := strconv.Atoi(v)
				g := f
				g.Years, g.NoDate = []int{y}, false
				return g, true
			})
			if got.Total != count(f) {
				t.Errorf("user %d, %+v: total %d, want %d", p.UserID, f, got.Total, count(f))
			}
			undated := f
			undated.Years, undated.NoDate = nil, true
			if want := count(undated); got.NoDate != want {
				t.Errorf("user %d, %+v: no date counts %d, want %d", p.UserID, f, got.NoDate, want)
			}
		}
	}
}

// Which way a search is counted depends on how much it matches and on how many
// words it has; every way must count the same.
func TestCountsOfASearchAreTheSameHoweverMuchItMatches(t *testing.T) {
	t.Parallel()
	s := manyKinds(t)
	ctx := context.Background()
	// Past fewMatches: documents 100 and up, two in three of them "gamma".
	if _, err := s.db.W.Exec(`WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i+1 FROM n WHERE i < 9100)
		INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, status, created_at, updated_at, trashed_at)
		SELECT i, 1+i%3, 1+i%2, 't', ?, 'upload', 'ready', 1, 1, iif(i%11 = 0, 5, NULL) FROM n`, strings.Repeat("0", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.W.Exec(`INSERT INTO fts (rowid, text) SELECT id*100000+1, iif(id%3 = 0, 'delta note', 'gamma note') FROM documents WHERE id >= 100`); err != nil {
		t.Fatal(err)
	}
	for _, p := range readers {
		for _, q := range []string{"gamma", "gamma note", "delta note", "note", "absent note"} {
			f := query.Filter{Q: q}
			got, err := s.Facets(ctx, p, f)
			if err != nil {
				t.Fatal(err)
			}
			want := unindexed(t, s, p, f, query.SortNewest)
			shown := 0
			for _, v := range got.Collection {
				shown += v.Count
			}
			seen := 0
			for _, id := range want {
				var c int64
				if err := s.db.R.QueryRow("SELECT collection_id FROM documents WHERE id = ?", id).Scan(&c); err != nil {
					t.Fatal(err)
				}
				if query.SeesCollection(p, c) {
					seen++
				}
			}
			if got.Total != len(want) || shown != seen {
				t.Errorf("user %d, %q: total %d and %d by collection, want %d and %d", p.UserID, q, got.Total, shown, len(want), seen)
			}
		}
	}
}

func TestListsAndCountsAreAnsweredByTheirIndexes(t *testing.T) {
	t.Parallel()
	s := manyKinds(t)
	plan := func(q string, args ...any) string {
		rows, err := s.db.R.Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var a, b, c int
			var line string
			if err := rows.Scan(&a, &b, &c, &line); err != nil {
				t.Fatal(err)
			}
			out = append(out, line)
		}
		return strings.Join(out, " | ")
	}
	for _, p := range readers[:2] {
		where, args := query.Where(p, query.Filter{}, "d", query.FacetNone)
		for sort, index := range map[query.Sort]string{
			query.SortNewest: "documents_newest", query.SortOldest: "documents_oldest", query.SortAdded: "documents_added",
		} {
			got := plan(idsInOrder(where, "", sort, fewMatches+1), args...)
			if !strings.Contains(got, index) || strings.Contains(got, "B-TREE") {
				t.Errorf("user %d, %s: %s", p.UserID, sort, got)
			}
		}
		for _, facet := range []query.Facet{query.FacetSender, query.FacetType, query.FacetCollection, query.FacetStatus, query.FacetYear} {
			q, a, err := query.FacetSQL(p, query.Filter{}, facet)
			if err != nil {
				t.Fatal(err)
			}
			if got := plan(q, a...); !strings.Contains(got, "COVERING INDEX documents_facets") {
				t.Errorf("user %d, facet %d: %s", p.UserID, facet, got)
			}
		}
		q, a, err := query.FacetSQL(p, query.Filter{}, query.FacetPerson)
		if err != nil {
			t.Fatal(err)
		}
		if got := plan(q, a...); !strings.Contains(got, "SEARCH d USING COVERING INDEX") || !strings.Contains(got, "SEARCH dp USING PRIMARY KEY (document_id=?)") {
			t.Errorf("user %d, people: %s", p.UserID, got)
		}
		where, args = query.Where(p, query.Filter{People: []int64{1, 2}}, "d", query.FacetNone)
		if got := plan("SELECT COUNT(*) FROM documents d WHERE "+where, args...); !strings.Contains(got, "document_people_person (person_id=?)") {
			t.Errorf("user %d, chosen people: %s", p.UserID, got)
		}
		// The arrivals are asked for often and are few: they must not walk the
		// library in the order documents arrived.
		where, args = query.Where(p, query.Filter{Statuses: []string{"processing"}}, "d", query.FacetNone)
		if got := plan("SELECT d.id, d.title FROM documents d WHERE "+where+" ORDER BY d.created_at DESC, d.id DESC LIMIT 50", args...); !strings.Contains(got, "status=?") {
			t.Errorf("user %d, arrivals: %s", p.UserID, got)
		}
	}
}

func TestASearchThatMatchesEveryDocumentCountsThemAll(t *testing.T) {
	t.Parallel()
	s := manyKinds(t)
	for _, q := range []string{
		`DELETE FROM documents`,
		`DELETE FROM fts`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i <= 5000)
			INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, status, created_at, updated_at)
			SELECT i, 1, 3, 't', printf('%064d', 0), 'upload', 'ready', 1, 1 FROM n`,
		`INSERT INTO fts (rowid, text) SELECT id*100000+1, 'gamma' FROM documents`,
	} {
		if _, err := s.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range readers {
		got, err := s.Facets(context.Background(), p, query.Filter{Q: "gamma"})
		if err != nil {
			t.Fatal(err)
		}
		if got.Total != fewMatches+1 || len(got.Status) != 1 || got.Status[0].Count != fewMatches+1 {
			t.Errorf("user %d: total %d, by status %+v", p.UserID, got.Total, got.Status)
		}
	}
}
