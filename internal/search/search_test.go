package search_test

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

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

var ctx = context.Background()

func open(t testing.TB) *db.DB {
	t.Helper()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	tx, _ := d.W.Begin()
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1,'alex@example.com',1),(2,'sam@example.com',1)`,
		`INSERT INTO collections (id, name) VALUES (1,'Home'),(2,'Work')`,
	} {
		if _, err := tx.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return d
}

// addDoc inserts a document with a page-0 row and one text row per page.
func addDoc(t testing.TB, tx *sql.Tx, id, coll, owner int64, trashed bool, title string, pages ...string) {
	t.Helper()
	var tr any
	if trashed {
		tr = 5
	}
	if _, err := tx.Exec(`INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at, trashed_at)
		VALUES (?,?,?,?,?,'upload',1,1,?)`, id, coll, owner, title, strings.Repeat("0", 64-len(fmt.Sprint(id)))+fmt.Sprint(id), tr); err != nil {
		t.Fatal(err)
	}
	if err := search.IndexMeta(ctx, tx, id, title, "Acme Energy", []string{"bills"}, ""); err != nil {
		t.Fatal(err)
	}
	var pt []search.PageText
	for i, p := range pages {
		pt = append(pt, search.PageText{Page: i + 1, Text: p})
	}
	if err := search.IndexPages(ctx, tx, id, pt); err != nil {
		t.Fatal(err)
	}
}

func write(t testing.TB, d *db.DB, f func(tx *sql.Tx)) {
	t.Helper()
	if err := d.Write(ctx, func(tx *sql.Tx) error { f(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

func ids(hits []search.Hit) []int64 {
	var out []int64
	for _, h := range hits {
		out = append(out, h.DocID)
	}
	slices.Sort(out)
	return out
}

// Alex sees collection 1 only (plus own documents); Sam owns document 3.
var alex = authz.Principal{UserID: 1, Perms: authz.View, Collections: []int64{1}}

func TestOutOfScopeNeverAppearsInHitsOrCounts(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 2, false, "Boiler invoice", "boiler service")
		addDoc(t, tx, 2, 2, 2, false, "Boiler secret", "boiler in other collection")
		addDoc(t, tx, 3, 2, 1, false, "Boiler own", "own document in other collection")
		addDoc(t, tx, 4, 1, 2, true, "Boiler trashed", "boiler")
	})
	f := query.Filter{Q: "boiler"}
	hits, err := find(ctx, d.R, alex, f, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(hits); !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("hits = %v, want [1 3]", got)
	}
	if n, _ := search.Count(ctx, d.R, alex, f); n != 2 {
		t.Fatalf("count = %d, want 2", n)
	}
	// Facet filters agree with search.
	f.Collections = []int64{1}
	hits, _ = find(ctx, d.R, alex, f, 10, 0)
	if got := ids(hits); !slices.Equal(got, []int64{1}) {
		t.Fatalf("filtered hits = %v, want [1]", got)
	}
	// A collection Alex is not given matches nothing, his own document in it included.
	f.Collections = []int64{2}
	hits, err = find(ctx, d.R, alex, f, 10, 0)
	if err != nil || len(hits) != 0 {
		t.Fatalf("hits in a collection not given = %v, %v", ids(hits), err)
	}
	if n, err := search.Count(ctx, d.R, alex, f); err != nil || n != 0 {
		t.Fatalf("count in a collection not given = %d, %v", n, err)
	}
}

func TestHighlightRangesAreRuneOffsetsAndIgnoreDiacritics(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "scan001.pdf", "Ünïcode ✓ Le résumé d'Éloïse est prêt")
	})
	hits, err := find(ctx, d.R, alex, query.Filter{Q: "RESUME eloi"}, 10, 0)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits=%v err=%v", hits, err)
	}
	h := hits[0]
	if h.Page != 1 {
		t.Fatalf("page = %d, want 1", h.Page)
	}
	rs := []rune(h.Text)
	var got []string
	for _, r := range h.Ranges {
		got = append(got, string(rs[r[0]:r[1]]))
	}
	if !slices.Equal(got, []string{"résumé", "Éloïse"}) {
		t.Fatalf("highlighted %q in %q", got, h.Text)
	}
	text, ranges, err := search.PageRanges(ctx, d.R, 1, 1, "resume")
	if err != nil || len(ranges) != 1 || string([]rune(text)[ranges[0][0]:ranges[0][1]]) != "résumé" {
		t.Fatalf("PageRanges = %q %v %v", text, ranges, err)
	}
}

func TestTitleOutranksBodyAndTypingPrefixMatches(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Other", "the mortgage statement is here")
		addDoc(t, tx, 2, 1, 1, false, "Mortgage", "unrelated")
	})
	hits, _ := find(ctx, d.R, alex, query.Filter{Q: "mortg"}, 10, 0)
	if len(hits) != 2 || hits[0].DocID != 2 || hits[0].Page != 0 {
		t.Fatalf("hits = %+v", hits)
	}
}

func TestHostileQueriesNeverError(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) { addDoc(t, tx, 1, 1, 1, false, "Invoice", "text") })
	for _, q := range []string{`"`, `""`, `*`, `AND`, `OR NOT`, `a AND`, `(`, `)`, `title:`, `^x`, `NEAR(a b)`, `a"b`, `-x`, `'; DROP TABLE fts;--`, "\x00", "\uE000x\uE001", ` `, strings.Repeat("x ", 500), `{title}: foo`, `col:*`} {
		if _, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0); err != nil {
			t.Errorf("Search(%q): %v", q, err)
		}
		if _, err := search.Count(ctx, d.R, alex, query.Filter{Q: q}); err != nil {
			t.Errorf("Count(%q): %v", q, err)
		}
		if _, _, err := search.PageRanges(ctx, d.R, 1, 1, q); err != nil {
			t.Errorf("PageRanges(%q): %v", q, err)
		}
	}
}

func TestReindexReplacesAndRemoveClears(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) { addDoc(t, tx, 1, 1, 1, false, "Doc", "alpha", "beta") })
	write(t, d, func(tx *sql.Tx) {
		if err := search.IndexPages(ctx, tx, 1, []search.PageText{{Page: 1, Text: "gamma"}}); err != nil {
			t.Fatal(err)
		}
	})
	count := func(q string) int {
		n, err := search.Count(ctx, d.R, alex, query.Filter{Q: q})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count("alpha") != 0 || count("beta") != 0 || count("gamma") != 1 || count("doc") != 1 {
		t.Fatal("reindex did not replace pages and keep page 0")
	}
	write(t, d, func(tx *sql.Tx) {
		if err := search.Remove(ctx, tx, 1); err != nil {
			t.Fatal(err)
		}
	})
	if count("gamma") != 0 || count("doc") != 0 {
		t.Fatal("remove left rows")
	}
}

func chunks(t *testing.T, pages []search.PageText) (out []search.Chunk) {
	t.Helper()
	for c, err := range search.Chunks(func(yield func(search.PageText, error) bool) {
		for _, p := range pages {
			if !yield(p, nil) {
				return
			}
		}
	}) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func TestChunksOverlapAndCarryPages(t *testing.T) {
	long := strings.Repeat("x", limits.ChunkChars+500)
	cs := chunks(t, []search.PageText{{Page: 1, Text: long}, {Page: 2, Text: "tail"}})
	if len(cs) != 2 {
		t.Fatalf("chunks = %d", len(cs))
	}
	if len([]rune(cs[0].Text)) != limits.ChunkChars || cs[0].Page != 1 || cs[0].Index != 0 {
		t.Fatalf("first chunk wrong: %d runes page %d", len(cs[0].Text), cs[0].Page)
	}
	if !strings.HasSuffix(cs[1].Text, "tail") {
		t.Fatal("second chunk lost the tail")
	}
	// The second window starts ChunkChars-ChunkOverlap in: 500+256 x's then the tail.
	if want := limits.ChunkChars + 500 - (limits.ChunkChars - limits.ChunkOverlap); len(cs[1].Text) != want+1+4 {
		t.Fatalf("overlap wrong: len %d", len(cs[1].Text))
	}
	if got := chunks(t, []search.PageText{{Page: 1, Text: "  \n"}}); len(got) != 0 {
		t.Fatalf("blank text gave chunks: %v", got)
	}
	late := chunks(t, []search.PageText{{Page: 3, Text: strings.Repeat("a", 1900)}, {Page: 4, Text: strings.Repeat("b", 1900)}})
	if len(late) < 2 || late[len(late)-1].Page != 4 {
		t.Fatalf("page refs: %+v", late)
	}
}

func vec(dim int, hot ...int) []float32 {
	v := make([]float32, dim)
	for _, h := range hot {
		v[h] = 1
	}
	return v
}

func TestSimilarIsScopedBestPerDocumentAndModelAware(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 2, false, "A")
		addDoc(t, tx, 2, 1, 2, false, "B")
		addDoc(t, tx, 3, 2, 2, false, "Hidden")
		addDoc(t, tx, 4, 1, 2, false, "Old model")
		store := func(id int64, model string, vs ...[]float32) {
			var cs []search.Chunk
			for i := range vs {
				cs = append(cs, search.Chunk{Index: i, Page: i + 1})
			}
			if err := search.StoreEmbeddings(ctx, tx, id, model, cs, vs); err != nil {
				t.Fatal(err)
			}
		}
		store(1, "m", vec(8, 5), vec(8, 0))
		store(2, "m", vec(8, 0, 1))
		store(3, "m", vec(8, 0))
		store(4, "other", vec(8, 0))
	})
	got, err := search.Similar(ctx, d.R, alex, query.Filter{}, "m", vec(8, 0), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].DocID != 1 || got[0].Page != 2 || got[1].DocID != 2 {
		t.Fatalf("got %+v", got)
	}
	if got, _ = search.Similar(ctx, d.R, alex, query.Filter{}, "m", vec(8, 0), 1); len(got) != 1 {
		t.Fatalf("k not applied: %+v", got)
	}
}

func TestPerformanceOn5kDocuments(t *testing.T) {
	if testing.Short() || raceOn {
		t.Skip("timings mean nothing under the race detector")
	}
	d := open(t)
	rng := rand.New(rand.NewSource(1))
	words := strings.Fields("invoice energy water boiler mortgage statement insurance policy tax return receipt warranty lease school medical bank transfer payment annual summary notice")
	text := func() string {
		w := make([]string, 120)
		for i := range w {
			w[i] = words[rng.Intn(len(words))] + fmt.Sprint(rng.Intn(50))
		}
		return strings.Join(w, " ")
	}
	const n = 5000
	write(t, d, func(tx *sql.Tx) {
		for i := int64(1); i <= n; i++ {
			addDoc(t, tx, i, 1+i%2, 1, false, fmt.Sprintf("Document %d", i), text(), text())
			cs := []search.Chunk{{Index: 0, Page: 1}, {Index: 1, Page: 1}, {Index: 2, Page: 2}}
			vs := make([][]float32, 3)
			for j := range vs {
				v := make([]float32, limits.EmbedDims)
				for k := range v {
					v[k] = rng.Float32() - 0.5
				}
				vs[j] = v
			}
			if err := search.StoreEmbeddings(ctx, tx, i, "m", cs, vs); err != nil {
				t.Fatal(err)
			}
		}
	})
	p := authz.Principal{UserID: 1, Perms: authz.View, AllCollections: true}
	var kw time.Duration
	for _, q := range []string{"invoice17", "boiler3 energy41", "invoice1 energy"} {
		// The best of three: one alone also measures what else the machine is doing.
		took := time.Hour
		for range 3 {
			start := time.Now()
			hits, err := find(ctx, d.R, p, query.Filter{Q: q}, 50, 0)
			took = min(took, time.Since(start))
			if err != nil || len(hits) == 0 {
				t.Fatalf("%q: hits=%d err=%v", q, len(hits), err)
			}
		}
		t.Logf("keyword %q: %v", q, took)
		if q != "invoice1 energy" { // matches nearly every document: logged, not bounded tightly
			kw = max(kw, took)
		}
	}
	start := time.Now()
	if _, err := search.Similar(ctx, d.R, p, query.Filter{}, "m", vec(limits.EmbedDims, 1, 2), 20); err != nil {
		t.Fatal(err)
	}
	mean := time.Since(start)
	t.Logf("keyword %v, meaning %v over %d docs", kw, mean, n)
	if kw > 250*time.Millisecond || mean > 5*time.Second {
		t.Fatalf("too slow: keyword %v meaning %v", kw, mean)
	}
}

func TestANameTypedOverAnAccountIsFoundByButIsNoPage(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Clinic letter", "nothing here")
		if err := search.IndexDetails(ctx, tx, 1, search.Meta{Title: "Clinic letter", Typed: []string{"Private clinic"}}); err != nil {
			t.Fatal(err)
		}
		// The pages are read again after the details are written.
		if err := search.IndexPages(ctx, tx, 1, []search.PageText{{Page: 1, Text: "nothing here"}}); err != nil {
			t.Fatal(err)
		}
	})
	everything := authz.Principal{UserID: 1, Perms: authz.View, AllCollections: true}
	if n, err := search.Count(ctx, d.R, everything, query.Filter{Q: "private"}); err != nil || n != 1 {
		t.Errorf("found by the typed name %d times, %v", n, err)
	}
	hits, err := find(ctx, d.R, everything, query.Filter{Q: "clinic"}, 10, 0)
	if err != nil || len(hits) != 1 || hits[0].Page != 0 || hits[0].Text != "" {
		t.Errorf("hits = %+v, %v, want no line: the word is only in the title", hits, err)
	}
	if pages, err := search.MatchingPages(ctx, d.R, 1, "private"); err != nil || len(pages) != 0 {
		t.Errorf("pages = %v, %v", pages, err)
	}
}
