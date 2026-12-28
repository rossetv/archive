package store

import (
	"database/sql"
	"testing"
)

func TestHistoryNamesSeveralTagsOnce(t *testing.T) {
	v := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	for _, c := range []struct{ old, now, want string }{
		{`[]`, `["a","b","c"]`, "Added tags a, b and c"},
		{`["x","y"]`, `["a"]`, "Added tag a, removed tags x and y"},
	} {
		if got := describe("edit", "tags", v(c.old), v(c.now)); got != c.want {
			t.Errorf("describe(%s, %s) = %q, want %q", c.old, c.now, got, c.want)
		}
	}
}

func TestHistoryLinesShareOneStyle(t *testing.T) {
	v := func(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
	for _, c := range []struct{ field, old, now, want string }{
		{"title", `"Gas"`, `"Water"`, "Changed title from Gas to Water"},
		{"sender", "", `{"id":1,"name":"Acme"}`, "Set sender to Acme"},
		{"date", `"2026-11-09"`, "", "Cleared date (was 9 Nov 2026)"},
		{"date", `"2026-11-09"`, `"2026-09-01"`, "Changed date from 9 Nov 2026 to 1 Sep 2026"},
		{"date", "", `"2026-09-01"`, "Set date to 1 Sep 2026"},
		{"title", `"2026-11-09"`, "", "Cleared title (was 2026-11-09)"},
	} {
		if got := describe("edit", c.field, v(c.old), v(c.now)); got != c.want {
			t.Errorf("describe(%s, %s, %s) = %q, want %q", c.field, c.old, c.now, got, c.want)
		}
	}
}
