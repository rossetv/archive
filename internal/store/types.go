package store

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

// Hit is one document found by a text search, with the line to show for it.
type Hit struct {
	DocumentID int64
	Page       int
	Text       string
	Ranges     [][2]int
	More       *api.Line
}

// SearchFunc returns every match for q, best first. It only orders: the store
// counts and facets the matches itself. It should apply f before ranking, and
// return only documents that match q: List checks scope and filter again, so an
// id outside them is dropped, never shown, but does not repeat the match.
type SearchFunc func(ctx context.Context, p authz.Principal, q string, f query.Filter) ([]int64, error)

// SnippetFunc returns the line to show for each of the documents that has one.
// The store asks only about rows it has already read within scope.
type SnippetFunc func(ctx context.Context, q string, ids []int64) ([]Hit, error)

// Store reads (and, in other files, writes) documents. Reads use only the
// reader pool.
type Store struct {
	db *db.DB
	// Search orders best-match results and Snippet supplies their matching line;
	// counts and facets come from the store's own match clause.
	Search  SearchFunc
	Snippet SnippetFunc
	// Wake, when set, rouses the job queue after a write that gave it work.
	Wake func()
	// Now is the clock; it defaults to time.Now.
	Now func() time.Time
}

// New returns a Store over d.
func New(d *db.DB) *Store { return &Store{db: d, Now: time.Now} }

const (
	defaultLimit = 50
	maxLimit     = 200
	// arrivalsMax caps each list of the arrivals card.
	arrivalsMax = 50
)

// otherCollection stands for a collection the reader may not see, with no id.
const otherCollection = "another collection"

// statusNeeds is the status name the API uses where the database says needs_look.
const statusNeeds = "needs"

// rowSelect lists the columns scanRow reads; callers add the key column after it.
// The one of jobs asks for queued or running too, which lets the index of active jobs serve it.
const rowSelect = `d.id, d.title, d.doc_date, d.collection_id, c.name, d.status, d.step, d.reason,
	d.pages, d.mime, d.filename, d.size, d.source, d.source_detail, d.created_at, d.note, d.trashed_at,
	d.sender_id, s.name, d.type_id, t.name, o.name, o.email, d.awaiting_rules,
	d.ai_blocked, d.doubt, d.missed_pages <> '[]', d.text_cut, d.unread_retried,
	d.status = 'processing' AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state IN ('queued', 'running') AND j.state = 'running'),
	` + filedLocked

const rowFrom = ` FROM documents d
	JOIN collections c ON c.id = d.collection_id
	JOIN users o ON o.id = d.owner_id
	LEFT JOIN senders s ON s.id = d.sender_id
	LEFT JOIN types t ON t.id = d.type_id`

var stepNames = []string{"arrived", "text", "classifying", "filing"}

type docRow struct {
	api.DocumentRow
	note      string
	mime      string
	trashedAt sql.NullInt64
	waiting   bool
	textCut   bool
	key       string
	under     string // the cause a paper with a question of two scans has of its own
}

func ref(id sql.NullInt64, name sql.NullString) *api.Ref {
	if !id.Valid {
		return nil
	}
	return &api.Ref{ID: id.Int64, Name: name.String}
}

func stamp(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

type scanner interface{ Scan(...any) error }

// scanRow reads one row of rowSelect; withKey also reads a trailing key column.
func scanRow(r scanner, withKey bool) (docRow, error) {
	var (
		out                                  docRow
		doc                                  sql.NullString
		status, step, reason, source, detail string
		created                              int64
		sID, tID                             sql.NullInt64
		sName, tName                         sql.NullString
		owner, email                         string
		blocked                              int
		doubt, unread, retried, queued, lock bool
	)
	dst := []any{&out.ID, &out.Title, &doc, &out.Collection.ID, &out.Collection.Name, &status, &step, &reason,
		&out.Pages, &out.mime, &out.File, &out.SizeBytes, &source, &detail, &created, &out.note, &out.trashedAt,
		&sID, &sName, &tID, &tName, &owner, &email, &out.waiting,
		&blocked, &doubt, &unread, &out.textCut, &retried, &queued, &lock}
	if withKey {
		dst = append(dst, &out.key)
	}
	if err := r.Scan(dst...); err != nil {
		return out, err
	}
	out.Date = doc.String
	out.Sender, out.Type = ref(sID, sName), ref(tID, tName)
	out.Photo = strings.HasPrefix(out.mime, "image/")
	out.AddedAt = stamp(created)
	out.Tags, out.People = []api.Ref{}, []api.Ref{}
	switch status {
	case "needs_look":
		out.Status, out.Reason, out.Fix = statusNeeds, reason, step
		out.Cause, out.CanRetry = cause(step, reason, blocked, doubt, unread)
		out.Retried = retried
	case "processing":
		out.Status, out.Queued = status, queued
		n := -1
		for i, s := range stepNames {
			if s == step {
				n = i
			}
		}
		if v, err := strconv.Atoi(step); err == nil && v >= 0 && v < len(stepNames) {
			n = v
		}
		if n >= 0 {
			out.Step = &n
		}
	default:
		out.Status = status
		if lock {
			out.Cause = causeLocked
		}
	}
	who := owner
	if who == "" {
		who = email
	}
	switch source {
	case "email":
		from, subject, _ := strings.Cut(detail, "\n")
		out.Via = api.Via{How: "email", From: from, Subject: subject}
	case "claude":
		out.Via = api.Via{How: "claude", For: who}
	default:
		out.Via = api.Via{How: "upload", By: who}
	}
	return out, nil
}

// fillList sets the values of a list field on rows, sorted by name, from one query.
func (s *Store) fillList(ctx context.Context, rows []docRow, l ListField, into func(*docRow) *[]api.Ref) error {
	if len(rows) == 0 {
		return nil
	}
	byID := make(map[int64]*docRow, len(rows))
	args := make([]any, 0, len(rows))
	for i := range rows {
		byID[rows[i].ID] = &rows[i]
		args = append(args, rows[i].ID)
	}
	//nolint:gosec // names come from a fixed map; only placeholders are spliced in
	q := "SELECT j.document_id, v.id, v.name FROM " + l.Join + " j JOIN " + l.Table + " v ON v.id = j." + l.Column +
		" WHERE j.document_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ") ORDER BY v.name COLLATE " + db.Natural + ", v.id"
	rs, err := s.db.R.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var id int64
		var v api.Ref
		if err := rs.Scan(&id, &v.ID, &v.Name); err != nil {
			return err
		}
		out := into(byID[id])
		*out = append(*out, v)
	}
	return rs.Err()
}

func apiRows(rows []docRow) []api.DocumentRow {
	out := make([]api.DocumentRow, len(rows))
	for i, r := range rows {
		out[i] = r.DocumentRow
	}
	return out
}
