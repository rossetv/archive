package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestTheInstructionAboutDatesGoesAtTheBottomWhileThereIsRoom(t *testing.T) {
	ctx := context.Background()
	for _, n := range []int{39, 40} {
		w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
		if err != nil {
			t.Fatal(err)
		}
		w.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = w.Close() })
		if err := migrate(ctx, w, migrationsBelow(t, "078"), "m"); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Exec(`DELETE FROM classification_rules;
			WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ` + strconv.Itoa(n) + `)
			INSERT INTO classification_rules (position, text) SELECT i - 8, 'Rule ' || i FROM n`); err != nil {
			t.Fatal(err)
		}
		if err := migrate(ctx, w, migrationsBelow(t, "079"), "m"); err != nil {
			t.Fatal(err)
		}
		var count int
		var last string
		if err := w.QueryRow(`SELECT (SELECT count(*) FROM classification_rules),
			(SELECT text FROM classification_rules ORDER BY position DESC, id DESC LIMIT 1)`).Scan(&count, &last); err != nil {
			t.Fatal(err)
		}
		if count != 40 {
			t.Errorf("from %d: %d rules", n, count)
		}
		if added := strings.HasPrefix(last, "Dates in text: "); added != (n == 39) {
			t.Errorf("from %d: the last rule is %q", n, last)
		}
	}
}
