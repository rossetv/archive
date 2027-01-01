package copycheck

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/copies"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/stamps"
	"github.com/rossetv/archive/internal/store"
)

const (
	alex = 1 // may do anything in both collections
	kim  = 2 // in no group
)

const guarantee = "Guarantee certificate for the kitchen window fitted at the house on Linden Row. " +
	"The frame and the glazing are covered against leaks, fogging and warping for ten years from 12 March 2024. " +
	"Order 55218, total paid 1480.00, installer Harbour Glass, reference QX7731. " +
	"Keep this certificate with your receipt and show both to the installer when you ask for a repair."

// bill is a monthly paper: the same words each time, with other numbers.
func bill(month, number, amount string) string {
	return "Water account statement from the Millbrook supply company for the flat on Linden Row. " +
		"Your meter was read in " + month + " 2024 and the amount of " + amount + " will be collected by direct debit. " +
		"Statement number " + number + ". Please keep this statement for your records and contact us about any question " +
		"you have on the charges, the tariff or the way the reading was taken."
}

type world struct {
	t     *testing.T
	s     *Service
	calls atomic.Int32
	// during runs while the AI is asked.
	during func()
}

// migrated is an empty database, made once: every test starts from a copy.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "copycheck")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "a.db")
	d, err := db.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	if err := d.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func open(t *testing.T) *world {
	t.Helper()
	empty, err := migrated()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "a.db")
	if err := os.WriteFile(path, empty, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	w := &world{t: t}
	w.s = &Service{DB: d, Files: files.New(t.TempDir()), Heavy: imaging.NewHeavy(), Queue: jobs.NewQueue(d), Now: time.Now}
	// The AI is never reached: a question is then asked without a suggestion.
	w.s.Ask = func(ctx context.Context, _ int, _ func(*ai.Client, string) (ai.Usage, error)) error {
		w.calls.Add(1)
		if w.during != nil {
			w.during()
		}
		return errors.New("no AI here")
	}
	w.exec(`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1), (2, 'kim@example.com', 1)`)
	w.exec(`INSERT INTO collections (id, name) VALUES (1, 'Home'), (2, 'Work')`)
	w.exec(`INSERT INTO groups (id, name, perms) VALUES (101, 'Editors', ?)`, int64(authz.View|authz.Edit|authz.Trash))
	w.exec(`INSERT INTO group_members (group_id, user_id) VALUES (101, 1)`)
	w.exec(`INSERT INTO group_collections (group_id, collection_id) VALUES (101, 1), (101, 2)`)
	return w
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.s.DB.W.Exec(q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

func (w *world) get(q string, args ...any) string {
	w.t.Helper()
	var v sql.NullString
	if err := w.s.DB.R.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

// photo stores a small made-up scan, a different one for each shade.
func (w *world) photo(shade int) string {
	w.t.Helper()
	img := image.NewGray(image.Rect(0, 0, 60, 80))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(10, 10, 50, 14+shade), image.NewUniform(color.Black), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		w.t.Fatal(err)
	}
	sha, _, err := w.s.Files.Put(context.Background(), &b, 1<<20)
	if err != nil {
		w.t.Fatal(err)
	}
	return sha
}

// paper adds a paper that was read and came in at its id.
func (w *world) paper(id int, status, text string) {
	w.t.Helper()
	w.exec(`INSERT INTO documents (id, collection_id, owner_id, sha256, mime, source, status, created_at, updated_at)
		VALUES (?, 1, ?, ?, 'image/jpeg', 'upload', ?, ?, 1)`, id, alex, w.photo(id%20), status, id)
	w.exec(`INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, ?, 'ai')`, id, text)
}

// filed adds a paper that was here and filed before there was any check.
func (w *world) filed(id int, text string) {
	w.t.Helper()
	w.paper(id, "ready", text)
	w.exec(`INSERT INTO copy_check_due (document_id) VALUES (?)`, id)
}

func (w *world) arrived(doc int64) bool {
	w.t.Helper()
	held, err := w.s.Arrived(context.Background(), doc)
	if err != nil {
		w.t.Fatal(err)
	}
	return held
}

// first is a paper that came in and was filed, having met the check.
func (w *world) first(id int, text string) {
	w.t.Helper()
	w.paper(id, "processing", text)
	if w.arrived(int64(id)) {
		w.t.Fatalf("paper %d is held", id)
	}
	w.exec(`UPDATE documents SET status = 'ready' WHERE id = ?`, id)
}

func (w *world) trash(doc int64) {
	w.t.Helper()
	err := w.s.DB.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = ?`, doc); err != nil {
			return err
		}
		return copies.Left(context.Background(), tx, doc, time.Now())
	})
	if err != nil {
		w.t.Error(err)
	}
}

// pairs is each pair as old-new:asks state.
func (w *world) pairs() string {
	return w.get(`SELECT group_concat(old_id || '-' || new_id || ':' || asks_id || ' ' || state, ', ' ORDER BY old_id, new_id) FROM copy_pairs`)
}

func (w *world) shown(doc int) string {
	return w.get(`SELECT concat_ws('|', held, status, step) FROM documents WHERE id = ?`, doc)
}

func (w *world) jobs(doc int) string {
	return w.get(`SELECT group_concat(kind || ' ' || state, '; ') FROM jobs WHERE document_id = ?`, doc)
}

func (w *world) want(what, got, want string) {
	w.t.Helper()
	if got != want {
		w.t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func (w *world) paid(n int32) {
	w.t.Helper()
	if got := w.calls.Load(); got != n {
		w.t.Errorf("%d calls to the AI, want %d", got, n)
	}
}

const waiting = "1|needs_look|copy"

func TestASecondScanWaitsUnfiledAndIsPaidForOnce(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.first(1, guarantee)
	w.paper(2, "processing", guarantee)
	w.exec(`INSERT INTO jobs (document_id, kind, state, created_at, updated_at) VALUES (2, 'classify', 'running', 1, 1)`)
	if !w.arrived(2) {
		t.Fatal("the second scan was not held")
	}
	w.want("pairs", w.pairs(), "1-2:2 open")
	w.want("paper", w.shown(2), waiting)
	w.want("jobs", w.jobs(2), "classify running")
	w.want("suggestion", w.get(`SELECT json_extract(look, '$.judged') || '|' || json_extract(look, '$.suggest') FROM copy_pairs`), "0|")
	w.paid(1)

	// Read again: still held, and nothing is checked or paid a second time.
	if !w.arrived(2) {
		t.Fatal("reading it again let it through")
	}
	w.s.round(context.Background())
	w.paid(1)
}

func TestTwoScansAtOnceMakeOneQuestion(t *testing.T) {
	t.Parallel()
	for i := range 50 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			w := open(t)
			w.paper(1, "processing", guarantee)
			w.paper(2, "processing", guarantee)
			var held [2]bool
			var wg sync.WaitGroup
			for i := range held {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var err error
					if held[i], err = w.s.Arrived(context.Background(), int64(i+1)); err != nil {
						t.Error(err)
					}
				}()
			}
			wg.Wait()
			asks := "1"
			if held[1] {
				asks = "2"
			}
			if held[0] == held[1] {
				t.Fatalf("held: %v, want one of the two", held)
			}
			w.want("pairs", w.pairs(), "1-2:"+asks+" open")
			w.paid(1)
		})
	}
}

func TestPapersThatAreFiledWithoutAQuestion(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*world){
		"next month's bill": func(w *world) {
			w.first(1, bill("March", "40117", "23.40"))
			w.paper(2, "processing", bill("April", "40932", "31.75"))
		},
		"the older one is in the Trash": func(w *world) {
			w.first(1, guarantee)
			w.trash(1)
			w.paper(2, "processing", guarantee)
		},
		"a paper its owner cannot see": func(w *world) {
			w.first(1, guarantee)
			w.exec(`UPDATE documents SET collection_id = 2 WHERE id = 1`)
			w.paper(2, "processing", guarantee)
			w.exec(`UPDATE documents SET owner_id = ? WHERE id = 2`, kim)
		},
		"too few words to tell": func(w *world) {
			w.first(1, "Parking ticket 42")
			w.paper(2, "processing", "Parking ticket 42")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := open(t)
			set(w)
			if w.arrived(2) {
				t.Error("held")
			}
			w.want("pairs", w.pairs(), "")
			w.want("paper", w.shown(2), "0|processing|")
			w.paid(0)
		})
	}
}

func TestADroppedQuestionLetsThePaperBeFiled(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.first(1, guarantee)
	w.paper(2, "processing", guarantee)
	w.arrived(2)
	// Put in Trash by a way that did not say so.
	w.exec(`UPDATE documents SET trashed_at = 1 WHERE id = 1`)
	w.s.round(context.Background())
	w.want("pairs", w.pairs(), "1-2:2 gone")
	w.want("paper", w.shown(2), "0|processing|classifying")
	w.want("jobs", w.jobs(2), "classify queued")
}

func TestTheOlderScanTrashedWhileTheAIThinks(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.first(1, guarantee)
	w.paper(2, "processing", guarantee)
	w.during = func() { w.trash(1) }
	if w.arrived(2) {
		t.Fatal("held for a paper that is gone")
	}
	w.want("pairs", w.pairs(), "1-2:2 gone")
	w.want("paper", w.shown(2), "0|processing|classifying")
}

func TestThreeScansMakeThreeQuestions(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.first(1, guarantee)
	for id := range 2 {
		w.paper(id+2, "processing", guarantee)
		if !w.arrived(int64(id + 2)) {
			t.Fatalf("paper %d was not held", id+2)
		}
	}
	w.want("pairs", w.pairs(), "1-2:2 open, 1-3:3 open, 2-3:3 open")
	w.paid(3)
}

// stopped finds the pair and is stopped while the AI is asked.
func stopped(t *testing.T) *world {
	t.Helper()
	w := open(t)
	w.first(1, guarantee)
	w.paper(2, "processing", guarantee)
	ctx, stop := context.WithCancel(context.Background())
	w.during = stop
	if _, err := w.s.Arrived(ctx, 2); err == nil {
		t.Fatal("a stop went unnoticed")
	}
	w.during = nil
	w.want("pairs", w.pairs(), "1-2:2 finding")
	w.want("paper", w.shown(2), "1|processing|")
	w.calls.Store(0)
	return w
}

func TestAStopBeforeTheSuggestionLeavesThePaperHeld(t *testing.T) {
	t.Parallel()
	w := stopped(t)
	if !w.arrived(2) {
		t.Fatal("the next try filed it")
	}
	w.want("pairs", w.pairs(), "1-2:2 open")
	w.paid(1)
}

func TestNothingIsPaidForAQuestionThatMayNoLongerBeAsked(t *testing.T) {
	t.Parallel()
	w := stopped(t)
	w.exec(`UPDATE documents SET collection_id = 2 WHERE id = 1`)
	w.exec(`UPDATE documents SET owner_id = ? WHERE id = 2`, kim)
	if w.arrived(2) {
		t.Error("held")
	}
	w.want("pairs", w.pairs(), "1-2:2 gone")
	w.paid(0)
}

func TestRunAsksForAPaperWhoseJobFailed(t *testing.T) {
	t.Parallel()
	w := stopped(t)
	w.exec(`INSERT INTO jobs (document_id, kind, state, created_at, updated_at) VALUES (2, 'classify', 'queued', 1, 1)`)
	w.s.round(context.Background())
	w.paid(0)

	w.exec(`UPDATE jobs SET state = 'failed'`)
	w.s.round(context.Background())
	w.paid(1)
	w.want("pairs", w.pairs(), "1-2:2 open")
	w.want("paper", w.shown(2), waiting)
}

func TestTheSamePairAskedForTwiceAtOnceIsPaidOnce(t *testing.T) {
	t.Parallel()
	w := stopped(t)
	asking, answer := make(chan struct{}, 2), make(chan struct{})
	w.during = func() {
		asking <- struct{}{}
		<-answer
	}
	done := make(chan struct{}, 2)
	go func() { w.s.round(context.Background()); done <- struct{}{} }()
	select {
	case <-asking:
	case <-time.After(10 * time.Second):
		t.Fatal("the pair was never asked about")
	}
	go func() {
		if _, err := w.s.Arrived(context.Background(), 2); err != nil {
			t.Error(err)
		}
		done <- struct{}{}
	}()
	// Time for the second to reach the AI if nothing stopped it.
	select {
	case <-asking:
		t.Error("asked a second time while the first was out")
	case <-time.After(200 * time.Millisecond):
	}
	close(answer)
	<-done
	<-done
	w.paid(1)
}

func TestFewPairsAreLookedAtAtOnce(t *testing.T) {
	t.Parallel()
	w := open(t)
	const papers = 2 * looksAtOnce
	for id := 1; id <= papers; id++ {
		w.paper(id, "processing", guarantee)
	}
	// The first calls stay out until all that can be have joined them.
	together := make(chan struct{})
	first := sync.OnceFunc(func() { time.AfterFunc(time.Second, func() { close(together) }) })
	var out, most atomic.Int32
	w.during = func() {
		first()
		n := out.Add(1)
		defer out.Add(-1)
		for was := most.Load(); n > was && !most.CompareAndSwap(was, n); was = most.Load() {
		}
		<-together
	}
	var wg sync.WaitGroup
	for id := range papers {
		wg.Go(func() {
			if _, err := w.s.Arrived(context.Background(), int64(id+1)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := most.Load(); n != looksAtOnce {
		t.Errorf("%d pairs were looked at at once, want %d", n, looksAtOnce)
	}
}

func TestPapersFromBeforeAreAskedAboutOnce(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.filed(1, guarantee)
	w.filed(2, guarantee)
	w.filed(3, bill("March", "40117", "23.40"))
	w.paper(4, "processing", guarantee) // never filed: it is checked when it is
	w.exec(`INSERT INTO copy_check_due (document_id) VALUES (4)`)

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.s.Run(ctx); close(done) }()
	become := func(want string) {
		for deadline := time.Now().Add(10 * time.Second); w.pairs() != want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("pairs: %q, want %q", w.pairs(), want)
			}
		}
	}
	become("1-2:2 open")
	// A wake is another round, long before the minute is up.
	w.exec(`UPDATE documents SET trashed_at = 1 WHERE id = 1`)
	w.s.Wake()
	become("1-2:2 gone")
	stop()
	<-done

	w.want("filed paper", w.shown(2), "0|ready|")
	w.want("still due", w.get(`SELECT group_concat(document_id) FROM copy_check_due`), "4")
	w.want("printed", w.get(`SELECT group_concat(document_id ORDER BY document_id) FROM copy_prints`), "1,2,3")
	w.paid(1)

	// The next start.
	again := &Service{DB: w.s.DB, Files: w.s.Files, Heavy: w.s.Heavy, Queue: w.s.Queue, Now: w.s.Now, Ask: w.s.Ask}
	again.Upgrade(context.Background())
	again.round(context.Background())
	w.want("pairs", w.pairs(), "1-2:2 gone")
	w.paid(1)
}

func TestAnUpgradeThatFailsPartWayCarriesOnAtTheNextStart(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.filed(1, guarantee)
	w.filed(2, guarantee)
	w.filed(3, bill("March", "40117", "23.40"))
	w.exec(`CREATE TRIGGER fail BEFORE INSERT ON copy_prints WHEN new.document_id = 2 BEGIN SELECT RAISE(ABORT, 'no room'); END`)
	w.s.Upgrade(context.Background())
	w.want("still due", w.get(`SELECT group_concat(document_id) FROM copy_check_due`), "2")
	w.want("pairs", w.pairs(), "")
	w.want("printed", w.get(`SELECT group_concat(document_id ORDER BY document_id) FROM copy_prints`), "1,3")

	w.exec(`DROP TRIGGER fail`)
	w.s.Upgrade(context.Background())
	w.want("still due", w.get(`SELECT COUNT(*) FROM copy_check_due`), "0")
	w.want("pairs", w.pairs(), "1-2:2 finding")
	w.paid(0)
}

func TestAPaperThatComesInDuringTheUpgradeMeetsItsCopyOnce(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		upgradeFirst bool
		held         bool
	}{
		"after its copy was checked":  {true, true},
		"before its copy was checked": {false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := open(t)
			w.filed(1, guarantee)
			w.paper(2, "processing", guarantee)
			if c.upgradeFirst {
				w.s.Upgrade(context.Background())
			}
			if held := w.arrived(2); held != c.held {
				t.Errorf("held: %v, want %v", held, c.held)
			}
			w.exec(`UPDATE documents SET status = 'ready' WHERE id = 2 AND held = 0`)
			w.s.Upgrade(context.Background())
			w.s.round(context.Background())
			w.want("pairs", w.pairs(), "1-2:2 open")
			w.paid(1)
		})
	}
}

func TestAFiledPaperReadAgainIsNeverHeld(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.filed(1, guarantee)
	w.filed(2, guarantee)
	w.s.Upgrade(context.Background())
	w.s.round(context.Background())
	w.exec(`UPDATE copy_pairs SET state = 'answered', answer = 'both'`)

	// Read again, and the text has changed since: no new check, only a new print.
	before := w.get(`SELECT hex(print) FROM copy_prints WHERE document_id = 2`)
	w.filed(3, bill("March", "40117", "23.40"))
	w.s.Upgrade(context.Background())
	w.exec(`UPDATE pages SET text = ? WHERE document_id = 2`, bill("March", "40117", "23.40"))
	w.exec(`UPDATE documents SET status = 'processing' WHERE id = 2`)
	if w.arrived(2) {
		t.Fatal("held")
	}
	w.want("pairs", w.pairs(), "1-2:2 answered")
	if w.get(`SELECT hex(print) FROM copy_prints WHERE document_id = 2`) == before {
		t.Error("the print is the old one")
	}

	// One read again before the upgrade reached it is checked then, not held.
	w.filed(4, guarantee)
	w.exec(`INSERT INTO history (document_id, at, field, old, new) VALUES (4, 1, 'title', '""', '"Guarantee"')`)
	w.exec(`UPDATE documents SET status = 'processing' WHERE id = 4`)
	if w.arrived(4) {
		t.Fatal("a filed paper was held")
	}
	w.want("pairs", w.pairs(), "1-2:2 answered, 1-4:4 open")
	w.want("paper", w.shown(4), "0|processing|")
}

// Not parallel: it takes over the log.
func TestAScanThatCannotBeDrawnIsStillAskedAboutAndNamesNoOtherPaper(t *testing.T) {
	w := open(t)
	w.first(1, guarantee)
	sha := strings.Repeat("ab", 32)
	w.exec(`UPDATE documents SET sha256 = ? WHERE id = 1`, sha)
	w.paper(2, "processing", guarantee)

	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(before)
	if !w.arrived(2) {
		t.Fatal("not held")
	}
	w.want("pairs", w.pairs(), "1-2:2 open")
	w.paid(0)
	if !strings.Contains(logged.String(), "document=2") || strings.Contains(logged.String(), sha) {
		t.Errorf("log: %s", logged.String())
	}
}

// sees has the AI answer every look: whether the two are one document, and what
// it makes of each number that differs.
func (w *world) sees(same bool, numbers ...string) {
	w.t.Helper()
	w.answers(same, false, numbers...)
}

// answers is sees, with whether the AI is certain of the two being one document.
func (w *world) answers(same, certain bool, numbers ...string) {
	w.t.Helper()
	const scan = `{"signed":false,"stamped":false,"handwritten":false,"cut":"no"}`
	said, err := json.Marshal(map[string]any{"same_document": same, "certainly_same": certain, "first": json.RawMessage(scan), "second": json.RawMessage(scan),
		"sharper": "same", "better": "same", "numbers": append([]string{}, numbers...), "differences": []any{}})
	if err != nil {
		w.t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": string(said)}}})
	if err != nil {
		w.t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { _, _ = rw.Write(body) }))
	w.t.Cleanup(srv.Close)
	client := ai.New(ai.Anthropic, "test-key-not-real", ai.WithBaseURL(srv.URL))
	w.s.Ask = func(_ context.Context, _ int, call func(*ai.Client, string) (ai.Usage, error)) error {
		w.calls.Add(1)
		_, err := call(client, "a-model")
		return err
	}
}

// misprinted is the guarantee with one digit of its total changed.
var misprinted = strings.Replace(guarantee, "1480.00", "1430.00", 1)

var toldApart = map[string]struct {
	same    bool
	numbers []string
}{
	"a number that really differs": {true, []string{"real"}},
	"another document":             {false, []string{"misread"}},
}

func TestTwoPapersToldApartAreNotAskedAbout(t *testing.T) {
	t.Parallel()
	for name, c := range toldApart {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := open(t)
			w.first(1, guarantee)
			w.paper(2, "processing", misprinted)
			w.sees(c.same, c.numbers...)
			if w.arrived(2) {
				t.Fatal("held")
			}
			w.want("pairs", w.pairs(), "1-2:2 gone")
			w.want("paper", w.shown(2), "0|processing|classifying")
			w.want("jobs", w.jobs(2), "classify queued")
			w.want("what was seen", w.get(`SELECT json_extract(look, '$.judged') FROM copy_pairs`), "1")

			w.s.Upgrade(context.Background())
			w.s.round(context.Background())
			w.want("pairs", w.pairs(), "1-2:2 gone")
			w.paid(1)
		})
	}
}

func TestTwoFiledPapersToldApartStayAsTheyAre(t *testing.T) {
	t.Parallel()
	for name, c := range toldApart {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := open(t)
			w.filed(1, guarantee)
			w.filed(2, misprinted)
			w.sees(c.same, c.numbers...)
			w.s.Upgrade(context.Background())
			w.s.round(context.Background())
			w.s.round(context.Background())
			w.want("pairs", w.pairs(), "1-2:2 gone")
			w.want("paper", w.shown(2), "0|ready|")
			w.paid(1)
		})
	}
}

func TestANumberThatCannotBeToldIsStillAskedAbout(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.first(1, guarantee)
	w.paper(2, "processing", misprinted)
	w.sees(true, "unsure")
	if !w.arrived(2) {
		t.Fatal("not held")
	}
	w.want("pairs", w.pairs(), "1-2:2 open")
	w.want("suggestion", w.get(`SELECT json_extract(look, '$.numbers') || ' ' || json_extract(look, '$.suggest') FROM copy_pairs`), "real both")
}

func TestAPaperNeverFiledBeforeIsCheckedAtALaterStartOnceItIs(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.filed(1, guarantee)
	w.paper(2, "needs_look", guarantee)
	w.exec(`INSERT INTO copy_check_due (document_id) VALUES (2)`)
	w.s.Upgrade(context.Background())
	w.want("pairs", w.pairs(), "")

	// Filed by hand, with no job that would have met the check.
	w.exec(`UPDATE documents SET status = 'ready' WHERE id = 2`)
	w.s.Upgrade(context.Background())
	w.want("pairs", w.pairs(), "1-2:2 finding")
	w.want("still due", w.get(`SELECT COUNT(*) FROM copy_check_due`), "0")
}

func TestTwoShortDownloadsOfOnePDFFromBeforeAreAskedAbout(t *testing.T) {
	t.Parallel()
	w := open(t)
	const ticket = "Admit one. Row C, seat 14."
	for id := 1; id <= 6; id++ {
		w.filed(id, ticket)
	}
	w.exec(`UPDATE documents SET stamp_sha = ? WHERE id IN (1, 2)`, "1:same")
	// No second hash says nothing, and neither does its absence.
	w.exec(`UPDATE documents SET stamp_sha = ? WHERE id IN (3, 4)`, stamps.None)
	// One in the Trash is asked about no more than any other.
	w.exec(`UPDATE documents SET stamp_sha = ?, trashed_at = iif(id = 5, 1, NULL) WHERE id IN (5, 6)`, "1:other")
	w.s.Upgrade(context.Background())
	w.want("pairs", w.pairs(), "1-2:2 finding")
}

// keeps lets the service keep a scan, as the app does.
func (w *world) keeps() {
	st := store.New(w.s.DB)
	archive := authz.Principal{AllCollections: true, Perms: authz.View | authz.Edit | authz.Trash}
	w.s.Keep = func(ctx context.Context, pair int64, keep string) (bool, error) {
		return st.KeepScan(ctx, archive, pair, keep)
	}
}

// choice is the pair, what Archive has left to try of it, and the papers in the Trash.
func (w *world) choice() string {
	return w.get(`SELECT state || ' ' || COALESCE(answer, '-') || ' ' || untried || ' trashed ' ||
		COALESCE((SELECT group_concat(id ORDER BY id) FROM documents WHERE trashed_at IS NOT NULL), '-') FROM copy_pairs`)
}

func (w *world) rounds() {
	w.t.Helper()
	w.s.round(context.Background())
	w.s.round(context.Background())
}

// second is a filed paper and a second scan of it that waits.
func (w *world) second(text string) {
	w.t.Helper()
	w.first(1, guarantee)
	w.paper(2, "processing", text)
	if !w.arrived(2) {
		w.t.Fatal("not held")
	}
}

func TestANewPairIsDecidedAtTheNextRound(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		certain bool
		numbers []string
		text    string
		want    string
	}{
		"certainly the same":    {true, nil, guarantee, "answered old 0 trashed 2"},
		"not certain":           {false, nil, guarantee, "open - 0 trashed -"},
		"a number read wrongly": {true, []string{"misread"}, misprinted, "open - 0 trashed -"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := open(t)
			w.keeps()
			w.answers(true, c.certain, c.numbers...)
			w.second(c.text)
			w.want("before the round", w.choice(), "open - 1 trashed -")
			w.rounds()
			w.want("pair", w.choice(), c.want)
			w.paid(1)
		})
	}
}

func TestWithoutAKeeperNoScanIsDropped(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.answers(true, true)
	w.second(guarantee)
	w.rounds()
	w.want("pair", w.choice(), "open - 1 trashed -")
}

// openAtTheUpdate is a pair asked about before Archive chose, with no suggestion.
func openAtTheUpdate(t *testing.T) *world {
	t.Helper()
	w := open(t)
	w.second(guarantee)
	w.exec(`UPDATE copy_pairs SET untried = 2`)
	w.calls.Store(0)
	w.keeps()
	return w
}

func TestAPairOpenAtTheUpdateIsLookedAtOnceMore(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ai     func(w *world)
		want   string
		judged string // of the look that is kept
	}{
		"it qualifies":            {func(w *world) { w.answers(true, true) }, "answered old 0 trashed 2", "1"},
		"it does not":             {func(w *world) { w.answers(true, false) }, "open - 0 trashed -", "1"},
		"now told to be two":      {func(w *world) { w.answers(false, true) }, "open - 0 trashed -", "0"},
		"no AI to be had":         {func(*world) {}, "open - 0 trashed -", "0"},
		"a file cannot be drawn":  {func(w *world) { w.exec(`UPDATE documents SET sha256 = ? WHERE id = 1`, strings.Repeat("ab", 32)) }, "open - 0 trashed -", "0"},
		"one of them is read now": {func(w *world) { w.exec(`UPDATE documents SET status = 'processing' WHERE id = 1`) }, "open - 2 trashed -", "0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := openAtTheUpdate(t)
			c.ai(w)
			w.rounds()
			w.want("pair", w.choice(), c.want)
			w.want("look kept", w.get(`SELECT json_extract(look, '$.judged') FROM copy_pairs`), c.judged)
			if w.calls.Load() > 1 {
				t.Errorf("%d looks", w.calls.Load())
			}
		})
	}
}

func TestAPairThatMayNoLongerBeAskedIsNotLookedAtAgain(t *testing.T) {
	t.Parallel()
	w := openAtTheUpdate(t)
	w.exec(`UPDATE documents SET collection_id = 2, owner_id = ? WHERE id = 2`, kim)
	w.exec(`UPDATE documents SET owner_id = ? WHERE id = 1`, alex)
	w.exec(`DELETE FROM group_members`)
	// Without the sweep of a round, which would take the pair away first.
	w.s.choose(context.Background())
	w.paid(0)
	w.want("pair", w.choice(), "gone - 2 trashed -")
}

// full makes every later write to a pair fail, as a full disk would.
func (w *world) full() {
	w.exec(`CREATE TRIGGER full BEFORE UPDATE ON copy_pairs BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
}

func TestALookThatCannotBeSavedIsNotPaidForAgain(t *testing.T) {
	t.Parallel()
	for name, world := range map[string]func(*testing.T) *world{
		"a new pair":             stopped,
		"one open at the update": openAtTheUpdate,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := world(t)
			w.answers(true, true)
			// The disk fills while the AI is asked.
			w.during = sync.OnceFunc(w.full)
			ask := w.s.Ask
			w.s.Ask = func(ctx context.Context, n int, call func(*ai.Client, string) (ai.Usage, error)) error {
				w.during()
				return ask(ctx, n, call)
			}
			w.rounds()
			w.rounds()
			w.paid(1)
		})
	}
}

func TestAFreshLookLeavesAChoiceThatPassedToAPerson(t *testing.T) {
	t.Parallel()
	w := openAtTheUpdate(t)
	w.answers(true, true)
	ask := w.s.Ask
	w.s.Ask = func(ctx context.Context, n int, call func(*ai.Client, string) (ai.Usage, error)) error {
		// As when a scan goes to the Trash and comes back during the look.
		w.exec(`UPDATE copy_pairs SET untried = 0`)
		return ask(ctx, n, call)
	}
	w.rounds()
	w.want("pair", w.choice(), "open - 0 trashed -")
}

func TestAFreshLookIsPaidForOnceThoughTheChoiceWaits(t *testing.T) {
	t.Parallel()
	w := openAtTheUpdate(t)
	w.answers(true, true)
	w.s.Keep = func(context.Context, int64, string) (bool, error) { return true, nil }
	w.rounds()
	w.want("pair", w.choice(), "open - 1 trashed -")
	w.paid(1)
}

func TestAStopDuringTheFreshLookLeavesItToBeMade(t *testing.T) {
	t.Parallel()
	w := openAtTheUpdate(t)
	ctx, stop := context.WithCancel(context.Background())
	w.during = stop
	w.s.round(ctx)
	w.want("pair", w.choice(), "open - 2 trashed -")
	w.paid(1)
}

func TestTwoPapersWithTooLittleTextToCompareAreNotDecided(t *testing.T) {
	t.Parallel()
	w := open(t)
	w.keeps()
	w.answers(true, true)
	w.filed(1, "Admit one. Row C, seat 14.")
	w.filed(2, "Admit one. Row D, seat 2.")
	w.exec(`UPDATE documents SET stamp_sha = '1:same'`)
	w.s.Upgrade(context.Background())
	w.rounds()
	w.want("pair", w.choice(), "open - 0 trashed -")
	w.paid(1)
}
