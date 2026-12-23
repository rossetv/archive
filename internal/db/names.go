package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/rossetv/archive/internal/cleantext"
)

// SameName reports whether two names differ only in their capitals, or in how
// their accents are encoded.
func SameName(a, b string) bool { return strings.EqualFold(norm.NFC.String(a), norm.NFC.String(b)) }

// Keyboards and scanned pages write the same apostrophe in several ways.
var apostrophes = strings.NewReplacer("\u2019", "'", "\u2018", "'", "\u02bc", "'", "\u201b", "'", "\uff07", "'")

// Straight returns s with every kind of apostrophe written as the plain one, and
// without the joiners that may or may not end a word.
func Straight(s string) string { return apostrophes.Replace(cleantext.WithoutEndJoiners(s)) }

func alike(a, b string) bool { return SameName(Straight(a), Straight(b)) }

// Clash reports whether renaming old to name runs into other. A value changing
// only how it is written does not run into one that Straight takes for the same.
func Clash(other, old, name string) bool {
	return SameName(other, name) || alike(other, name) && !alike(old, name)
}

// Queryer is what Named reads through; *sql.DB and *sql.Tx satisfy it.
type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Named is the row of table (senders, types, tags or people), other than
// except, that has this name, or sql.ErrNoRows. A match by SameName wins over one
// that only Straight takes for the same; except is the row being renamed, 0 for none.
func Named(ctx context.Context, q Queryer, table, name string, except int64) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, "SELECT id FROM "+table+" WHERE name = ? AND id <> ?", name, except).Scan(&id) //nolint:gosec // table names are the caller's own
	// SQLite ignores the case of ASCII letters only.
	if !errors.Is(err, sql.ErrNoRows) || !strings.ContainsFunc(name, func(r rune) bool { return r == '\'' || r >= utf8.RuneSelf }) {
		return id, err
	}
	rows, err := q.QueryContext(ctx, "SELECT id, name FROM "+table+" WHERE id <> ? ORDER BY id", except) //nolint:gosec // table names are the caller's own
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var near int64
	var nearName string
	for rows.Next() {
		var other string
		if err := rows.Scan(&id, &other); err != nil {
			return 0, err
		}
		if SameName(other, name) {
			return id, nil
		}
		if near == 0 && alike(other, name) {
			near, nearName = id, other
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	if near == 0 {
		return 0, sql.ErrNoRows
	}
	if except != 0 {
		var old string
		if err := q.QueryRowContext(ctx, "SELECT name FROM "+table+" WHERE id = ?", except).Scan(&old); err != nil { //nolint:gosec // table names are the caller's own
			return 0, err
		}
		if !Clash(nearName, old, name) {
			return 0, sql.ErrNoRows
		}
	}
	return near, nil
}
