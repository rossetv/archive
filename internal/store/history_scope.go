package store

import (
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// hideCollections rewords a history entry that names a collection p may not
// see, and withholds its Undo when that is the collection it would return to.
func hideCollections(p authz.Principal, field string, oldV, newV sql.NullString, e *api.HistoryEntry) {
	// A confirmation can be undone when it kept what the document was waiting for.
	if field == "confirmed" {
		e.CanUndo = p.Has(authz.Edit) && !e.Undone && oldV.Valid
	}
	if field != "collection" || p.AllCollections {
		return
	}
	hide := func(v sql.NullString) (sql.NullString, bool) {
		var r nameRef
		if !v.Valid || (json.Unmarshal([]byte(v.String), &r) == nil && slices.Contains(p.Collections, r.ID)) {
			return v, false
		}
		return sql.NullString{String: `{"name":"another collection"}`, Valid: true}, true
	}
	oldV, hidOld := hide(oldV)
	newV, _ = hide(newV)
	e.What = describe(e.Kind, field, oldV, newV)
	if hidOld {
		e.CanUndo = false
	}
}
