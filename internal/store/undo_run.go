package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
)

// runEntries picks, from history, what a reprocessing wrote under its batch.
const runEntries = `batch = ? AND user_id IS NULL AND via_claude = 0 AND field NOT IN ('` +
	fieldTrash + `', '` + fieldRestored + `', 'collection', 'confirmed')`

// One write for thousands of documents would hold every other one up for seconds.
const undoRunChunk = 200

const runPage, runPageMost = 50, 200

// UndoRun takes back what the reprocessings of one batch changed, and returns how
// many documents it restored and which it left. A value changed or confirmed
// since stays. p must see every document. A call cut off half-way can be made
// again, and counts only what was left to do.
func (s *Store) UndoRun(ctx context.Context, p authz.Principal, batch string) (count int, left []Skipped, err error) {
	if err := need(p, authz.Edit); err != nil {
		return 0, nil, err
	}
	if !p.AllCollections {
		return 0, nil, ErrForbidden
	}
	var docs []int64
	// The runs end first, so that none can be carried on between two chunks.
	if err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var runs, running int
		if err := tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE state = 'running') FROM reprocess_runs WHERE batch = ?`, batch).
			Scan(&runs, &running); err != nil {
			return err
		}
		if runs == 0 {
			return ErrNotFound
		}
		if running > 0 {
			return invalid("this reprocessing is still running. Stop it first.")
		}
		if err := s.newEditor(ctx, tx, p, "").runUsable(batch); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE reprocess_runs SET state = 'ended', why = 'undone', ended_at = COALESCE(ended_at, ?) WHERE batch = ?`,
			s.Now().Unix(), batch); err != nil {
			return err
		}
		var err error
		docs, err = column[int64](ctx, tx, `SELECT DISTINCT document_id FROM history WHERE `+runEntries+` AND undone_at IS NULL ORDER BY document_id`, batch)
		return err
	}); err != nil {
		return 0, nil, err
	}
	defer s.wake()
	for chunk := range slices.Chunk(docs, undoRunChunk) {
		var restored int
		var skipped []Skipped
		if err := s.db.Write(ctx, func(tx *sql.Tx) error {
			restored, skipped = 0, nil
			e := s.newEditor(ctx, tx, p, "")
			if err := e.runUsable(batch); err != nil {
				return err
			}
			// Set here only: nothing but the undo of one batch moves documents meanwhile.
			e.stays = map[idKey]int64{}
			for _, doc := range chunk {
				put, why, err := e.undoRunDocument(doc, batch)
				if err != nil {
					return err
				}
				if put {
					restored++
				}
				for _, w := range why {
					skipped = append(skipped, Skipped{doc, w})
				}
			}
			return nil
		}); err != nil {
			return count, left, err
		}
		count, left = count+restored, append(left, skipped...)
	}
	slices.SortFunc(left, func(a, b Skipped) int { return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Why, b.Why)) })
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE reprocess_runs SET undone_at = ? WHERE batch = ? AND undone_at IS NULL`, s.Now().Unix(), batch)
		return err
	})
	return count, slices.Compact(left), err
}

// runUsable refuses the undo whole while an attribute the batch changed is off or
// deleted.
func (e *editor) runUsable(batch string) error {
	fields, err := column[string](e.ctx, e.tx, `SELECT DISTINCT field FROM history WHERE `+runEntries+` AND undone_at IS NULL ORDER BY field`, batch)
	if err != nil {
		return err
	}
	for _, field := range fields {
		a, ok, err := e.attr(field)
		if err != nil {
			return err
		}
		if ok {
			if err := usable(a); err != nil {
				return err
			}
		}
	}
	return nil
}

// undoRunDocument takes back the entries of the batch on one document, newest
// first, and says why it left any.
func (e *editor) undoRunDocument(doc int64, batch string) (put bool, why []string, err error) {
	var trashed bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT trashed_at IS NOT NULL FROM documents WHERE id = ?", doc).Scan(&trashed); err != nil {
		// Gone since it was listed.
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return false, nil, err
	}
	if trashed {
		return false, []string{"in the Trash"}, nil
	}
	ids, err := column[int64](e.ctx, e.tx, `SELECT id FROM history WHERE `+runEntries+` AND document_id = ? AND undone_at IS NULL ORDER BY id DESC`, batch, doc)
	if err != nil {
		return false, nil, err
	}
	for _, hid := range ids {
		var field string
		var was sql.NullBool
		if err := e.tx.QueryRowContext(e.ctx, "SELECT field, was_set FROM history WHERE id = ?", hid).Scan(&field, &was); err != nil {
			return false, nil, err
		}
		// Confirming a value writes no entry, only the mark. No run writes over a
		// mark, so one that the entry did not find there was put since.
		marked, err := e.marked(doc, field)
		if err != nil {
			return false, nil, err
		}
		if marked && !was.Bool {
			why = append(why, "a later change replaced this one")
			continue
		}
		_, err = e.undoRow(hid)
		switch {
		case err == nil:
			put = true
		case errors.Is(err, ErrInvalid):
			why = append(why, strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
		default:
			return false, nil, err
		}
	}
	return put, why, nil
}

// changedBy is the live documents p sees that the batch changed, as a FROM clause
// with its arguments.
func changedBy(p authz.Principal, batch string) (string, []any) {
	vis, args := authz.Visible(p, "d", authz.Live)
	return "FROM documents d WHERE " + vis + " AND d.id IN (SELECT document_id FROM history WHERE " + runEntries + ")", append(args, batch)
}

// RunCounts is how many of the documents p sees the batch changed, 0 without the
// right to view. Managing a run needs no more than the settings.
func (s *Store) RunCounts(ctx context.Context, p authz.Principal, batch string) (changed int, err error) {
	if !p.Has(authz.ManageSettings) {
		return 0, ErrForbidden
	}
	if !p.Has(authz.View) {
		return 0, nil
	}
	from, args := changedBy(p, batch)
	err = s.db.R.QueryRowContext(ctx, "SELECT count(*) "+from, args...).Scan(&changed) //nolint:gosec // fixed text and the scope
	return changed, err
}

// RunChanges lists what the reprocessings of one batch wrote, by document, for the
// documents p sees, from the document after the id given. One taken back since
// is listed as well.
func (s *Store) RunChanges(ctx context.Context, p authz.Principal, batch string, after int64, limit int) (api.ReprocessChanges, error) {
	out := api.ReprocessChanges{Documents: []api.ReprocessedDocument{}, Unseen: !p.AllCollections}
	// Titles are read here, which the count alone does not ask the right to.
	if err := need(p, authz.ManageSettings); err != nil {
		return out, err
	}
	var err error
	if out.Changed, err = s.RunCounts(ctx, p, batch); err != nil {
		return out, err
	}
	var known bool
	if err := s.db.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM reprocess_runs WHERE batch = ?)", batch).Scan(&known); err != nil {
		return out, err
	}
	if !known {
		return out, ErrNotFound
	}
	if limit <= 0 || limit > runPageMost {
		limit = runPage
	}
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return out, err
	}
	from, args := changedBy(p, batch)
	rows, err := s.db.R.QueryContext(ctx, "SELECT d.id, d.title "+from+" AND d.id > ? ORDER BY d.id LIMIT ?", append(args, after, limit+1)...) //nolint:gosec // fixed text and the scope
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	at := map[int64]int{}
	for rows.Next() {
		var d api.ReprocessedDocument
		if err := rows.Scan(&d.ID, &d.Title); err != nil {
			return out, err
		}
		if len(out.Documents) == limit {
			out.Next = strconv.FormatInt(ids[limit-1], 10)
			break
		}
		at[d.ID], ids = len(out.Documents), append(ids, d.ID)
		out.Documents = append(out.Documents, d)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return out, err
	}
	entries, err := s.db.R.QueryContext(ctx, `SELECT document_id, field, old, new FROM history
		WHERE `+runEntries+` AND document_id IN (SELECT value FROM json_each(?)) ORDER BY id`, batch, string(list))
	if err != nil {
		return out, err
	}
	defer func() { _ = entries.Close() }()
	// Two runs of a batch that changed one detail read as one change.
	type detail struct {
		doc   int64
		field string
	}
	seen := map[detail]int{}
	for entries.Next() {
		var k detail
		var old, new sql.NullString
		if err := entries.Scan(&k.doc, &k.field, &old, &new); err != nil {
			return out, err
		}
		name := map[string]string{"title": "Title", "date": "Date"}[k.field]
		words := refNames
		if a, ok := set.ByKey(attributes.KeyOfHistoryField(k.field)); ok {
			name = a.Name
			if a.Kind == attributes.Amount {
				words = amountWords
			}
		}
		d := &out.Documents[at[k.doc]]
		i, again := seen[k]
		if !again {
			i = len(d.Changes)
			seen[k] = i
			d.Changes = append(d.Changes, api.ReprocessedChange{Detail: name, Before: strings.Join(words(old), ", ")})
		}
		d.Changes[i].After = strings.Join(words(new), ", ")
	}
	return out, entries.Err()
}

// column is the first column of every row of the query.
func column[T any](ctx context.Context, tx *sql.Tx, query string, args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		var v T
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
