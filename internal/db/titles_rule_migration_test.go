package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestTitlesIsRewordedOnlyWhereItStandsAsShipped(t *testing.T) {
	ctx := context.Background()
	const title = `SELECT COALESCE(group_concat(position || '|' || text, char(10)), '') FROM classification_rules WHERE text LIKE 'Titles:%'`
	const added = "end with its own month and year"
	for name, c := range map[string]struct {
		setup    string
		reworded bool
	}{
		"as shipped": {`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`, true},
		"edited":     {`UPDATE classification_rules SET text = text || ' Always.' WHERE text LIKE 'Titles:%'`, false},
		"deleted":    {`DELETE FROM classification_rules WHERE text LIKE 'Titles:%'`, false},
	} {
		t.Run(name, func(t *testing.T) {
			w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
			if err != nil {
				t.Fatal(err)
			}
			w.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = w.Close() })
			if err := migrate(ctx, w, migrationsBelow(t, "084"), "m"); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Exec(c.setup); err != nil {
				t.Fatal(err)
			}
			var was, is string
			if err := w.QueryRow(title).Scan(&was); err != nil {
				t.Fatal(err)
			}
			if err := migrate(ctx, w, migrationsBelow(t, "085"), "m"); err != nil {
				t.Fatal(err)
			}
			if err := w.QueryRow(title).Scan(&is); err != nil {
				t.Fatal(err)
			}
			if got := is != was; got != c.reworded || (c.reworded && !strings.Contains(is, added)) {
				t.Errorf("was %q, is %q", was, is)
			}
		})
	}
}
