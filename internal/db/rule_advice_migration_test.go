package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestRuleAdviceHoldsOneRowPerListAndWords(t *testing.T) {
	d := open(t)
	const add = `INSERT INTO rule_advice (list, words, verdict, at) VALUES (?, x'01', ?, 0)`
	for _, list := range []string{"filing", "collection"} {
		if _, err := d.W.Exec(add, list, "works"); err != nil {
			t.Fatalf("%s: %v", list, err)
		}
	}
	for name, row := range map[string][2]string{
		"the same words twice": {"filing", "broken"},
		"an unknown list":      {"other", "works"},
		"an unknown verdict":   {"collection", "fine"},
	} {
		if _, err := d.W.Exec(add, row[0], row[1]); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestTheUpdateDropsAdviceFromTheOldOrderAndKeepsWhatStillCounts(t *testing.T) {
	ctx := context.Background()
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = w.Close() })
	if err := migrate(ctx, w, migrationsBelow(t, "076"), "m"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO rule_advice (list, words, verdict, kept, abilities, tried, judged_in, at) VALUES
		('collection', x'01', 'broken', 1, 2, 2, NULL, 0),
		('attribute', x'02', 'works', 0, 2, 2, NULL, 0),
		('collection', x'03', '', 0, 0, 2, NULL, 0),
		('filing', x'04', 'improve', 0, 2, 2, x'aa', 0),
		('filing', x'05', 'works', 0, 2, 2, NULL, 0)`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, w, migrationFiles, "migrations"); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := w.QueryRow(`SELECT group_concat(list || ' ' || hex(words) || ' ' || kept || ' ' || abilities || ' ' || tried, ', ')
		FROM (SELECT * FROM rule_advice ORDER BY words)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	// A verdict of abilities 3 is not asked again; 2 is.
	const want = "collection 01 1 3 3, attribute 02 0 3 3, collection 03 0 0 2, filing 05 0 2 2"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
