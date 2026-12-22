package store

import (
	"database/sql"
	"testing"
)

func TestHistoryNamesSeveralTagsOnce(t *testing.T) {
	v := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	for _, c := range []struct{ old, now, want string }{
		{`[]`, `["a","b","c"]`, "Added tags a, b and c"},
		{`["x","y"]`, `["a"]`, "Added tag a, Removed tags x and y"},
	} {
		if got := describe("edit", "tags", v(c.old), v(c.now)); got != c.want {
			t.Errorf("describe(%s, %s) = %q, want %q", c.old, c.now, got, c.want)
		}
	}
}
