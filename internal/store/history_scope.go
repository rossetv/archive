package store

import (
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// hideCollections rewords a history entry that names a collection p may not
// see.
func hideCollections(p authz.Principal, field string, oldV, newV sql.NullString, e *api.HistoryEntry) {
	if field != "collection" || p.AllCollections {
		return
	}
	hide := func(v sql.NullString) sql.NullString {
		var r nameRef
		if !v.Valid || (json.Unmarshal([]byte(v.String), &r) == nil && slices.Contains(p.Collections, r.ID)) {
			return v
		}
		return sql.NullString{String: `{"name":"another collection"}`, Valid: true}
	}
	oldV, newV = hide(oldV), hide(newV)
	e.What = describe(e.Kind, field, oldV, newV)
}
