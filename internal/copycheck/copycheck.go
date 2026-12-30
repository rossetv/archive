// Package copycheck finds, before a paper is filed, that it is a second scan of
// one already here, holds it for a person's answer and has the two looked at.
package copycheck

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/copies"
	"github.com/rossetv/archive/internal/copylook"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/samepaper"
)

const every = time.Minute

// Service checks papers for second scans. All its fields must be set.
type Service struct {
	DB    *db.DB
	Files *files.Store
	PDF   *pdf.Engine
	Heavy imaging.Heavy
	Queue *jobs.Queue
	Now   func() time.Time
	// Ask makes the call for a suggestion and records its use.
	Ask copylook.Ask

	mu     sync.Mutex
	asking map[int64]chan struct{} // the pairs being looked at, closed when done
	wake   chan struct{}
}

// Arrived is called for a paper that has been read, before it is filed. held
// means that it waits for a person's answer and must not be filed. After a stop
// or an error it is safe to call again: what was not finished is carried on.
func (s *Service) Arrived(ctx context.Context, doc int64) (held bool, err error) {
	if err := s.find(ctx, doc); err != nil {
		return false, err
	}
	pairs, err := s.ids(ctx, `SELECT id FROM copy_pairs WHERE asks_id = ? AND state = 'finding' ORDER BY id`, doc)
	if err != nil {
		return false, err
	}
	for _, pair := range pairs {
		if err := s.settle(ctx, pair); err != nil {
			return false, err
		}
	}

	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		var waiting, trashed, live bool
		if err := tx.QueryRowContext(ctx, `SELECT held, trashed_at IS NOT NULL,
			EXISTS (SELECT 1 FROM copy_pairs WHERE asks_id = d.id AND state IN ('finding', 'open'))
			FROM documents d WHERE id = ?`, doc).Scan(&waiting, &trashed, &live); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		switch {
		case !waiting:
			return nil
		case trashed:
			held = true
			return nil
		case live:
			held = true
			return copies.Hold(ctx, tx, doc, s.Now())
		}
		return copies.Release(ctx, tx, doc, s.Now())
	})
	if err != nil {
		return false, err
	}
	s.Queue.Wake()
	return held, nil
}

// find compares a paper that was never compared with every paper that was, and
// holds it if one is like it and it was never filed.
func (s *Service) find(ctx context.Context, doc int64) error {
	texts, err := pageTexts(ctx, s.DB.R, doc)
	if err != nil || blank(texts) {
		return err
	}
	print := printOf(texts)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE copy_prints SET print = ? WHERE document_id = ?`, print, doc)
		if err != nil {
			return err
		}
		// A later reading only refreshes the print: it starts no new check.
		if n, err := res.RowsAffected(); err != nil || n > 0 {
			return err
		}
		var trashed bool
		if err := tx.QueryRowContext(ctx, `SELECT trashed_at IS NOT NULL FROM documents WHERE id = ?`, doc).Scan(&trashed); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if trashed {
			return nil
		}
		found, err := matches(ctx, tx, doc, texts, print)
		if err != nil {
			return err
		}
		for _, m := range found {
			if err := copies.Found(ctx, tx, doc, m.other, s.Now()); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO copy_prints (document_id, print) VALUES (?, ?)`, doc, print); err != nil {
			return err
		}
		if len(found) == 0 {
			return nil
		}
		filed, err := copies.Filed(ctx, tx, doc)
		if err != nil || filed {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE documents SET held = 1, updated_at = ? WHERE id = ?
			AND EXISTS (SELECT 1 FROM copy_pairs WHERE asks_id = documents.id AND state = 'finding')`, s.Now().Unix(), doc)
		return err
	})
}

// match is a paper that reads like the one compared, and which of the two came
// in later.
type match struct{ other, newer int64 }

func matches(ctx context.Context, tx *sql.Tx, doc int64, texts []string, print []byte) ([]match, error) {
	near, err := nearIDs(ctx, tx, doc, print)
	if err != nil {
		return nil, err
	}
	var out []match
	for _, other := range near {
		ok, err := copies.Eligible(ctx, tx, doc, other)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		var newer int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM documents WHERE id IN (?, ?) ORDER BY created_at DESC, id DESC LIMIT 1`,
			doc, other).Scan(&newer); err != nil {
			return nil, err
		}
		theirs, err := pageTexts(ctx, tx, other)
		if err != nil {
			return nil, err
		}
		a, b := texts, theirs
		if newer != doc {
			a, b = theirs, texts
		}
		if same, _ := samepaper.Same(a, b); same {
			out = append(out, match{other, newer})
		}
	}
	return out, nil
}

func nearIDs(ctx context.Context, tx *sql.Tx, doc int64, print []byte) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT document_id, print FROM copy_prints WHERE document_id <> ? ORDER BY document_id`, doc)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		var theirs []byte
		if err := rows.Scan(&id, &theirs); err != nil {
			return nil, err
		}
		if samepaper.Near(print, theirs) {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// settle has the two papers of a pair looked at, once however many ask for it at
// the same time, and opens the question unless the look told them apart.
func (s *Service) settle(ctx context.Context, pair int64) error {
	done, err := s.claim(ctx, pair)
	if err != nil {
		return err
	}
	defer done()

	var older, newer, asks int64
	err = s.DB.R.QueryRowContext(ctx, `SELECT old_id, new_id, asks_id FROM copy_pairs WHERE id = ? AND state = 'finding'`, pair).
		Scan(&older, &newer, &asks)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ok, err := copies.Eligible(ctx, s.DB.R, older, newer)
	if err != nil {
		return err
	}
	if !ok {
		return s.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET state = 'gone' WHERE id = ? AND state = 'finding'`, pair)
			return err
		})
	}

	a, aTexts, err := s.scan(ctx, newer)
	if err != nil {
		return err
	}
	b, bTexts, err := s.scan(ctx, older)
	if err != nil {
		return err
	}
	_, digits := samepaper.Same(aTexts, bTexts)
	looker := copylook.Looker{PDF: s.PDF, Heavy: s.Heavy}
	look, apart, _, err := looker.Look(ctx, a, b, digits, s.Ask)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// The error may name the other paper's file, so it is not logged.
		slog.Warn("could not draw two scans to compare them; asking without a suggestion", "document", asks)
	}
	state := "open"
	if apart {
		state = "gone"
	}
	// apart is stored too: a number that differs and one that cannot be told
	// read the same in the look.
	found, err := json.Marshal(struct {
		api.CopyLook
		Apart bool `json:"apart,omitempty"`
	}{look, apart})
	if err != nil {
		return err
	}
	// What was paid for is kept even if ctx has ended since.
	ctx = context.WithoutCancel(ctx)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET state = ?, look = ? WHERE id = ? AND state = 'finding'`, state, string(found), pair)
		return err
	})
}

// claim waits until nobody else is looking at the pair.
func (s *Service) claim(ctx context.Context, pair int64) (done func(), err error) {
	for {
		s.mu.Lock()
		other, taken := s.asking[pair]
		if !taken {
			if s.asking == nil {
				s.asking = map[int64]chan struct{}{}
			}
			mine := make(chan struct{})
			s.asking[pair] = mine
			s.mu.Unlock()
			return func() {
				s.mu.Lock()
				delete(s.asking, pair)
				s.mu.Unlock()
				close(mine)
			}, nil
		}
		s.mu.Unlock()
		select {
		case <-other:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *Service) scan(ctx context.Context, doc int64) (copylook.Scan, []string, error) {
	var sha, mime string
	if err := s.DB.R.QueryRowContext(ctx, `SELECT sha256, mime FROM documents WHERE id = ?`, doc).Scan(&sha, &mime); err != nil {
		return copylook.Scan{}, nil, err
	}
	// A name that is no file's gives an empty path, which the look cannot draw.
	path, _ := s.Files.Path(sha)
	kind, _ := imaging.KindOfMIME(mime)
	texts, err := pageTexts(ctx, s.DB.R, doc)
	return copylook.Scan{Path: path, Kind: kind}, texts, err
}

// Upgrade compares, once, the papers that were here before there was any check.
// It asks the AI nothing. A paper it could not check stays for the next start.
func (s *Service) Upgrade(ctx context.Context) {
	due, err := s.ids(ctx, `SELECT c.document_id FROM copy_check_due c JOIN documents d ON d.id = c.document_id ORDER BY d.created_at, d.id`)
	if err != nil {
		slog.Error("could not list the papers to check for second scans", "err", err)
		return
	}
	for _, doc := range due {
		if ctx.Err() != nil {
			return
		}
		if err := s.DB.Write(ctx, func(tx *sql.Tx) error { return s.check(ctx, tx, doc) }); err != nil {
			slog.Error("could not check a paper for second scans", "document", doc, "err", err)
		}
	}
}

// check is Upgrade's work on one paper.
func (s *Service) check(ctx context.Context, tx *sql.Tx, doc int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM copy_check_due WHERE document_id = ?`, doc); err != nil {
		return err
	}
	var printed, trashed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM copy_prints WHERE document_id = d.id), trashed_at IS NOT NULL
		FROM documents d WHERE id = ?`, doc).Scan(&printed, &trashed)
	if errors.Is(err, sql.ErrNoRows) || err == nil && printed {
		return nil
	}
	if err != nil {
		return err
	}
	if !trashed {
		// One that was never filed meets the check when it is.
		if filed, err := copies.Filed(ctx, tx, doc); err != nil || !filed {
			return err
		}
	}
	texts, err := pageTexts(ctx, tx, doc)
	if err != nil {
		return err
	}
	print := printOf(texts)
	if !trashed {
		found, err := matches(ctx, tx, doc, texts, print)
		if err != nil {
			return err
		}
		for _, m := range found {
			older := doc
			if m.newer == doc {
				older = m.other
			}
			if err := copies.Found(ctx, tx, m.newer, older, s.Now()); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO copy_prints (document_id, print) VALUES (?, ?)`, doc, print)
	return err
}

// Run checks the papers that were here before, then keeps the questions right
// until ctx ends: at each Wake and every minute.
func (s *Service) Run(ctx context.Context) {
	wake := s.woken()
	s.Upgrade(ctx)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for ctx.Err() == nil {
		s.round(ctx)
		select {
		case <-ctx.Done():
		case <-wake:
		case <-tick.C:
		}
	}
}

// Wake has Run go round now.
func (s *Service) Wake() {
	select {
	case s.woken() <- struct{}{}:
	default:
	}
}

func (s *Service) woken() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	return s.wake
}

// round puts right what changed around the pairs, and looks at those that no job
// is going to.
func (s *Service) round(ctx context.Context) {
	s.sweep(ctx)
	pairs, err := s.ids(ctx, `SELECT id FROM copy_pairs cp WHERE state = 'finding' AND NOT EXISTS (SELECT 1 FROM jobs j
		WHERE j.document_id = cp.asks_id AND j.state IN ('queued', 'running') AND j.kind IN ('extract', 'ocr', 'classify'))
		ORDER BY id`)
	if err != nil {
		slog.Error("could not list the pairs to look at", "err", err)
		return
	}
	for _, pair := range pairs {
		if err := s.settle(ctx, pair); err != nil && ctx.Err() == nil {
			slog.Error("could not look at a pair of scans", "pair", pair, "err", err)
		}
	}
	// A paper whose pair has just opened is now shown as waiting.
	if len(pairs) > 0 {
		s.sweep(ctx)
	}
}

func (s *Service) sweep(ctx context.Context) {
	if err := s.DB.Write(ctx, func(tx *sql.Tx) error { return copies.Sweep(ctx, tx, s.Now()) }); err != nil {
		if ctx.Err() == nil {
			slog.Error("could not sweep the pairs of scans", "err", err)
		}
		return
	}
	s.Queue.Wake()
}

func (s *Service) ids(ctx context.Context, query string, args ...any) ([]int64, error) {
	rows, err := s.DB.R.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// pageTexts is the text of each page in order, empty for a page with none.
func pageTexts(ctx context.Context, q db.Queryer, doc int64) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT page, text FROM pages WHERE document_id = ? ORDER BY page`, doc)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var page int
		var text string
		if err := rows.Scan(&page, &text); err != nil {
			return nil, err
		}
		for len(out) < page-1 {
			out = append(out, "")
		}
		out = append(out, text)
	}
	return out, rows.Err()
}

func blank(pages []string) bool {
	for _, p := range pages {
		if strings.TrimSpace(p) != "" {
			return false
		}
	}
	return true
}

// printOf is what is stored of a text: empty for one too short to compare, which
// still says that the paper was checked.
func printOf(pages []string) []byte {
	print, ok := samepaper.PrintOf(pages)
	if !ok {
		return []byte{}
	}
	return print
}
