package pipeline

// Writing what was read for the attributes that keep their values in the tables
// of added ones.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/taxonomy"
)

// isFive reports whether the attribute is one of those with a place of its own
// on a document.
func isFive(a attributes.Attribute) bool {
	switch a.Builtin {
	case "sender", "type", "person", "tag", "note":
		return true
	}
	return false
}

// hasAdded reports whether the form asks for anything beside the five.
func hasAdded(set attributes.Set) bool {
	return slices.ContainsFunc(set, func(a attributes.Attribute) bool { return a.On() && !isFive(a) && !a.ByArchive() })
}

func jsonText(v any) string {
	b, _ := json.Marshal(v) // strings and numbers into memory: cannot fail
	return string(b)
}

// setValue writes what was read for an added attribute of any kind but an ID.
func (a *applier) setValue(x attributes.Attribute, v classify.Value) error {
	switch x.Kind {
	case attributes.One:
		return a.setNames(x, v.Names[:1])
	case attributes.Several:
		return a.setNames(x, v.Names)
	}
	var text sql.NullString
	var amount sql.NullInt64
	var currency string
	err := a.tx.QueryRowContext(a.ctx, `SELECT text, amount, currency FROM document_details WHERE document_id = ? AND attribute_id = ?`,
		a.id, x.ID).Scan(&text, &amount, &currency)
	had := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var old, next any
	var newText, newAmount any
	code := ""
	if x.Kind == attributes.Amount {
		type money struct {
			Amount   int64  `json:"amount"`
			Currency string `json:"currency"`
		}
		if had {
			old = jsonText(money{amount.Int64, currency})
		}
		next, newAmount, code = jsonText(money{v.Amount, v.Currency}), v.Amount, v.Currency
	} else {
		if had {
			old = jsonText(text.String)
		}
		next, newText = jsonText(v.Text), v.Text
	}
	if old == next {
		return nil
	}
	if _, err := a.tx.ExecContext(a.ctx, `INSERT OR REPLACE INTO document_details (document_id, attribute_id, text, amount, currency) VALUES (?, ?, ?, ?, ?)`,
		a.id, x.ID, newText, newAmount, code); err != nil {
		return err
	}
	return a.log(x.Key, old, next)
}

// setNames replaces the document's values of an added list. Names the taxonomy
// refuses are skipped, and when it refuses all of them the document keeps what
// it has.
func (a *applier) setNames(x attributes.Attribute, names []string) error {
	src := x.Source()
	list := func() ([]ref, error) {
		//nolint:gosec // the source is built from the attribute's number, and the collation is a constant
		rows, err := a.tx.QueryContext(a.ctx, "SELECT v.id, v.name FROM "+src.Links+" j JOIN "+src.Values+
			" v ON v.id = j.value_id WHERE j.document_id = ? ORDER BY v.name COLLATE "+db.Natural+", v.id", a.id)
		return refs(rows, err)
	}
	old, err := list()
	if err != nil {
		return err
	}
	var next []int64
	for _, n := range names {
		id, err := taxonomy.Upsert(a.ctx, a.tx, x.Key, n)
		if errors.Is(err, taxonomy.ErrBadName) {
			continue
		}
		if err != nil {
			return err
		}
		if !slices.Contains(next, id) {
			next = append(next, id)
		}
	}
	if len(next) == 0 || len(next) == len(old) && !slices.ContainsFunc(old, func(o ref) bool { return !slices.Contains(next, o.ID) }) {
		return nil
	}
	if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM document_values WHERE document_id = ? AND attribute_id = ?`, a.id, x.ID); err != nil {
		return err
	}
	for _, id := range next {
		if _, err := a.tx.ExecContext(a.ctx, `INSERT INTO document_values (document_id, attribute_id, value_id, one) VALUES (?, ?, ?, ?)`,
			a.id, x.ID, id, x.Kind == attributes.One); err != nil {
			return err
		}
	}
	now, err := list()
	if err != nil {
		return err
	}
	var oldJ any
	if x.Kind == attributes.Several {
		oldJ = jsonText(old)
		return a.log(x.Key, oldJ, jsonText(now))
	}
	if len(old) > 0 {
		oldJ = jsonText(old[0])
	}
	return a.log(x.Key, oldJ, jsonText(now[0]))
}
