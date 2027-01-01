package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

// upgradedForUnsure is a database with what the statements add, brought up from
// before a detail could be guessed.
func upgradedForUnsure(t *testing.T, add ...string) (*DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	if err := migrate(context.Background(), w, migrationsBelow(t, "089"), "m"); err != nil {
		t.Fatal(err)
	}
	for _, q := range add {
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return upgrade(t, path), path
}

func TestTheUpgradeMovesAskMeToTheBestGuessAndKeepsLeaveItEmpty(t *testing.T) {
	d, path := upgradedForUnsure(t, append(slices.Clone(aDocument),
		`UPDATE attributes SET ask = iif(builtin = 'type', 1, 0)`,
		`INSERT INTO attribute_changes (batch, at, via_claude, action, attribute_id, name, old, new)
			SELECT 'b', 1, 0, 'edit', id, name, '{"name":"Kind","ask":false}', '{"name":"Type","ask":true}' FROM attributes WHERE builtin = 'type'`,
		`INSERT INTO attribute_changes (batch, at, via_claude, action, attribute_id, name, old, new)
			SELECT 'c', 2, 0, 'edit', id, name, '{"on":true}', '{"on":false}' FROM attributes WHERE builtin = 'tag'`)...)

	got := one[string](t, d, `SELECT group_concat(builtin || '=' || unsure, ',' ORDER BY builtin) FROM attributes WHERE builtin IN ('tag', 'type')`)
	if got != "tag=leave,type=guess" {
		t.Errorf("settings are %s", got)
	}
	got = one[string](t, d, `SELECT group_concat(old || new, ' ' ORDER BY batch) FROM attribute_changes`)
	if want := `{"name":"Kind","unsure":"leave"}{"name":"Type","unsure":"guess"} {"on":true}{"on":false}`; got != want {
		t.Errorf("the record holds %s", got)
	}

	// Somebody's choice to be asked again outlives a restart.
	if _, err := d.W.Exec(`UPDATE attributes SET unsure = 'ask' WHERE builtin = 'type'`); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d = upgrade(t, path)
	if got := one[string](t, d, `SELECT unsure FROM attributes WHERE builtin = 'type'`); got != "ask" {
		t.Errorf("after a restart the choice is %s", got)
	}
}

func TestANewDatabaseGuessesEverything(t *testing.T) {
	d, _ := upgradedForUnsure(t)
	if got := one[string](t, d, `SELECT group_concat(DISTINCT unsure) FROM attributes`); got != "guess" {
		t.Errorf("a new database holds %s", got)
	}
}
