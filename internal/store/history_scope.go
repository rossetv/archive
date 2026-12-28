package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
)

// fieldSplit is the history of a document whose ID was taken to an account of its
// own. Being a field apart, it keeps no earlier change of the account from its undo.
const fieldSplit = "split"

type splitRef struct {
	Attribute string `json:"attribute"`
}

// LogSplit writes the history entry of each document of a split of accounts.
func LogSplit(ctx context.Context, tx *sql.Tx, p authz.Principal, attribute, batch string, at int64, docs []int64) error {
	list, err := json.Marshal(docs)
	if err != nil {
		return err
	}
	var user any
	if p.UserID != 0 {
		user = p.UserID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field, new, batch)
		SELECT value, ?, ?, ?, ?, ?, ? FROM json_each(?)`, at, user, p.ViaClaude, fieldSplit, marshal(splitRef{attribute}).String, batch, string(list))
	return err
}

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
