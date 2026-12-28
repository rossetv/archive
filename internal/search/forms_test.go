package search_test

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

func TestWordsAreFoundHoweverTheyWereTyped(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter",
			"Pay 20 to IBAN GB29 NWBK 6016 1331 9268 19",
			"Conta PT50000201231234567890154",
			"Reference 8501 2345 678, policy AB-1234, meter 99887766",
			"Sainsbury's e-mail to J.P. Morgan about one statement and a bill",
			"Policy AB1234S, a 1990s town, car KX60CPS",
			"Order 4417 DE89 3704 0044 0532 0130 00")
		addDoc(t, tx, 2, 1, 1, false, "Other", "nothing of the kind")
	})
	for _, q := range []string{
		"GB29NWBK60161331926819", "gb29 nwbk 6016 1331", "PT50 0002 0123 1234 5678 9015 4",
		"85012345678", "8501 2345 678", "AB1234", "ab 1234", "AB-1234", "887766",
		"sainsburys", "Sainsbury's", "email", "e-mail", "JP Morgan", "j.p.",
		"statements", "meters", "state morg",
		"AB1234S policy", "1990s town", "KX60CPS car", "DE89370400440532013000",
	} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if got := ids(hits); !slices.Equal(got, []int64{1}) {
			t.Errorf("%q finds %v, want [1]", q, got)
		}
	}
}

func TestOtherSpellingsAreNeverShown(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		if _, err := tx.Exec(`INSERT INTO documents (id, collection_id, owner_id, title, sha256, source, created_at, updated_at)
			VALUES (1,1,1,'Letter',printf('%064d',1),'upload',1,1)`); err != nil {
			t.Fatal(err)
		}
		if err := search.IndexDetails(ctx, tx, 1, search.Meta{Title: "Letter", Type: "Invoice", Date: "2025-06-15"}); err != nil {
			t.Fatal(err)
		}
		if err := search.IndexPages(ctx, tx, 1, []search.PageText{{Page: 1, Text: "policy AB-1234"}}); err != nil {
			t.Fatal(err)
		}
	})
	for _, q := range []string{"invoice june 2025", "ab1234"} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil || len(hits) != 1 || hits[0].DocID != 1 {
			t.Fatalf("%q: hits=%+v err=%v", q, hits, err)
		}
		if got := hits[0].Text; got != "" && got != "policy AB-1234" {
			t.Errorf("%q shows %q", q, got)
		}
	}
}

func TestMarksThatMakeNoWordAreIgnored(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "❤️ Recipe book", "the gas bill")
	})
	for _, q := range []string{"❤️ Recipe book", "bill ☎️", "gas ᦰ bill ️"} {
		hits, err := find(ctx, d.R, alex, query.Filter{Q: q}, 10, 0)
		if err != nil || len(hits) != 1 {
			t.Errorf("%q: hits=%v err=%v", q, hits, err)
		}
	}
}
