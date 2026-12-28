package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPeopleRuleIsRewordedOnlyWhereNobodyHasUsedTheInstallation(t *testing.T) {
	ctx := context.Background()
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, e := range entries {
		if e.Name() < "069" {
			body, err := migrationFiles.ReadFile("migrations/" + e.Name())
			if err != nil {
				t.Fatal(err)
			}
			before["m/"+e.Name()] = &fstest.MapFile{Data: body}
		}
	}
	for name, c := range map[string]struct {
		setup    string
		reworded bool
	}{
		"a new install":            {``, true},
		"a household that began":   {`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`, false},
		"a rule worded by someone": {`UPDATE classification_rules SET text = text || ' Always.' WHERE text LIKE 'People:%'`, false},
	} {
		t.Run(name, func(t *testing.T) {
			w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
			if err != nil {
				t.Fatal(err)
			}
			w.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = w.Close() })
			if err := migrate(ctx, w, before, "m"); err != nil {
				t.Fatal(err)
			}
			if c.setup != "" {
				if _, err := w.Exec(c.setup); err != nil {
					t.Fatal(err)
				}
			}
			const people = `SELECT text FROM classification_rules WHERE text LIKE 'People:%'`
			var was, is string
			if err := w.QueryRow(people).Scan(&was); err != nil {
				t.Fatal(err)
			}
			if err := migrate(ctx, w, migrationsBelow(t, "070"), "m"); err != nil {
				t.Fatal(err)
			}
			if err := w.QueryRow(people).Scan(&is); err != nil {
				t.Fatal(err)
			}
			if (is != was) != c.reworded || c.reworded && !strings.Contains(is, "several") {
				t.Errorf("was %q, is %q", was, is)
			}
		})
	}
}
