// Package copycheck finds, before a paper is filed, that it is a second scan of
// one already here, holds it, has the two looked at and, where that leaves no
// doubt, has one of them kept, else asks a person.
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

	"golang.org/x/sync/semaphore"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/copies"
	"github.com/rossetv/archive/internal/copylook"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/samepaper"
	"github.com/rossetv/archive/internal/stamps"
)

const every = time.Minute

// looksAtOnce is how many pairs are looked at at once. Each has pages of both
// papers drawn, which people who open a page wait behind, and keeps the pictures
// until the AI has answered.
const looksAtOnce = 8

// Service checks papers for second scans. All its fields but Keep must be set.
type Service struct {
	DB    *db.DB
	Files *files.Store
	PDF   *pdf.Engine
	Heavy imaging.Heavy
	Queue *jobs.Queue
	Now   func() time.Time
	// Ask makes the call for a suggestion and records its use.
	Ask copylook.Ask
	// Keep keeps one of the two scans of an open pair, "new" or "old", and puts
	// the other in the Trash; later says to try again. Nil: a person answers all.
	Keep func(ctx context.Context, pair int64, keep string) (later bool, err error)

	mu     sync.Mutex
	asking map[int64]chan struct{} // the pairs being looked at, closed when done
	looks  *semaphore.Weighted     // nil until the first look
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
	// A pair cannot be decided here, where the paper still counts as being read.
	s.Wake()
	return held, nil
}

// find compares a paper that was never compared with every paper that was, and
// holds it if one is like it and it was never filed.
func (s *Service) find(ctx context.Context, doc int64) error {
	texts, err := pageTexts(ctx, s.DB.R, doc)
	if err != nil || blank(texts) {
		return err
	}
	c := newComparison(doc, texts)
	// Comparing takes long with many alike papers, and no other save gets in
	// while a transaction writes: inside it only those printed since are left.
	if _, err := c.matches(ctx, s.DB.R); err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE copy_prints SET print = ? WHERE document_id = ?`, c.print, doc)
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
		found, err := c.matches(ctx, tx)
		if err != nil {
			return err
		}
		for _, m := range found {
			if err := copies.Found(ctx, tx, doc, m.other, s.Now()); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO copy_prints (document_id, print) VALUES (?, ?)`, doc, c.print); err != nil {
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

// comparison is a paper's reading, taken apart once for all it is compared with.
type comparison struct {
	doc   int64
	text  samepaper.Text
	print []byte
	// alike keeps what each comparison said.
	alike map[int64]bool
}

func newComparison(doc int64, texts []string) *comparison {
	return &comparison{doc: doc, text: samepaper.Read(texts), print: printOf(texts), alike: map[int64]bool{}}
}

// matches are the papers that read like this one and may be asked about with it.
// Those compared before are not compared again.
func (c *comparison) matches(ctx context.Context, q db.Queryer) ([]match, error) {
	near, err := nearIDs(ctx, q, c.doc, c.print)
	if err != nil {
		return nil, err
	}
	var out []match
	for _, other := range near {
		same, compared := c.alike[other]
		if compared && !same {
			continue
		}
		m, ok, err := eligible(ctx, q, c.doc, other)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if !compared {
			texts, err := pageTexts(ctx, q, other)
			if err != nil {
				return nil, err
			}
			a, b := c.text, samepaper.Read(texts)
			if m.newer != c.doc {
				a, b = b, a
			}
			same, _ = samepaper.Compare(a, b)
			c.alike[other] = same
		}
		if same {
			out = append(out, m)
		}
	}
	return out, nil
}

// eligible is the match of two papers, where they may be asked about.
func eligible(ctx context.Context, q db.Queryer, doc, other int64) (m match, ok bool, err error) {
	if ok, err = copies.Eligible(ctx, q, doc, other); err != nil || !ok {
		return match{}, false, err
	}
	m.other = other
	err = q.QueryRowContext(ctx, `SELECT id FROM documents WHERE id IN (?, ?) ORDER BY created_at DESC, id DESC LIMIT 1`,
		doc, other).Scan(&m.newer)
	return m, err == nil, err
}

// stamped are the papers checked before that are the same PDF but for the stamps
// a download leaves in it, however little text it has.
func stamped(ctx context.Context, q db.Queryer, doc int64) ([]match, error) {
	ids, err := column(ctx, q, `SELECT d.id FROM documents d, documents me
		WHERE me.id = ? AND d.id <> me.id AND d.stamp_sha = me.stamp_sha AND me.stamp_sha <> ?
		AND EXISTS (SELECT 1 FROM copy_prints WHERE document_id = d.id)`, doc, stamps.None)
	if err != nil {
		return nil, err
	}
	var out []match
	for _, other := range ids {
		m, ok, err := eligible(ctx, q, doc, other)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func nearIDs(ctx context.Context, q db.Queryer, doc int64, print []byte) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT document_id, print FROM copy_prints WHERE document_id <> ? ORDER BY document_id`, doc)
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
	done, err := s.turn(ctx, pair)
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

	if still, err := s.writable(ctx, pair, "finding", 0); err != nil || !still {
		return err
	}
	look, apart, _, err := s.lookAt(ctx, older, newer, asks)
	if err != nil {
		return err
	}
	state := "open"
	if apart {
		state = "gone"
	}
	found, err := stored(look, apart)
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

// writable is called before a look is paid for, so that none is paid for whose
// answer cannot be saved. It says whether the pair is still in state, with
// untried at least that, and fails where nothing can be written. SQLite writes
// nothing for a value set to what it was, so one is changed and put back.
func (s *Service) writable(ctx context.Context, pair int64, state string, untried int) (still bool, err error) {
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET created_at = created_at + 1
			WHERE id = ? AND state = ? AND untried >= ?`, pair, state, untried)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		still = true
		_, err = tx.ExecContext(ctx, `UPDATE copy_pairs SET created_at = created_at - 1 WHERE id = ?`, pair)
		return err
	})
	return still && err == nil, err
}

// lookAt has the AI look at the two scans. drawn is false where a file could not
// be drawn; the error is for the database and for ctx ending.
func (s *Service) lookAt(ctx context.Context, older, newer, asks int64) (look api.CopyLook, apart, drawn bool, err error) {
	a, aTexts, err := s.scan(ctx, newer)
	if err != nil {
		return look, false, false, err
	}
	b, bTexts, err := s.scan(ctx, older)
	if err != nil {
		return look, false, false, err
	}
	_, digits := samepaper.Same(aTexts, bTexts)
	looker := copylook.Looker{PDF: s.PDF, Heavy: s.Heavy}
	look, apart, _, err = looker.Look(ctx, a, b, digits, s.Ask)
	if err != nil {
		if ctx.Err() != nil {
			return look, false, false, ctx.Err()
		}
		// The error may name the other paper's file, so it is not logged.
		slog.Warn("could not draw two scans to compare them; asking without a suggestion", "document", asks)
		return look, apart, false, nil
	}
	return look, apart, true, nil
}

// stored is a look as it is kept with its pair. apart is stored too: a number
// that differs and one that cannot be told read the same in the look.
func stored(look api.CopyLook, apart bool) ([]byte, error) {
	return json.Marshal(struct {
		api.CopyLook
		Apart bool `json:"apart,omitempty"`
	}{look, apart})
}

// turn waits until the pair may be looked at: by nobody else at the time, and
// with no more than looksAtOnce under way.
func (s *Service) turn(ctx context.Context, pair int64) (done func(), err error) {
	release, err := s.claim(ctx, pair)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.looks == nil {
		s.looks = semaphore.NewWeighted(looksAtOnce)
	}
	looks := s.looks
	s.mu.Unlock()
	if err := looks.Acquire(ctx, 1); err != nil {
		release()
		return nil, err
	}
	return func() { looks.Release(1); release() }, nil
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
		if ctx.Err() == nil {
			slog.Error("could not list the papers to check for second scans", "err", err)
		}
		return
	}
	for _, doc := range due {
		if ctx.Err() != nil {
			return
		}
		if err := s.checkOne(ctx, doc); err != nil && ctx.Err() == nil {
			slog.Error("could not check a paper for second scans", "document", doc, "err", err)
		}
	}
}

func (s *Service) checkOne(ctx context.Context, doc int64) error {
	texts, err := pageTexts(ctx, s.DB.R, doc)
	if err != nil {
		return err
	}
	c := newComparison(doc, texts)
	// As in find, the long work is done before anyone is made to wait.
	if _, err := c.matches(ctx, s.DB.R); err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error { return s.check(ctx, tx, c) })
}

// check is Upgrade's work on one paper.
func (s *Service) check(ctx context.Context, tx *sql.Tx, c *comparison) error {
	doc := c.doc
	var printed, trashed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM copy_prints WHERE document_id = d.id), trashed_at IS NOT NULL
		FROM documents d WHERE id = ?`, doc).Scan(&printed, &trashed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	gone := err != nil
	if !gone && !printed && !trashed {
		// One that was never filed stays due: it meets the check when it arrives,
		// or, filed by hand, at a later start.
		if filed, err := copies.Filed(ctx, tx, doc); err != nil || !filed {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM copy_check_due WHERE document_id = ?`, doc); err != nil {
		return err
	}
	if gone || printed {
		return nil
	}
	if !trashed {
		found, err := c.matches(ctx, tx)
		if err != nil {
			return err
		}
		same, err := stamped(ctx, tx, doc)
		if err != nil {
			return err
		}
		// A pair found both ways is recorded once.
		for _, m := range append(found, same...) {
			older := doc
			if m.newer == doc {
				older = m.other
			}
			if err := copies.Found(ctx, tx, m.newer, older, s.Now()); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO copy_prints (document_id, print) VALUES (?, ?)`, doc, c.print)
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

// round puts right what changed around the pairs, looks at those that no job is
// going to, and keeps a scan where there is no doubt which.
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
	s.choose(ctx)
}

// choose decides the open pairs that Archive has yet to decide, oldest first.
func (s *Service) choose(ctx context.Context) {
	if s.Keep == nil {
		return
	}
	// A paper being read has half its text, so its pairs wait.
	pairs, err := s.ids(ctx, `SELECT id FROM copy_pairs cp WHERE state = 'open' AND untried > 0 AND NOT EXISTS (
		SELECT 1 FROM documents d WHERE d.id IN (cp.old_id, cp.new_id) AND d.status = 'processing') ORDER BY created_at, id`)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("could not list the pairs to choose between", "err", err)
		}
		return
	}
	for _, pair := range pairs {
		if err := s.decide(ctx, pair); err != nil && ctx.Err() == nil {
			slog.Error("could not choose between two scans", "pair", pair, "err", err)
		}
	}
	if len(pairs) > 0 {
		s.sweep(ctx)
	}
}

// decide has one scan of the pair kept, or leaves the question to a person.
func (s *Service) decide(ctx context.Context, pair int64) error {
	var older, newer, asks int64
	var untried int
	var found string
	err := s.DB.R.QueryRowContext(ctx, `SELECT old_id, new_id, asks_id, untried, COALESCE(look, '{}') FROM copy_pairs
		WHERE id = ? AND state = 'open' AND untried > 0`, pair).Scan(&older, &newer, &asks, &untried, &found)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var look api.CopyLook
	// The look of a pair open since before Archive chose says too little.
	if untried == 2 {
		var ok bool
		if look, ok, err = s.lookAgain(ctx, pair, older, newer, asks); err != nil || !ok {
			return err
		}
	} else if err := json.Unmarshal([]byte(found), &look); err != nil {
		return s.leave(ctx, pair)
	}

	aTexts, err := pageTexts(ctx, s.DB.R, newer)
	if err != nil {
		return err
	}
	bTexts, err := pageTexts(ctx, s.DB.R, older)
	if err != nil {
		return err
	}
	same, digits := samepaper.Same(aTexts, bTexts)
	newFiled, err := copies.Filed(ctx, s.DB.R, newer)
	if err != nil {
		return err
	}
	oldFiled, err := copies.Filed(ctx, s.DB.R, older)
	if err != nil {
		return err
	}
	keep := copylook.Choose(look, same, len(digits), newFiled, oldFiled)
	if keep == "" {
		return s.leave(ctx, pair)
	}
	// A pair left for later is still to be decided at the next round.
	_, err = s.Keep(ctx, pair, keep)
	return err
}

// lookAgain is the one fresh look at a pair, saved so that it is paid for once.
// ok is false where there is nothing to decide by.
func (s *Service) lookAgain(ctx context.Context, pair, older, newer, asks int64) (look api.CopyLook, ok bool, err error) {
	done, err := s.turn(ctx, pair)
	if err != nil {
		return look, false, err
	}
	defer done()
	// One that may no longer be asked about is the sweep's, and is not paid for.
	if may, err := copies.Eligible(ctx, s.DB.R, older, newer); err != nil || !may {
		return look, false, err
	}
	if still, err := s.writable(ctx, pair, "open", 2); err != nil || !still {
		return look, false, err
	}
	look, apart, drawn, err := s.lookAt(ctx, older, newer, asks)
	if err != nil {
		return look, false, err
	}
	// The question stays open even where the AI now takes them for two papers.
	if !drawn || !look.Judged || apart {
		return look, false, s.leave(ctx, pair)
	}
	found, err := stored(look, apart)
	if err != nil {
		return look, false, err
	}
	ctx = context.WithoutCancel(ctx)
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET look = ?, untried = 1 WHERE id = ? AND state = 'open' AND untried = 2`, string(found), pair)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		ok = n > 0
		return err
	})
	return look, ok, err
}

// leave has Archive not try the pair again.
func (s *Service) leave(ctx context.Context, pair int64) error {
	ctx = context.WithoutCancel(ctx)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE copy_pairs SET untried = 0 WHERE id = ?`, pair)
		return err
	})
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
	return column(ctx, s.DB.R, query, args...)
}

func column(ctx context.Context, q db.Queryer, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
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
