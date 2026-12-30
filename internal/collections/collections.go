// Package collections decides which collection a new document belongs to.
//
// Rules run in the order an admin set. Received-at, brought-by and sender rules
// are matched here; plain-language rules are put to the classifier as candidates.
// The first rule that matches by position wins, else the default collection.
package collections

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

// Rule kinds as stored.
const (
	ReceivedAt = "received_at"
	BroughtBy  = "brought_by"
	AI         = "ai"
	Sender     = "sender"
)

// ErrNoDefault means no collection is marked as the default.
var ErrNoDefault = errors.New("collections: no default collection")

// Rule is one collection rule. For BroughtBy, Value is a user id; for Sender,
// an address or "*@domain".
type Rule struct {
	ID           int64
	Kind         string
	Value        string
	CollectionID int64
}

// Set is the rules in order, and the default collection.
type Set struct {
	Rules   []Rule
	Default int64
}

// Doc is what the fixed rules look at.
type Doc struct {
	ReceivedAt string // address the mail came in on, empty if not mail
	BroughtBy  int64  // user who uploaded or sent it, 0 if unknown
	From       string // proven From address of the mail, empty if not mail or not proven
}

// Candidate is a plain-language rule the classifier is asked about.
type Candidate struct {
	RuleID       int64
	CollectionID int64
	Text         string
}

// Load reads the rules in order and the default collection.
func Load(ctx context.Context, d *db.DB) (Set, error) {
	return load(ctx, d.R)
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func load(ctx context.Context, q querier) (Set, error) {
	var s Set
	err := q.QueryRowContext(ctx, `SELECT id FROM collections WHERE is_default = 1 ORDER BY id LIMIT 1`).Scan(&s.Default)
	if errors.Is(err, sql.ErrNoRows) {
		return Set{}, ErrNoDefault
	}
	if err != nil {
		return Set{}, err
	}
	rows, err := q.QueryContext(ctx, `SELECT id, kind, value, collection_id FROM collection_rules ORDER BY position, id`)
	if err != nil {
		return Set{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Kind, &r.Value, &r.CollectionID); err != nil {
			return Set{}, err
		}
		s.Rules = append(s.Rules, r)
	}
	return s, rows.Err()
}

// ReleaseWaiting files the documents waiting for the plain-language rules once
// none is left, since nothing else would end their wait. Call it in the
// transaction that changes the rules.
func ReleaseWaiting(ctx context.Context, tx *sql.Tx, now time.Time) error {
	s, err := load(ctx, tx)
	if errors.Is(err, ErrNoDefault) {
		return nil // nowhere to file them, and the change to the rules must still save
	}
	if err != nil || len(s.Candidates(Doc{})) > 0 {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, received_at_address, COALESCE(owner_id, 0), verified_from FROM documents WHERE awaiting_rules = 1`)
	if err != nil {
		return err
	}
	to := map[int64]int64{}
	for rows.Next() {
		var id int64
		var d Doc
		if err := rows.Scan(&id, &d.ReceivedAt, &d.BroughtBy, &d.From); err != nil {
			_ = rows.Close()
			return err
		}
		to[id] = s.Resolve(d, nil)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	asking := "status = 'needs_look' AND step = 'collection' AND NOT " + query.Held("documents")
	for id, collection := range to {
		// Filing it answers a document that was only asking for a collection.
		//nolint:gosec // asking is built from fixed text and query.Held
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET collection_id = ?, awaiting_rules = 0, updated_at = ?,
			status = iif(`+asking+`, 'ready', status),
			reason = iif(`+asking+`, '', reason),
			step = iif(`+asking+`, '', step) WHERE id = ?`,
			collection, now.Unix(), id); err != nil {
			return err
		}
	}
	return nil
}

func (r Rule) fixedMatch(d Doc) bool {
	v := strings.TrimSpace(r.Value)
	switch r.Kind {
	case ReceivedAt:
		return v != "" && strings.EqualFold(v, strings.TrimSpace(d.ReceivedAt))
	case BroughtBy:
		id, err := strconv.ParseInt(v, 10, 64)
		return err == nil && d.BroughtBy != 0 && id == d.BroughtBy
	case Sender:
		at := strings.LastIndex(d.From, "@")
		return at > 0 && (strings.EqualFold(v, d.From) || strings.EqualFold(v, "*"+d.From[at:]))
	}
	return false
}

// Candidates returns the plain-language rules that could still decide the
// collection: those ahead of the first fixed rule that matches.
func (s Set) Candidates(d Doc) []Candidate {
	var out []Candidate
	for _, r := range s.Rules {
		if r.Kind == AI {
			if t := strings.TrimSpace(r.Value); t != "" {
				out = append(out, Candidate{RuleID: r.ID, CollectionID: r.CollectionID, Text: t})
			}
			continue
		}
		if r.fixedMatch(d) {
			break
		}
	}
	return out
}

// Resolve returns the collection id: the first rule by position that matches,
// where matchedAI holds the plain-language rule ids the classifier said apply.
func (s Set) Resolve(d Doc, matchedAI []int64) int64 {
	hit := make(map[int64]bool, len(matchedAI))
	for _, id := range matchedAI {
		hit[id] = true
	}
	for _, r := range s.Rules {
		if (r.Kind == AI && hit[r.ID]) || (r.Kind != AI && r.fixedMatch(d)) {
			return r.CollectionID
		}
	}
	return s.Default
}
