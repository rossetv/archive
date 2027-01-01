package pipeline

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/copycheck"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/store"
)

// copyEnv is env with the check for second scans on. Looks are answered apart
// from the other calls, and counted.
type copyEnv struct {
	*env
	looks atomic.Int32
	mu    sync.Mutex
	// onLook and onEmbed, when set, run while such a call is being answered.
	onLook  func(*http.Request)
	onEmbed func()
	// seen is what a look answers; empty is an answer that says nothing.
	seen string
}

func newCopyEnv(t *testing.T) *copyEnv {
	t.Helper()
	c := &copyEnv{env: newEnv(t, 0)}
	srv := httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(srv.Close)
	c.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		if c.noKey.Load() {
			return nil, ErrNoKey
		}
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
	c.p.Copies = &copycheck.Service{DB: c.db, Files: c.p.Files, PDF: c.p.PDF.(*pdf.Engine), Heavy: c.p.Heavy,
		Queue: c.p.Queue, Now: time.Now, Ask: c.p.AskCopies}
	// Somebody must be able to answer, or no question is made.
	c.exec(t, `INSERT INTO groups (id, name, perms) VALUES (101, 'Editors', ?)`, int64(authz.View|authz.Edit|authz.Trash))
	c.exec(t, `INSERT INTO group_members (group_id, user_id) VALUES (101, ?)`, c.alex.UserID)
	c.exec(t, `INSERT INTO group_collections (group_id, collection_id) VALUES (101, ?)`, c.coll)
	return c
}

func (c *copyEnv) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	c.mu.Lock()
	onLook, onEmbed, seen := c.onLook, c.onEmbed, cmp.Or(c.seen, "{}")
	c.mu.Unlock()
	if bytes.Contains(raw, []byte("same_document")) {
		c.looks.Add(1)
		if onLook != nil {
			onLook(r)
		}
		// "{}" is refused as an answer, so that the question has no suggestion.
		_, _ = w.Write([]byte(`{"status":"completed","usage":{"input_tokens":100,"output_tokens":10},"output":[{"type":"message","content":[{"type":"output_text","text":` + strconv.Quote(seen) + `}]}]}`))
		return
	}
	if r.URL.Path == "/v1/embeddings" && onEmbed != nil {
		onEmbed()
	}
	c.fake.serve(w, r)
}

func (c *copyEnv) set(onLook func(*http.Request), onEmbed func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onLook, c.onEmbed = onLook, onEmbed
}

// run starts the jobs again after e.stop.
func (c *copyEnv) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &jobs.Runner{Queue: c.p.Queue, Handlers: c.p.Handlers(), Workers: 2, OnRetry: c.p.OnRetry, OnFailed: c.p.OnFailed}
	done := make(chan struct{})
	go func() { defer close(done); _ = r.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

var guarantee = []string{
	"Guarantee certificate for the kitchen window fitted at the house on Linden Row by Harbour Glass.",
	"The frame and the glazing are covered against leaks, fogging and warping for ten years from 12 March 2024.",
	"Order 55218, total paid 1480.00, reference QX7731. Keep this certificate with your receipt.",
	"Show both to the installer when you ask for a repair of the window or the frame.",
}

// scan is one scan of the guarantee; each word added makes another file of it.
func scan(added ...string) []byte {
	pages := append([]string(nil), guarantee...)
	pages[len(pages)-1] += " " + strings.Join(added, " ")
	return pdfOf(pages...)
}

func (c *copyEnv) uploadAs(t *testing.T, source, name string, data []byte) int64 {
	t.Helper()
	res, err := c.ing.Ingest(context.Background(), c.alex, ingest.Input{Reader: bytes.NewReader(data), Filename: name, Source: source})
	if err != nil {
		t.Fatal(err)
	}
	return res.DocumentID
}

// state is held, status and step, as one string.
func (c *copyEnv) state(t *testing.T, id int64) string {
	t.Helper()
	return c.str(t, `SELECT held || ' ' || status || ' ' || step FROM documents WHERE id = ?`, id)
}

const waits = "1 needs_look copy"

// held uploads a first scan, lets it be filed and uploads a second, which waits.
func (c *copyEnv) heldPair(t *testing.T, source string) (first, second int64) {
	t.Helper()
	first = c.upload(t, "first.pdf", scan())
	c.status(t, first, "ready")
	second = c.uploadAs(t, source, "second.pdf", scan("Again."))
	c.until(t, `SELECT held || ' ' || status || ' ' || step FROM documents WHERE id = ?`, []any{second}, waits)
	c.jobsIdle(t)
	return first, second
}

func (c *copyEnv) classifies() int {
	c.fake.mu.Lock()
	defer c.fake.mu.Unlock()
	return c.fake.classifies
}

func (c *copyEnv) answerer() (*store.Store, authz.Principal) {
	st := store.New(c.db)
	st.Wake = c.p.Queue.Wake
	p := c.alex
	p.Perms |= authz.Trash | authz.Restore
	return st, p
}

func (c *copyEnv) pair(t *testing.T) int64 {
	t.Helper()
	id, err := strconv.ParseInt(c.str(t, `SELECT id FROM copy_pairs`), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (c *copyEnv) answer(t *testing.T, what string) api.CopyAnswerResponse {
	t.Helper()
	st, p := c.answerer()
	res, err := st.AnswerCopy(context.Background(), p, c.pair(t), what)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestCopySecondScanWaitsForOneLookAndNoFiling(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		source, answer string
		filings        int
	}{
		{"email", "new", 1},
		{"claude", "both", 2},
		{"upload", "old", 1},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			t.Parallel()
			c := newCopyEnv(t)
			_, second := c.heldPair(t, tc.source)
			if n, looks := c.classifies(), c.looks.Load(); n != 1 || looks != 1 {
				t.Fatalf("%d filing calls and %d looks while it waits", n, looks)
			}
			if got := c.str(t, `SELECT calls FROM ai_use WHERE way = 'copy'`); got != "1" {
				t.Errorf("looks recorded: %s", got)
			}
			c.answer(t, tc.answer)
			if tc.answer != "old" {
				c.until(t, `SELECT held || ' ' || status FROM documents WHERE id = ?`, []any{second}, "0 ready")
			}
			c.jobsIdle(t)
			if n := c.classifies(); n != tc.filings {
				t.Errorf("%d filing calls after %q, want %d", n, tc.answer, tc.filings)
			}
		})
	}
}

func TestCopyAnotherDocumentIsFiledAfterOneLook(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	const seen = `{"signed":false,"stamped":false,"handwritten":false,"cut":"no"}`
	c.seen = `{"same_document":false,"first":` + seen + `,"second":` + seen +
		`,"sharper":"same","better":"same","numbers":[],"differences":[]}`
	first := c.upload(t, "first.pdf", scan())
	c.status(t, first, "ready")
	second := c.upload(t, "second.pdf", scan("Again."))
	c.status(t, second, "ready")
	c.jobsIdle(t)
	if got := c.str(t, `SELECT state FROM copy_pairs`); got != "gone" || c.looks.Load() != 1 || c.classifies() != 2 {
		t.Errorf("pair %q after %d looks and %d filing calls", got, c.looks.Load(), c.classifies())
	}
}

func TestCopyQuestionComesWithNoKeySet(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	c.noKey.Store(true)
	first := c.upload(t, "first.pdf", scan())
	c.status(t, first, "needs_look")
	second := c.upload(t, "second.pdf", scan("Again."))
	c.until(t, `SELECT held || ' ' || status || ' ' || step FROM documents WHERE id = ?`, []any{second}, waits)
	if got := c.str(t, `SELECT state FROM copy_pairs`); got != "open" || c.looks.Load() != 0 {
		t.Errorf("pair %q after %d looks", got, c.looks.Load())
	}
}

func TestCopyTwoUploadsInOneGoAskOnce(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	c.upload(t, "first.pdf", scan())
	c.upload(t, "second.pdf", scan("Again."))
	c.until(t, `SELECT COUNT(*) FROM documents WHERE status = 'processing'`, nil, "0")
	c.jobsIdle(t)
	if got := c.str(t, `SELECT (SELECT SUM(held) FROM documents) || ' ' || (SELECT COUNT(*) FROM copy_pairs WHERE state = 'open')`); got != "1 1" {
		t.Errorf("held and open questions: %s", got)
	}
	if n := c.classifies(); n != 1 {
		t.Errorf("%d filing calls", n)
	}
}

func TestCopyUndoOfKeepingBothWhileFilingIsQueuedHoldsItAgain(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	_, second := c.heldPair(t, "upload")
	c.stop()
	res := c.answer(t, "both")
	if got := c.str(t, `SELECT COUNT(*) FROM jobs WHERE document_id = ? AND state = 'queued' AND kind = 'classify'`, second); got != "1" {
		t.Fatalf("filing jobs queued: %s", got)
	}
	st, p := c.answerer()
	if _, err := st.Undo(context.Background(), p, res.Entry); err != nil {
		t.Fatal(err)
	}
	c.run(t)
	c.jobsIdle(t)
	if got := c.state(t, second); got != waits || c.classifies() != 1 {
		t.Errorf("%q after %d filing calls", got, c.classifies())
	}
}

func TestCopyPagesAcceptedBeforeAnUndoAreNotAskedAboutAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := newCopyEnv(t)
	_, second := c.heldPair(t, "upload")
	c.exec(t, `UPDATE documents SET missed_pages = '[2]' WHERE id = ?`, second)
	st, p := c.answerer()
	res := c.answer(t, "new")
	if _, err := st.Confirm(ctx, p, second); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Undo(ctx, p, res.Entry); err != nil {
		t.Fatal(err)
	}
	c.answer(t, "both")
	c.jobsIdle(t)
	if got := c.state(t, second); got != "0 ready " || c.classifies() != 2 {
		t.Errorf("%q after %d filing calls", got, c.classifies())
	}
}

// gate blocks the first call that reaches it until release is called.
func gate(t *testing.T) (block func(), entered <-chan struct{}, release func()) {
	in, out := make(chan struct{}), make(chan struct{})
	var once, open sync.Once
	release = func() { open.Do(func() { close(out) }) }
	t.Cleanup(release)
	return func() {
		once.Do(func() { close(in) })
		<-out
	}, in, release
}

func wait(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(time.Minute):
		t.Fatal("the call never came")
	}
}

func TestCopyUndoOfKeepingBothWhileFilingAsksLeavesTheFiling(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	_, second := c.heldPair(t, "upload")
	block, entered, release := gate(t)
	c.fake.mu.Lock()
	c.fake.duringClassify = block
	c.fake.mu.Unlock()
	res := c.answer(t, "both")
	wait(t, entered)
	st, p := c.answerer()
	if _, err := st.Undo(context.Background(), p, res.Entry); err != nil {
		t.Fatal(err)
	}
	release()
	c.status(t, second, "ready")
	c.jobsIdle(t)
	if got := c.state(t, second); got != "0 ready " || c.str(t, `SELECT state FROM copy_pairs`) != "open" {
		t.Errorf("%q, pair %q", got, c.str(t, `SELECT state FROM copy_pairs`))
	}
}

func TestCopyAnswerWaitsForTheLookAndTrashingTheOtherFiles(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	first := c.upload(t, "first.pdf", scan())
	c.status(t, first, "ready")
	block, entered, release := gate(t)
	c.set(func(*http.Request) { block() }, nil)
	second := c.upload(t, "second.pdf", scan("Again."))
	wait(t, entered)

	st, p := c.answerer()
	if _, err := st.AnswerCopy(context.Background(), p, c.pair(t), "both"); err == nil {
		t.Error("answered while the scans were being looked at")
	}
	if _, err := st.Bulk(context.Background(), p, api.BulkRequest{Op: "trash", IDs: []int64{first}}, 1); err != nil {
		t.Fatal(err)
	}
	release()
	c.until(t, `SELECT held || ' ' || status FROM documents WHERE id = ?`, []any{second}, "0 ready")
}

func TestCopyStopWhileLookedAtStillHolds(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	first := c.upload(t, "first.pdf", scan())
	c.status(t, first, "ready")
	entered := make(chan struct{})
	var once sync.Once
	c.set(func(r *http.Request) {
		once.Do(func() { close(entered) })
		<-r.Context().Done()
	}, nil)
	second := c.upload(t, "second.pdf", scan("Again."))
	wait(t, entered)
	c.stop()
	if got := c.str(t, `SELECT held || ' ' || (SELECT state FROM copy_pairs) FROM documents WHERE id = ?`, second); got != "1 finding" {
		t.Fatalf("after the stop: %s", got)
	}

	c.set(nil, nil)
	c.run(t)
	c.until(t, `SELECT held || ' ' || status || ' ' || step FROM documents WHERE id = ?`, []any{second}, waits)
	c.jobsIdle(t)
	if got := c.str(t, `SELECT COUNT(*) || ' ' || MAX(state) FROM copy_pairs`); got != "1 open" || c.classifies() != 1 {
		t.Errorf("pairs %q after %d filing calls", got, c.classifies())
	}
}

func TestCopyCheckOfPapersFromBeforeAsksOnce(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	check := c.p.Copies
	c.p.Copies = nil
	for i, data := range [][]byte{scan(), scan("Again.")} {
		c.status(t, c.upload(t, strconv.Itoa(i)+".pdf", data), "ready")
	}
	c.jobsIdle(t)
	c.exec(t, `INSERT INTO copy_check_due SELECT id FROM documents`)

	for range 2 {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		s := &copycheck.Service{DB: check.DB, Files: check.Files, PDF: check.PDF, Heavy: check.Heavy, Queue: check.Queue, Now: check.Now, Ask: check.Ask}
		go func() { defer close(done); s.Run(ctx) }()
		c.until(t, `SELECT COUNT(*) || ' ' || MAX(state) FROM copy_pairs`, nil, "1 open")
		cancel()
		<-done
	}
	if got := c.str(t, `SELECT SUM(held) FROM documents`); got != "0" || c.looks.Load() != 1 {
		t.Errorf("held %s, %d looks", got, c.looks.Load())
	}
}

// hold makes a paper wait, as the check does.
func (c *copyEnv) hold(t *testing.T, id int64) {
	t.Helper()
	c.exec(t, `UPDATE documents SET held = 1 WHERE id = ?`, id)
}

func TestCopyPaperThatWaitsIsNotFiledByWhatWasUnderWay(t *testing.T) {
	t.Parallel()
	t.Run("an embedding being asked for", func(t *testing.T) {
		t.Parallel()
		c := newCopyEnv(t)
		var held sync.Once
		c.set(nil, func() {
			held.Do(func() { _, _ = c.db.W.Exec(`UPDATE documents SET held = 1`) })
		})
		id := c.upload(t, "one.pdf", scan())
		c.jobsIdle(t)
		if got := c.str(t, `SELECT status FROM documents WHERE id = ?`, id); got != "processing" {
			t.Errorf("status %q", got)
		}
	})
	t.Run("an embed job", func(t *testing.T) {
		t.Parallel()
		c := newCopyEnv(t)
		id := c.upload(t, "one.pdf", scan())
		c.status(t, id, "ready")
		c.jobsIdle(t)
		c.hold(t, id)
		before := len(c.fake.embedModels)
		if err := c.db.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := c.p.Queue.Enqueue(context.Background(), tx, id, KindEmbed, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		c.p.Queue.Wake()
		c.jobsIdle(t)
		if got := len(c.fake.embedModels); got != before {
			t.Errorf("%d embedding calls for a paper that waits", got-before)
		}
	})
	t.Run("a filing being asked for", func(t *testing.T) {
		t.Parallel()
		c := newCopyEnv(t)
		c.fake.duringClassify = func() { _, _ = c.db.W.Exec(`UPDATE documents SET held = 1`) }
		id := c.upload(t, "one.pdf", scan())
		c.until(t, `SELECT COUNT(*) FROM jobs WHERE kind = 'classify' AND state = 'done'`, nil, "1")
		c.jobsIdle(t)
		if got := c.str(t, `SELECT (SELECT COUNT(*) FROM history WHERE document_id = d.id AND field <> 'created') || ' ' ||
			(SELECT COUNT(*) FROM jobs WHERE document_id = d.id AND kind = 'embed') FROM documents d WHERE id = ?`, id); got != "0 0" {
			t.Errorf("history entries and embed jobs: %s", got)
		}
	})
	t.Run("the release of those waiting for a date", func(t *testing.T) {
		t.Parallel()
		c := newCopyEnv(t)
		c.stop()
		id := c.upload(t, "one.pdf", scan())
		c.exec(t, `UPDATE documents SET held = 1, status = 'needs_look', step = 'date' WHERE id = ?`, id)
		c.exec(t, `DELETE FROM jobs`)
		c.exec(t, `INSERT OR IGNORE INTO date_release_due VALUES (1)`)
		if err := ReleaseDates(context.Background(), c.db, time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := c.state(t, id); got != "1 needs_look date" {
			t.Errorf("released: %q", got)
		}
	})
}

func TestCopyNothingIsPaidForAPaperThatWaits(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	ctx := context.Background()
	id := c.upload(t, "one.pdf", scan())
	c.status(t, id, "ready")
	c.jobsIdle(t)
	c.stop()
	c.exec(t, `UPDATE attributes SET enabled = 1 WHERE key = 'amount'`)
	c.exec(t, `INSERT OR IGNORE INTO attribute_fills (attribute_id, document_id) SELECT id, ? FROM attributes WHERE key = 'amount'`, id)

	// What each place would pay for, as one line.
	paid := func() string {
		t.Helper()
		where, args := chosen(attributes.Attribute{}, "")
		chosenN := c.str(t, `SELECT COUNT(*) FROM documents d`+where, args...)
		ids, err := c.p.pending(ctx, "another-model", false, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		f, _, err := c.p.nextFill(ctx)
		if err != nil {
			t.Fatal(err)
		}
		index, err := c.p.ReindexStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		filed, err := c.p.lookAt(ctx, c.db.R, reprocess.Run{}, id)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join([]string{chosenN, strconv.Itoa(len(ids)), strconv.FormatInt(f.document, 10),
			strconv.Itoa(index.Percent), strconv.FormatBool(filed.found)}, " ")
	}
	c.exec(t, `DELETE FROM embeddings`)
	want := "1 1 " + strconv.FormatInt(id, 10) + " 0 true"
	if got := paid(); got != want {
		t.Fatalf("before it waits: %q, want %q", got, want)
	}
	c.hold(t, id)
	if got := paid(); got != "0 0 0 100 false" {
		t.Errorf("while it waits: %q", got)
	}

	// A job left queued for it says nothing of the index while another paper
	// still has no vectors.
	other := c.upload(t, "other.pdf", pdfOf(billText))
	c.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, 'Some text', 'layer')`, other)
	c.exec(t, `INSERT INTO jobs (document_id, kind, run_after, created_at, updated_at) VALUES (?, 'embed', 1, 1, 1)`, id)
	if index, err := c.p.ReindexStatus(ctx); err != nil || index.Running {
		t.Errorf("index: %+v, %v", index, err)
	}
}

func TestCopyReadAgainIsForWhoMayAnswerAndEndsHeld(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	ctx := context.Background()
	_, second := c.heldPair(t, "upload")

	if queued, busy, err := c.p.Rerun(ctx, c.alex, []int64{second}, "classify", 0); err != nil || queued != 0 || busy != 1 {
		t.Fatalf("by who may not answer: %d queued, %d busy, %v", queued, busy, err)
	}
	_, p := c.answerer()
	if queued, busy, err := c.p.Rerun(ctx, p, []int64{second}, "classify", 0); err != nil || queued != 1 || busy != 0 {
		t.Fatalf("by who may answer: %d queued, %d busy, %v", queued, busy, err)
	}
	c.jobsIdle(t)
	if got := c.state(t, second); got != waits || c.classifies() != 1 {
		t.Errorf("%q after %d filing calls", got, c.classifies())
	}
}

// The history of an answer says nothing about the AI having filed a paper.
func TestCopyAnswerInHistoryIsNoFiling(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	c.stop()
	id := c.upload(t, "one.pdf", scan())
	c.exec(t, `INSERT INTO history (document_id, at, field) VALUES (?, 1, 'copy')`, id)
	if got := c.str(t, `SELECT `+filedByAI+` FROM documents d WHERE id = ?`, id); got != "0" {
		t.Errorf("counts as filed")
	}

	c.exec(t, `INSERT INTO collections (id, name) VALUES (90, 'Elsewhere')`)
	c.exec(t, `UPDATE documents SET status = 'needs_look', step = 'retry', collection_id = 90, set_by_person = 0 WHERE id = ?`, id)
	c.exec(t, `INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'ai', 'anything elsewhere', 90)`)
	c.exec(t, `INSERT OR REPLACE INTO settings (key, value) VALUES ('upgrade.file_unread', '1')`)
	if err := classify.FileUnread(context.Background(), c.db, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := c.str(t, `SELECT awaiting_rules FROM documents WHERE id = ?`, id); got != "1" {
		t.Error("left as one the AI has read")
	}
}

func TestCopyARunPassesAPaperThatWaitsAndPaysNothingForIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	ctx := context.Background()
	doc := e.file(t, "Invoice from Harbour Glass for the kitchen window")
	r := e.run(t, "redo", "", true, "title")
	// Its answer was paid for before the paper began to wait.
	sent := e.sent(t, r, doc)
	e.exec(t, `UPDATE documents SET held = 1, status = 'needs_look', step = 'copy' WHERE id = ?`, doc)
	before := e.filedAs(t, doc)

	// Gone, unlike Later, lets the run end and sends nothing.
	if _, _, need, err := e.p.Ask(ctx, r, doc); err != nil || need != reprocess.Gone {
		t.Errorf("ask: need %v, %v", need, err)
	}
	if o := e.use(t, r, doc, sent, answerTo(map[string]any{"title": "Window invoice"}, "title")); o != reprocess.Same {
		t.Errorf("use: outcome %v", o)
	}
	h := &held{}
	if err := e.p.Look(ctx, r, doc, h); err != nil || !slices.Equal(h.outcomes, []reprocess.Outcome{reprocess.Same}) {
		t.Errorf("look: %v, %v", h.outcomes, err)
	}
	if after := e.filedAs(t, doc); after != before {
		t.Errorf("changed while it waits:\n%s\n%s", before, after)
	}
}

// chooses lets the check keep a scan itself, and has it go round.
func (c *copyEnv) chooses(t *testing.T) {
	t.Helper()
	st := store.New(c.db)
	st.Wake = c.p.Queue.Wake
	archive := authz.Principal{AllCollections: true, Perms: authz.View | authz.Edit | authz.Trash}
	check := c.p.Copies
	check.Keep = func(ctx context.Context, pair int64, keep string) (bool, error) {
		return st.KeepScan(ctx, archive, pair, keep)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); check.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

const (
	unmarked = `{"signed":false,"stamped":false,"handwritten":false,"cut":"no"}`
	signed   = `{"signed":true,"stamped":false,"handwritten":false,"cut":"no"}`
)

// looked is the answer to a look. The newer scan is its first, and numbers has
// what is said of each digit that differs.
func looked(certain bool, better, newer, older, numbers string) string {
	return `{"same_document":true,"certainly_same":` + strconv.FormatBool(certain) + `,"first":` + newer + `,"second":` + older +
		`,"sharper":"same","better":"` + better + `","numbers":[` + numbers + `],"differences":[]}`
}

// decided waits until Archive has nothing left to try, and gives the question
// and which of the two scans is in the Trash.
func (c *copyEnv) decided(t *testing.T, first, second int64) string {
	t.Helper()
	c.until(t, `SELECT COUNT(*) || ' ' || SUM(untried) FROM copy_pairs`, nil, "1 0")
	c.jobsIdle(t)
	return c.str(t, `SELECT state || ' ' || COALESCE(answer, '-') || ' ' ||
		(SELECT trashed_at IS NOT NULL FROM documents WHERE id = ?) || (SELECT trashed_at IS NOT NULL FROM documents WHERE id = ?)
		FROM copy_pairs`, first, second)
}

func TestCopyABetterScanReplacesTheOneFiledAndUndoBringsItBack(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	c.seen = looked(true, "first", unmarked, unmarked, "")
	c.chooses(t)
	first := c.upload(t, "photo.pdf", scan())
	c.status(t, first, "ready")
	second := c.upload(t, "scan.pdf", scan("Again."))
	if got := c.decided(t, first, second); got != "answered new 10" {
		t.Fatalf("%s", got)
	}
	c.status(t, second, "ready")
	if got := c.str(t, `SELECT COUNT(*) FROM history WHERE field = 'copy' AND user_id IS NULL AND via_claude = 0`); got != "2" {
		t.Errorf("%s entries by Archive", got)
	}

	// The dropped file, added again, leads to the scan that was kept.
	if res, err := c.ing.Ingest(context.Background(), c.alex, ingest.Input{Reader: bytes.NewReader(scan()), Filename: "again.pdf", Source: "upload"}); err != nil ||
		!res.Duplicate || res.DocumentID != second {
		t.Errorf("added again: %+v, %v", res, err)
	}

	st, p := c.answerer()
	p.Perms |= authz.View | authz.Edit
	entry, err := strconv.ParseInt(c.str(t, `SELECT id FROM history WHERE field = 'copy' AND document_id = ?`, second), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Undo(context.Background(), p, entry); err != nil {
		t.Fatal(err)
	}
	// Another arrival sends the check round again.
	c.p.Copies.Wake()
	c.jobsIdle(t)
	if got := c.decided(t, first, second); got != "open - 00" || c.looks.Load() != 1 {
		t.Errorf("after Undo: %s, %d looks", got, c.looks.Load())
	}
}

func TestCopyWhichScanIsDroppedUnasked(t *testing.T) {
	t.Parallel()
	plain := scan()
	halves := []string{guarantee[0] + " " + guarantee[1], guarantee[2] + " " + guarantee[3]}
	for name, tc := range map[string]struct {
		first, second []byte
		seen, want    string
	}{
		"equal scans keep the one filed":    {plain, scan("Again."), looked(true, "same", unmarked, unmarked, ""), "answered old 01"},
		"the sharper one lacks a signature": {plain, scan("Again."), looked(true, "first", unmarked, signed, ""), "open - 00"},
		"the AI is not certain":             {plain, scan("Again."), looked(false, "same", unmarked, unmarked, ""), "open - 00"},
		// Both are short enough to be seen whole, so only their lengths can stop it.
		"one has a page more": {pdfOf(halves...), pdfOf(append(slices.Clone(halves), "")...),
			looked(true, "same", unmarked, unmarked, ""), "open - 00"},
		"a total differs": {plain, bytes.Replace(scan(), []byte("1480.00"), []byte("1430.00"), 1),
			looked(true, "same", unmarked, unmarked, `"misread"`), "open - 00"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCopyEnv(t)
			c.seen = tc.seen
			c.chooses(t)
			first := c.upload(t, "first.pdf", tc.first)
			c.status(t, first, "ready")
			second := c.upload(t, "second.pdf", tc.second)
			if got := c.decided(t, first, second); got != tc.want || c.looks.Load() != 1 {
				t.Errorf("%s after %d looks, want %s", got, c.looks.Load(), tc.want)
			}
		})
	}
}

func TestCopyWithNoAISetUpBothScansAreAsked(t *testing.T) {
	t.Parallel()
	c := newCopyEnv(t)
	c.noKey.Store(true)
	c.chooses(t)
	first := c.upload(t, "first.pdf", scan())
	c.status(t, first, "needs_look")
	second := c.upload(t, "second.pdf", scan("Again."))
	if got := c.decided(t, first, second); got != "open - 00" || c.looks.Load() != 0 {
		t.Errorf("%s after %d looks", got, c.looks.Load())
	}
}
