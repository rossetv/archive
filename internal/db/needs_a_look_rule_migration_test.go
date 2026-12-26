package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestNeedsALookIsRewordedOnlyWhereItStandsAsShipped(t *testing.T) {
	ctx := context.Background()
	const rules = `SELECT COALESCE(group_concat(id || '|' || position || '|' || text, char(10)), '') FROM (SELECT * FROM classification_rules ORDER BY id)`
	const reworded = "set the confidence to low and say in one sentence what is unclear. If you are unsure about another detail only, name it in doubts"
	for name, c := range map[string]struct {
		setup    string
		reworded bool
	}{
		"as shipped": {`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`, true},
		"edited":     {`UPDATE classification_rules SET text = text || ' Always.' WHERE text LIKE 'Needs a look:%'`, false},
		"deleted":    {`DELETE FROM classification_rules WHERE text LIKE 'Needs a look:%'`, false},
	} {
		t.Run(name, func(t *testing.T) {
			w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
			if err != nil {
				t.Fatal(err)
			}
			w.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = w.Close() })
			if err := migrate(ctx, w, migrationsBelow(t, "072"), "m"); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Exec(c.setup); err != nil {
				t.Fatal(err)
			}
			var was, is string
			if err := w.QueryRow(rules).Scan(&was); err != nil {
				t.Fatal(err)
			}
			if err := migrate(ctx, w, migrationsBelow(t, "073"), "m"); err != nil {
				t.Fatal(err)
			}
			if err := w.QueryRow(rules).Scan(&is); err != nil {
				t.Fatal(err)
			}
			if !c.reworded {
				if is != was {
					t.Errorf("was %q, is %q", was, is)
				}
				return
			}
			before, after := strings.Split(was, "\n"), strings.Split(is, "\n")
			if len(before) != len(after) {
				t.Fatalf("was %q, is %q", was, is)
			}
			changed := 0
			for i := range before {
				if before[i] == after[i] {
					continue
				}
				changed++
				place, _, _ := strings.Cut(before[i], "Needs a look:")
				if !strings.HasPrefix(after[i], place+"Needs a look:") || !strings.Contains(after[i], reworded) {
					t.Errorf("was %q, is %q", before[i], after[i])
				}
			}
			if changed != 1 {
				t.Errorf("%d rules changed", changed)
			}
		})
	}
}
