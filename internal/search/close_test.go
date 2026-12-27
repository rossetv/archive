package search_test

import (
	"database/sql"
	"math"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

const model = "text-embedding-3-small"

// at is a vector whose closeness to asked is c.
func at(c float64) []float32 {
	return []float32{float32(c), float32(math.Sqrt(1 - c*c)), 0, 0}
}

var asked = at(1)

type said struct {
	text  string
	close float64
}

type paper struct {
	id, coll, sender int64
	title            string
	close            []float64 // of its chunks, which start on pages 1, 2, ...
	says             []said    // its passages, on pages 1, 2, ...
}

func shelve(t *testing.T, tx *sql.Tx, p paper) {
	t.Helper()
	addDoc(t, tx, p.id, p.coll, 2, false, p.title)
	if p.sender != 0 {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO senders (id, name) VALUES (?, 'Sender ' || ?)`, p.sender, p.sender); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`UPDATE documents SET sender_id = ? WHERE id = ?`, p.sender, p.id); err != nil {
			t.Fatal(err)
		}
	}
	var chunks []search.Chunk
	var vecs [][]float32
	for i, c := range p.close {
		chunks = append(chunks, search.Chunk{Index: i, Page: i + 1})
		vecs = append(vecs, at(c))
	}
	if err := search.StoreEmbeddings(ctx, tx, p.id, model, chunks, vecs); err != nil {
		t.Fatal(err)
	}
	var passages []search.Passage
	var each [][]float32
	for i, s := range p.says {
		found, err := search.Passages(pagesOf(s.text))
		if err != nil || len(found) != 1 {
			t.Fatalf("%q: %+v, %v", s.text, found, err)
		}
		found[0].Page = i + 1
		passages = append(passages, found[0])
		each = append(each, at(s.close))
	}
	if err := search.StorePassages(ctx, tx, p.id, model, passages, each); err != nil {
		t.Fatal(err)
	}
}

func closeTo(t *testing.T, d search.DBTX, f query.Filter, k int) []search.Near {
	t.Helper()
	got, err := search.Close(ctx, d, alex, f, model, asked, k)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func found(near []search.Near) []int64 {
	var out []int64
	for _, n := range near {
		out = append(out, n.DocID)
	}
	return out
}

func TestCloseGivesTheNearestFirstAndNothingFar(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		shelve(t, tx, paper{id: 1, coll: 1, title: "Appliance warranty", close: []float64{0.40}})
		shelve(t, tx, paper{id: 2, coll: 1, title: "Home insurance", close: []float64{0.10, 0.52}})
		shelve(t, tx, paper{id: 3, coll: 1, title: "Payslip", close: []float64{0.25}})
	})
	got := closeTo(t, d.R, query.Filter{}, 10)
	if !slices.Equal(found(got), []int64{2, 1}) || got[0].Page != 2 || got[0].Quote != "" {
		t.Errorf("got %+v, want the insurance at page 2, then the warranty", got)
	}
	if got := closeTo(t, d.R, query.Filter{}, 1); !slices.Equal(found(got), []int64{2}) {
		t.Errorf("one asked for: %v", found(got))
	}
	if got, err := search.Close(ctx, d.R, alex, query.Filter{}, "another-model", asked, 10); err != nil || got != nil {
		t.Errorf("a model with no floor found %v, %v", got, err)
	}
}

func TestCloseKeepsToTheFiltersAndLeavesOutWhatTheWordsFound(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		shelve(t, tx, paper{id: 1, coll: 1, sender: 1, title: "Boiler service", close: []float64{0.6}})
		shelve(t, tx, paper{id: 2, coll: 1, sender: 2, title: "Home insurance", close: []float64{0.5}})
		shelve(t, tx, paper{id: 3, coll: 1, sender: 2, title: "Heating cover", close: []float64{0.45}})
	})
	if got := closeTo(t, d.R, query.Filter{Senders: []int64{2}}, 10); !slices.Equal(found(got), []int64{2, 3}) {
		t.Errorf("sender filter: %v", found(got))
	}
	if got := closeTo(t, d.R, query.Filter{Q: "boiler"}, 10); !slices.Equal(found(got), []int64{2, 3}) {
		t.Errorf("found by words too: %v", found(got))
	}
}

const shared = "We are glad to have you with us this year."

func TestCloseNeverFindsOrCountsADocumentNotToBeSeen(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		shelve(t, tx, paper{id: 1, coll: 1, sender: 1, title: "Policy", close: []float64{0.5}, says: []said{{shared, 0.6}}})
		shelve(t, tx, paper{id: 2, coll: 1, sender: 2, title: "Bill", close: []float64{0.4}, says: []said{{shared, 0.6}}})
		// Collection 2 is not Alex's.
		shelve(t, tx, paper{id: 3, coll: 2, sender: 3, title: "Secret", close: []float64{0.9}, says: []said{{shared, 0.9}}})
	})
	got := closeTo(t, d.R, query.Filter{}, 10)
	if !slices.Equal(found(got), []int64{1, 2}) || got[0].Quote == "" || got[1].Quote == "" {
		t.Errorf("got %+v: two senders in sight make no stock line", got)
	}
	if got := closeTo(t, d.R, query.Filter{Collections: []int64{2}}, 10); len(got) != 0 {
		t.Errorf("another's collection asked for: %v", found(got))
	}
}

func TestALineOfThreeSendersIsNotQuotedEvenWhereAFilterShowsOne(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		for id := int64(1); id <= 3; id++ {
			shelve(t, tx, paper{id: id, coll: 1, sender: id, title: "Policy", close: []float64{0.5},
				says: []said{{shared, 0.8}}})
		}
	})
	got := closeTo(t, d.R, query.Filter{Senders: []int64{1}}, 10)
	if len(got) != 1 || got[0].Quote != "" {
		t.Errorf("got %+v, want one with no quote", got)
	}
}

func TestTheQuoteIsTheClosestSentenceWorthQuoting(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		shelve(t, tx, paper{id: 1, coll: 1, sender: 1, title: "Appliance warranty", close: []float64{0.6, 0.2},
			says: []said{
				{"Appliance warranty Sender 1", 0.9},
				{"Repairs of the dishwasher are free for two years.", 0.5},
				{"Parts are sent within a week of asking.", 0.4},
			}})
		shelve(t, tx, paper{id: 2, coll: 1, title: "Far words", close: []float64{0.2, 0.5},
			says: []said{{"Nothing here comes near enough to quote.", 0.34}}})
	})
	got := closeTo(t, d.R, query.Filter{}, 10)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Quote != "Repairs of the dishwasher are free for two years" || got[0].Page != 2 {
		t.Errorf("quote %q on page %d: the heading only says what the title does", got[0].Quote, got[0].Page)
	}
	if got[1].Quote != "" || got[1].Page != 2 {
		t.Errorf("quote %q on page %d, want none and the best chunk's page", got[1].Quote, got[1].Page)
	}
}

func TestSimilarStillFindsVectorsOfTheOldKind(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		shelve(t, tx, paper{id: 1, coll: 1, title: "Old", close: []float64{0.5}})
		if _, err := tx.Exec(`UPDATE embeddings SET prep = 1`); err != nil {
			t.Fatal(err)
		}
	})
	got, err := search.Similar(ctx, d.R, alex, query.Filter{}, model, asked, 10)
	if err != nil || len(got) != 1 || got[0].DocID != 1 {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestARemovedDocumentLosesItsPassages(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		shelve(t, tx, paper{id: 1, coll: 1, title: "Policy", close: []float64{0.5}, says: []said{{shared, 0.6}}})
		if err := search.Remove(ctx, tx, 1); err != nil {
			t.Fatal(err)
		}
	})
	var n int
	if err := d.R.QueryRow(`SELECT COUNT(*) FROM passages`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d passages left, %v", n, err)
	}
}
