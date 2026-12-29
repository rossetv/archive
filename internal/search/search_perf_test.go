//go:build perf

package search_test

import (
	"database/sql"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestPerfOn5kDocuments(t *testing.T) {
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
