package attributes

import (
	"context"
	"database/sql"
	"errors"
)

// ByArchive reports whether Archive fills the attribute in itself, so that the AI
// is never asked for it.
func (a Attribute) ByArchive() bool { return a.Builtin == "origin" }

// OriginValue is the value of Origin that says a file was born digital, or else
// that it was scanned. One renamed keeps its id; one merged away or deleted is
// found again by the name it had, or made.
func OriginValue(ctx context.Context, tx *sql.Tx, digital bool) (int64, error) {
	which := "scanned"
	if digital {
		which = "digital"
	}
	set, err := Load(ctx, tx)
	if err != nil {
		return 0, err
	}
	a, ok := set.ByKey("origin")
	if !ok {
		return 0, errors.New("attributes: no origin")
	}
	var noted int64
	var name string
	if err := tx.QueryRowContext(ctx, `SELECT value_id, name FROM origin_values WHERE which = ?`, which).Scan(&noted, &name); err != nil {
		return 0, err
	}
	id := noted
	var now string
	err = tx.QueryRowContext(ctx, `SELECT name FROM attribute_values WHERE id = ? AND attribute_id = ?`, noted, a.ID).Scan(&now)
	if errors.Is(err, sql.ErrNoRows) {
		if id, err = Upsert(ctx, tx, a, name); err != nil {
			return 0, err
		}
		err = tx.QueryRowContext(ctx, `SELECT name FROM attribute_values WHERE id = ?`, id).Scan(&now)
	}
	// Another id under another name is where a merge leads, which is not noted:
	// undoing the merge must bring back the value merged away.
	merged := id != noted && now != name
	if err != nil || merged || id == noted && now == name {
		return id, err
	}
	// The newest name is noted, to be found by after a merge.
	_, err = tx.ExecContext(ctx, `UPDATE origin_values SET value_id = ?, name = ? WHERE which = ?`, id, now, which)
	return id, err
}
