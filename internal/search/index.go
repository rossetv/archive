// Package search keeps the keyword index (FTS5) and the meaning index
// (quantised embeddings) and answers searches over them. Every read joins the
// caller's scope first, so nothing outside it is ranked, returned or counted.
package search

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// pageStride makes the FTS rowid document_id*pageStride+page; page 0 holds
// the title, sender, tags and notes, pages 1 and up hold the text.
const pageStride = 100000

// DBTX is what reads need; both *sql.DB and *sql.Tx satisfy it.
type DBTX interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// PageText is the text of one page; Page is 1-based.
type PageText struct {
	Page int
	Text string
}

// IndexMeta writes (or replaces) the page-0 row of a document.
func IndexMeta(ctx context.Context, tx *sql.Tx, docID int64, title, sender string, tags []string, notes string) error {
	rid := docID * pageStride
	if _, err := tx.ExecContext(ctx, `DELETE FROM fts WHERE rowid = ?`, rid); err != nil {
		return fmt.Errorf("search: clear meta: %w", err)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO fts (rowid, title, sender, tags, notes, text) VALUES (?,?,?,?,?,'')`,
		rid, title, sender, strings.Join(tags, " "), notes)
	if err != nil {
		return fmt.Errorf("search: write meta: %w", err)
	}
	return nil
}

// IndexPages replaces all text rows (pages 1 and up) of a document.
func IndexPages(ctx context.Context, tx *sql.Tx, docID int64, pages []PageText) error {
	base := docID * pageStride
	if _, err := tx.ExecContext(ctx, `DELETE FROM fts WHERE rowid BETWEEN ? AND ?`, base+1, base+pageStride-1); err != nil {
		return fmt.Errorf("search: clear pages: %w", err)
	}
	for _, p := range pages {
		if p.Page < 1 || p.Page >= pageStride {
			return fmt.Errorf("search: page %d out of range", p.Page)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO fts (rowid, title, sender, tags, notes, text) VALUES (?,'','','','',?)`,
			base+int64(p.Page), p.Text); err != nil {
			return fmt.Errorf("search: write page: %w", err)
		}
	}
	return nil
}

// Remove deletes every FTS row and every embedding of a document.
func Remove(ctx context.Context, tx *sql.Tx, docID int64) error {
	base := docID * pageStride
	if _, err := tx.ExecContext(ctx, `DELETE FROM fts WHERE rowid BETWEEN ? AND ?`, base, base+pageStride-1); err != nil {
		return fmt.Errorf("search: remove: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM embeddings WHERE document_id = ?`, docID); err != nil {
		return fmt.Errorf("search: remove embeddings: %w", err)
	}
	return nil
}
