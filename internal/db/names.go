package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// SameName reports whether two names differ only in their capitals, or in how
// their accents are encoded.
func SameName(a, b string) bool { return strings.EqualFold(norm.NFC.String(a), norm.NFC.String(b)) }

// Queryer is what Named reads through; *sql.DB and *sql.Tx satisfy it.
type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Named is the row of table (senders, types, tags or people), other than
// except, that has this name by SameName, or sql.ErrNoRows.
func Named(ctx context.Context, q Queryer, table, name string, except int64) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, "SELECT id FROM "+table+" WHERE name = ? AND id <> ?", name, except).Scan(&id) //nolint:gosec // table names are the caller's own
	// SQLite ignores the case of ASCII letters only.
	if !errors.Is(err, sql.ErrNoRows) || !strings.ContainsFunc(name, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return id, err
	}
	rows, err := q.QueryContext(ctx, "SELECT id, name FROM "+table+" WHERE id <> ? ORDER BY id", except) //nolint:gosec // table names are the caller's own
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var other string
		if err := rows.Scan(&id, &other); err != nil {
			return 0, err
		}
		if SameName(other, name) {
			return id, nil
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return 0, sql.ErrNoRows
}
