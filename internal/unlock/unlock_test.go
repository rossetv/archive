package unlock

import (
	"bytes"
	"compress/zlib"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/pdf/pdftest"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/store"
)

var engineOfAll *pdf.Engine

func TestMain(m *testing.M) {
	engineOfAll = pdf.New()
	code := m.Run()
	_ = engineOfAll.Close()
	os.Exit(code)
}

var (
	alex  = authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Edit}
	sam   = authz.Principal{UserID: 2, Collections: []int64{2}, Perms: authz.View | authz.Edit}
	robin = authz.Principal{UserID: 3, Collections: []int64{1}, Perms: authz.View}
)

type env struct {
	*testing.T
	s     *Service
	db    *db.DB
	woken atomic.Int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	sec, err := secrets.New(ctx, d, secrets.Key{1})
	if err != nil {
		t.Fatal(err)
	}
	fs := files.New(t.TempDir())
	e := &env{T: t, db: d}
	e.s = &Service{DB: d, Files: fs, PDF: engineOfAll, Secrets: sec,
		Ingest: &ingest.Service{DB: d, Files: fs}, Store: store.New(d), Now: time.Now, Life: ctx,
		Wake: func() { e.woken.Add(1) }, answerWait: time.Hour, // no try is left running unless a test says so
		ReadAfresh: func(ctx context.Context, tx *sql.Tx, id int64) error {
			for _, q := range []string{
				`DELETE FROM jobs WHERE document_id = ?1 AND state = 'queued'`,
				`UPDATE documents SET status = 'processing', reason = '' WHERE id = ?1`,
				`INSERT INTO jobs (document_id, kind, payload, created_at, updated_at) VALUES (?1, 'extract', '{}', 1, 1)`,
			} {
				if _, err := tx.ExecContext(ctx, q, id); err != nil {
					return err
				}
			}
			return nil
		}}
	t.Cleanup(e.s.Wait)
	e.exec(`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 1),
		(2, 'sam@example.com', 'Sam', 1), (3, 'robin@example.com', 'Robin', 1)`)
	e.exec(`INSERT INTO collections (id, name) VALUES (1, 'Household'), (2, 'Sam private')`)
	e.exec(`INSERT INTO senders (id, name) VALUES (10, 'Acme Energy'), (11, 'Birch Bank')`)
	for _, p := range []authz.Principal{alex, sam, robin} {
		e.exec(`INSERT INTO groups (id, name, perms) VALUES (?1, 'Group ' || ?1, ?2)`, p.UserID, p.Perms)
		e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (?1, ?1)`, p.UserID)
		e.exec(`INSERT INTO group_collections (group_id, collection_id) VALUES (?, ?)`, p.UserID, p.Collections[0])
	}
	return e
}

func (e *env) exec(q string, args ...any) {
	e.Helper()
	if _, err := e.db.W.Exec(q, args...); err != nil {
		e.Fatalf("%s: %v", q, err)
	}
}

func (e *env) str(q string, args ...any) (s string) {
	e.Helper()
	if err := e.db.R.QueryRow(q, args...).Scan(&s); err != nil {
		e.Fatalf("%s: %v", q, err)
	}
	return s
}

// paper adds a paper waiting for its password, in the owner's usual collection.
func (e *env) paper(owner int64, data []byte) int64 {
	e.Helper()
	sha, size, err := e.s.Files.Put(context.Background(), bytes.NewReader(data), 1<<22)
	if err != nil {
		e.Fatal(err)
	}
	coll := 1
	if owner == sam.UserID {
		coll = 2
	}
	res, err := e.db.W.Exec(`INSERT INTO documents (collection_id, owner_id, title, doc_date, status, step, reason, filename,
			mime, sha256, size, pages, source, source_detail, created_at, updated_at)
		VALUES (?, ?, 'Typed title', '2026-03-04', 'needs_look', 'text', ?, 'payslip.pdf', 'application/pdf', ?, ?, 0, 'upload', '', 1, 1)`,
		coll, owner, store.ReasonLocked, sha, size)
	if err != nil {
		e.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// arriving is paper as it is while it is first read.
func (e *env) arriving(owner int64, data []byte) int64 {
	e.Helper()
	id := e.paper(owner, data)
	e.exec(`UPDATE documents SET status = 'processing', reason = '' WHERE id = ?`, id)
	return id
}

// state is what an unlock changes of a paper.
func (e *env) state(id int64) string {
	e.Helper()
	return e.str(`SELECT sha256 || '|' || size || '|' || status || '|' || reason FROM documents WHERE id = ?`, id)
}

func (e *env) passwords() string {
	e.Helper()
	return e.str(`SELECT COUNT(*) || '/' || COALESCE(SUM(opened), 0) FROM pdf_passwords`)
}

func (e *env) try(p authz.Principal, id int64, password string) api.UnlockResponse {
	e.Helper()
	r, err := e.s.Try(context.Background(), p, id, password)
	if err != nil {
		e.Fatal(err)
	}
	return r
}

// remember has owner type password on a paper of their own.
func (e *env) remember(p authz.Principal, password string) {
	e.Helper()
	r := e.try(p, e.paper(p.UserID, pdftest.Locked(password, fmt.Sprint("first of ", p.UserID))), password)
	if !r.Unlocked {
		e.Fatalf("not unlocked: %+v", r)
	}
}

// stored reports whether the paper's file is there, and opens without a password.
func (e *env) stored(id int64) (locked bool) {
	e.Helper()
	path, err := e.s.Files.Path(e.str(`SELECT sha256 FROM documents WHERE id = ?`, id))
	if err != nil {
		e.Fatal(err)
	}
	doc, err := engineOfAll.Open(context.Background(), path)
	if errors.Is(err, pdf.ErrEncrypted) {
		return true
	}
	if err != nil {
		e.Fatal(err)
	}
	_ = doc.Close(context.Background())
	return false
}

// fake is the engine but for what it is given: unlock stands in where a locked
// file is copied, not where that copy is.
type fake struct {
	*pdf.Engine
	unlock func(ctx context.Context, path, password string, w io.Writer) (int, error)
	looks  func(ctx context.Context, path, password string) ([]pdf.Look, error)
}

func (f fake) Unlock(ctx context.Context, path, password string, w io.Writer) (int, error) {
	if f.unlock != nil && password != "" {
		return f.unlock(ctx, path, password, w)
	}
	return f.Engine.Unlock(ctx, path, password, w)
}

func (f fake) Looks(ctx context.Context, path, password string) ([]pdf.Look, error) {
	if f.looks != nil {
		return f.looks(ctx, path, password)
	}
	return f.Engine.Looks(ctx, path, password)
}

// copyOfOther makes the engine's copy that of another locked file.
func copyOfOther(t *testing.T, other []byte) fake {
	path := filepath.Join(t.TempDir(), "other.pdf")
	if err := os.WriteFile(path, other, 0o600); err != nil {
		t.Fatal(err)
	}
	return fake{Engine: engineOfAll, unlock: func(ctx context.Context, _, password string, w io.Writer) (int, error) {
		return engineOfAll.Unlock(ctx, path, password, w)
	}}
}

// drawing is a locked page showing what content draws.
func drawing(content string) []byte {
	return pdftest.Lock(pdftest.RC4, "heron", page(content))
}

// page is the objects of a PDF of one page showing what content draws.
func page(content string) []string {
	return []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 5 0 R /Resources << /Font << /F1 3 0 R >> >> >>",
		pdftest.Stream("", content),
	}
}

// unpacked is a PDF followed by what its packed streams hold.
func unpacked(data []byte) []byte {
	all := slices.Clone(data)
	for _, part := range bytes.Split(data, []byte("stream\r\n"))[1:] {
		if r, err := zlib.NewReader(bytes.NewReader(part)); err == nil {
			plain, _ := io.ReadAll(r)
			all = append(all, plain...)
		}
	}
	return all
}

func TestAnUnlockedPaperHoldsNothingOfItsOldLock(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	value := regexp.MustCompile(`/(?:O|U|OE|UE|Perms) <([0-9a-f]+)>`)
	type paper struct {
		name string
		id   int64
		lock [][]byte
	}
	var papers []paper
	for _, c := range []pdftest.Cipher{pdftest.RC4Short, pdftest.RC4, pdftest.AES128, pdftest.AES256} {
		for _, l := range []pdftest.Layout{pdftest.Table, pdftest.TableInline, pdftest.Streams, pdftest.StreamsInline} {
			p := paper{name: fmt.Sprintf("cipher %d, layout %d", c, l)}
			data := pdftest.LockAs(l, c, "heron", page(fmt.Sprintf("BT /F1 18 Tf 50 700 Td (%s) Tj ET", p.name)))
			for _, m := range value.FindAllSubmatch(data, -1) {
				plain, err := hex.DecodeString(string(m[1]))
				if err != nil {
					t.Fatal(err)
				}
				p.lock = append(p.lock, m[1], plain)
			}
			if len(p.lock) < 4 {
				t.Fatalf("%s: no lock to look for", p.name)
			}
			p.id = e.paper(alex.UserID, data)
			papers = append(papers, p)
		}
	}
	if r := e.try(alex, papers[0].id, "heron"); len(r.Opened) != len(papers) {
		t.Fatalf("answer %+v", r)
	}
	for _, p := range papers {
		path, err := e.s.Files.Path(e.str(`SELECT sha256 FROM documents WHERE id = ?`, p.id))
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		all := unpacked(data)
		if !bytes.Contains(all, []byte(p.name)) {
			t.Errorf("%s: its streams were not unpacked", p.name)
		}
		lower := bytes.ToLower(all)
		for _, v := range p.lock {
			if bytes.Contains(all, v) || bytes.Contains(lower, v) {
				t.Errorf("%s: the file holds %.20q", p.name, v)
			}
		}
		// pdfium garbles the values of a lock inside a cross-reference stream.
		if bytes.Contains(all, []byte("/Encrypt")) || bytes.Contains(all, []byte("/Standard")) {
			t.Errorf("%s: the file holds a lock", p.name)
		}
	}
}

func TestACopyThatIsNotTheSameChangesNothing(t *testing.T) {
	t.Parallel()
	const words = "BT /F1 18 Tf 50 700 Td (payslip) Tj ET"
	two := pdftest.Locked("heron", "page one", "page two")
	for name, c := range map[string]struct {
		paper  []byte
		engine func(t *testing.T) fake
	}{
		"a page fewer": {two, func(t *testing.T) fake { return copyOfOther(t, pdftest.Locked("heron", "page one")) }},
		"a page's text missing": {two, func(t *testing.T) fake {
			return copyOfOther(t, pdftest.Locked("heron", "page one", "page"))
		}},
		"a page's picture missing": {drawing(words + " 50 50 200 200 re f"), func(t *testing.T) fake { return copyOfOther(t, drawing(words)) }},
		"does not open": {two, func(*testing.T) fake {
			return fake{Engine: engineOfAll, unlock: func(_ context.Context, _, _ string, w io.Writer) (int, error) {
				_, err := io.WriteString(w, "%PDF-1.7\nnothing of a file")
				return 2, err
			}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			id := e.paper(alex.UserID, c.paper)
			before := e.state(id)
			e.s.engine = c.engine(t)
			r := e.try(alex, id, "heron")
			if r.Unlocked || r.Stuck != 1 || !r.ThisStuck || r.Left != 1 || len(r.Opened) != 0 {
				t.Errorf("answer %+v", r)
			}
			if got := e.state(id); got != before {
				t.Errorf("paper is %q, was %q", got, before)
			}
			if got := e.passwords(); got != "0/0" || !e.stored(id) {
				t.Errorf("passwords %s", got)
			}
		})
	}
}

func TestAFailureOnTheWayChangesNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		inject func(t *testing.T, e *env)
		want   error
	}{
		"a full disk": {func(_ *testing.T, e *env) {
			e.s.Files.FreeSpace = func(string) (uint64, error) { return 0, nil }
		}, files.ErrNoSpace},
		"a disk that fills after the first copy": {func(_ *testing.T, e *env) {
			free := e.s.Files.FreeSpace
			var asked atomic.Int64
			e.s.Files.FreeSpace = func(dir string) (uint64, error) {
				if asked.Add(1) > 1 {
					return 0, nil
				}
				return free(dir)
			}
		}, files.ErrNoSpace},
		"a stop once the copy is stored": {func(_ *testing.T, e *env) {
			life, stop := context.WithCancel(context.Background())
			e.s.Life = life
			e.s.engine = fake{Engine: engineOfAll, looks: func(ctx context.Context, path, password string) ([]pdf.Look, error) {
				looks, err := engineOfAll.Looks(ctx, path, password)
				if password == "" {
					stop()
				}
				return looks, err
			}}
		}, store.ErrInvalid},
		"the reading cannot be queued": {func(_ *testing.T, e *env) {
			e.s.ReadAfresh = func(context.Context, *sql.Tx, int64) error { return os.ErrDeadlineExceeded }
		}, os.ErrDeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			id := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
			before := e.state(id)
			c.inject(t, e)
			if _, err := e.s.Try(context.Background(), alex, id, "heron"); !errors.Is(err, c.want) {
				t.Errorf("err %v, want %v", err, c.want)
			}
			if got := e.state(id); got != before {
				t.Errorf("paper is %q, was %q", got, before)
			}
			if got := e.passwords(); got != "0/0" || !e.stored(id) {
				t.Errorf("passwords %s", got)
			}
		})
	}
}

func TestOnePasswordOpensAPileAndTheRestWait(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var payslips, statements []int64
	for i := range 24 {
		payslips = append(payslips, e.paper(alex.UserID, pdftest.Locked("heron", fmt.Sprint("payslip ", i))))
	}
	for i := range 2 {
		statements = append(statements, e.paper(alex.UserID, pdftest.Locked("tide", fmt.Sprint("statement ", i))))
	}
	locked := e.str(`SELECT sha256 FROM documents WHERE id = ?`, payslips[3])

	r := e.try(alex, payslips[3], "heron")
	if !r.Unlocked || len(r.Opened) != 24 || r.Opened[0] != payslips[3] || r.Left != 2 || r.Stuck != 0 || r.ThisStuck {
		t.Fatalf("answer %+v", r)
	}
	got := e.str(`SELECT status || '|' || title || '|' || doc_date || '|' || (SELECT COUNT(*) FROM jobs WHERE document_id = d.id)
		|| '|' || (stamp_sha IS NOT NULL) || '|' || (size > 0) FROM documents d WHERE id = ?`, payslips[3])
	if got != "processing|Typed title|2026-03-04|1|1|1" || e.stored(payslips[3]) {
		t.Errorf("paper is %q", got)
	}
	if got := e.str(`SELECT locked_sha FROM unlocked_papers WHERE document_id = ?`, payslips[3]); got != locked {
		t.Errorf("locked file kept as %s, was %s", got, locked)
	}
	if got := e.passwords(); got != "1/24" || e.woken.Load() != 1 {
		t.Errorf("passwords %s, woken %d", got, e.woken.Load())
	}

	before := e.state(statements[0])
	r = e.try(alex, statements[0], "heron")
	if r.Unlocked || len(r.Opened) != 0 || r.Left != 2 || e.state(statements[0]) != before {
		t.Errorf("the other password: %+v", r)
	}
	if r = e.try(alex, statements[0], "tide"); len(r.Opened) != 2 || r.Left != 0 {
		t.Errorf("its own password: %+v", r)
	}
}

func TestAPasswordRightForOthersOnlyOpensThemAndIsOneEntry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	shown := e.paper(alex.UserID, pdftest.Locked("tide", "statement"))
	other := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
	r := e.try(alex, shown, "heron")
	if r.Unlocked || !slices.Equal(r.Opened, []int64{other}) || r.Left != 1 {
		t.Errorf("answer %+v", r)
	}
	later := e.paper(alex.UserID, pdftest.Locked("heron", "next month"))
	e.try(alex, later, "heron")
	if got := e.passwords(); got != "1/2" {
		t.Errorf("passwords %s", got)
	}
}

func TestAPaperThatFailedIsNotAnsweredAsHavingAnotherPassword(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		inject func(e *env, this, other int64)
		want   api.UnlockResponse // Opened aside
		opened int
	}{
		"the disk fills after this one": {func(e *env, _, _ int64) {
			var asked atomic.Int64
			e.s.Files.FreeSpace = func(string) (uint64, error) {
				if asked.Add(1) > 2 { // a paper is copied twice
					return 0, nil
				}
				return 1 << 40, nil
			}
		}, api.UnlockResponse{Unlocked: true, Left: 3, Stuck: 2}, 1},
		"a job of this one runs": {func(e *env, this, _ int64) {
			e.exec(`INSERT INTO jobs (document_id, kind, state, payload, created_at, updated_at) VALUES (?, 'extract', 'running', '{}', 1, 1)`, this)
		}, api.UnlockResponse{Left: 2, Stuck: 1, ThisFailed: true}, 2},
		// Still counted, or the other that failed would be taken for this one.
		"this one goes to the Trash and another fails": {func(e *env, this, other int64) {
			e.exec(`INSERT INTO jobs (document_id, kind, state, payload, created_at, updated_at) VALUES (?, 'extract', 'running', '{}', 1, 1)`, other)
			e.s.engine = fake{Engine: engineOfAll, looks: func(ctx context.Context, path, password string) ([]pdf.Look, error) {
				e.exec(`UPDATE documents SET trashed_at = 5 WHERE id = ?`, this)
				return engineOfAll.Looks(ctx, path, password)
			}}
		}, api.UnlockResponse{Left: 3, Stuck: 2, ThisFailed: true}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.s.runningWait = time.Millisecond
			this := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
			other := e.paper(alex.UserID, pdftest.Locked("heron", "payslip 2"))
			e.paper(alex.UserID, pdftest.Locked("heron", "payslip 3"))
			e.paper(alex.UserID, pdftest.Locked("tide", "statement"))
			c.inject(e, this, other)
			r := e.try(alex, this, "heron")
			if len(r.Opened) != c.opened || r.Unlocked != c.want.Unlocked || r.Left != c.want.Left || r.Stuck != c.want.Stuck ||
				r.ThisStuck != c.want.ThisStuck || r.ThisFailed != c.want.ThisFailed {
				t.Errorf("answer %+v, want %d opened and %+v", r, c.opened, c.want)
			}
		})
	}
}

func TestATryCutOffTellsWhatItOpened(t *testing.T) {
	t.Parallel()
	for name, cut := range map[string]func(e *env, stop func()){
		"the program stops":      func(_ *env, stop func()) { stop() },
		"the person is disabled": func(e *env, _ func()) { e.exec(`UPDATE users SET disabled = 1 WHERE id = 1`) },
		"the person may only look": func(e *env, _ func()) {
			e.exec(`UPDATE groups SET perms = ? WHERE id = 1`, authz.View)
		},
		"the database fails": func(e *env, _ func()) { e.exec(`ALTER TABLE group_members RENAME TO gone`) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			life, stop := context.WithCancel(context.Background())
			t.Cleanup(stop)
			e.s.Life = life
			this := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
			other := e.paper(alex.UserID, pdftest.Locked("heron", "payslip 2"))
			e.paper(alex.UserID, pdftest.Locked("heron", "payslip 3"))
			e.paper(sam.UserID, pdftest.Locked("heron", "Sam's payslip"))
			before := e.state(other)
			var copies atomic.Int64
			e.s.engine = fake{Engine: engineOfAll, unlock: func(ctx context.Context, path, password string, w io.Writer) (int, error) {
				if copies.Add(1) == 2 {
					cut(e, stop)
				}
				return engineOfAll.Unlock(ctx, path, password, w)
			}}
			r := e.try(alex, this, "heron")
			if !r.Unlocked || !slices.Equal(r.Opened, []int64{this}) || r.Left != 2 || r.Stuck != 2 || r.ThisStuck || r.ThisFailed {
				t.Errorf("answer %+v", r)
			}
			if e.state(other) != before || e.passwords() != "1/1" {
				t.Errorf("another paper changed, passwords %s", e.passwords())
			}
		})
	}
}

// stopsOnceOpened is a life that ends as soon as a paper is saved unlocked.
type stopsOnceOpened struct {
	context.Context
	e      *env
	mu     sync.Mutex
	opened bool
}

// database/sql asks this also from goroutines nothing waits for, so once a
// paper is seen saved it must not read the database again.
func (c *stopsOnceOpened) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.opened = c.opened || c.e.str(`SELECT COUNT(*) FROM unlocked_papers`) != "0"
	if c.opened {
		return context.Canceled
	}
	return nil
}

func TestAPaperSavedAsTheProgramStopsIsToldAsOpened(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	life := &stopsOnceOpened{Context: context.Background(), e: e}
	e.s.Life = life
	id := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
	if r := e.try(alex, id, "heron"); !r.Unlocked || r.Left != 0 {
		t.Errorf("answer %+v", r)
	}
	// Asked here, while the database is open, whether or not anything else did.
	if life.Err() == nil {
		t.Error("the life has not ended")
	}
}

func TestAWrongPasswordRemembersNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
	before := e.state(id)
	r := e.try(alex, id, "tide")
	if r.Unlocked || r.Left != 1 || r.Stuck != 0 || r.Opened == nil {
		t.Errorf("answer %+v", r)
	}
	if e.state(id) != before || e.passwords() != "0/0" {
		t.Errorf("paper %q, passwords %s", e.state(id), e.passwords())
	}
}

func TestATryStaysWithinWhatThePersonMayEdit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	mine := e.paper(sam.UserID, pdftest.Locked("heron", "Sam's payslip"))
	theirs := e.paper(alex.UserID, pdftest.Locked("heron", "Alex's payslip"))
	robins := e.paper(robin.UserID, pdftest.Locked("heron", "Robin's payslip"))
	before := e.state(theirs) + e.state(robins)

	r := e.try(sam, mine, "heron")
	if !slices.Equal(r.Opened, []int64{mine}) || r.Left != 0 || r.Stuck != 0 {
		t.Errorf("Sam: %+v", r)
	}
	if _, err := e.s.Try(context.Background(), sam, theirs, "heron"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Sam on Alex's paper: %v", err)
	}
	if _, err := e.s.Try(context.Background(), robin, robins, "heron"); !errors.Is(err, store.ErrForbidden) {
		t.Errorf("Robin on a paper of their own: %v", err)
	}
	if e.state(theirs)+e.state(robins) != before {
		t.Error("a paper out of reach changed")
	}
}

func TestATryIsHeldToTheRightsThePersonHasByThen(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change string
		want   error
	}{
		"disabled":              {`UPDATE users SET disabled = 1 WHERE id = 1`, store.ErrForbidden},
		"may only look":         {fmt.Sprintf(`UPDATE groups SET perms = %d WHERE id = 1`, authz.View), store.ErrForbidden},
		"out of the collection": {`DELETE FROM group_collections WHERE group_id = 1`, store.ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.remember(alex, "heron")
			this := e.paper(robin.UserID, pdftest.Locked("heron", "payslip"))
			other := e.paper(robin.UserID, pdftest.Locked("heron", "payslip 2"))
			before := e.state(this) + e.state(other)
			var copies atomic.Int64
			e.s.engine = fake{Engine: engineOfAll, unlock: func(ctx context.Context, path, password string, w io.Writer) (int, error) {
				copies.Add(1)
				e.exec(c.change)
				return engineOfAll.Unlock(ctx, path, password, w)
			}}
			if _, err := e.s.Try(context.Background(), alex, this, "heron"); !errors.Is(err, c.want) {
				t.Errorf("err %v, want %v", err, c.want)
			}
			if e.state(this)+e.state(other) != before || e.passwords() != "1/1" {
				t.Errorf("a paper changed, passwords %s", e.passwords())
			}
			if copies.Load() != 1 {
				t.Errorf("it went on to %d papers", copies.Load())
			}
		})
	}
}

func TestWhatCannotBeTriedIsRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
	binned := e.paper(alex.UserID, pdftest.Locked("heron", "binned"))
	e.exec(`UPDATE documents SET trashed_at = 5 WHERE id = ?`, binned)

	refused := func(id int64, password, want string) {
		t.Helper()
		_, err := e.s.Try(context.Background(), alex, id, password)
		if !errors.Is(err, store.ErrInvalid) || !strings.HasSuffix(err.Error(), ": "+want) {
			t.Errorf("err %v, want %q", err, want)
		}
	}
	refused(id, "", "Type the password")
	if _, err := e.s.Try(context.Background(), alex, binned, "heron"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("in the Trash: %v", err)
	}
	e.s.engine = fake{Engine: engineOfAll, unlock: func(context.Context, string, string, io.Writer) (int, error) {
		return 0, pdf.ErrInvalid
	}}
	refused(id, "heron", "No password opens this file. Its lock is of another kind")
	e.s.engine = fake{Engine: engineOfAll, looks: func(ctx context.Context, path, password string) ([]pdf.Look, error) {
		e.exec(`UPDATE documents SET trashed_at = 5 WHERE id = ?`, id)
		return engineOfAll.Looks(ctx, path, password)
	}}
	refused(id, "heron", "This paper changed while Archive tried the password. Open it again.")
	e.s.engine = nil
	e.exec(`UPDATE documents SET trashed_at = NULL`)
	if r := e.try(alex, binned, "heron"); len(r.Opened) != 2 {
		t.Errorf("put back: %+v", r)
	}
	refused(id, "heron", "This paper is no longer locked")
}

func TestAFailureThatMayPassIsTriedOnceMore(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
	var calls atomic.Int64
	failing := func(times int64) fake {
		calls.Store(0)
		return fake{Engine: engineOfAll, unlock: func(ctx context.Context, path, password string, w io.Writer) (int, error) {
			if calls.Add(1) <= times {
				return 0, pdf.ErrFailed
			}
			return engineOfAll.Unlock(ctx, path, password, w)
		}}
	}
	e.s.engine = failing(2)
	_, err := e.s.Try(context.Background(), alex, id, "heron")
	if err == nil || !strings.HasSuffix(err.Error(), "Archive could not read this file just now. Try again.") || calls.Load() != 2 {
		t.Errorf("after %d tries: %v", calls.Load(), err)
	}
	e.s.engine = failing(1)
	if r := e.try(alex, id, "heron"); !r.Unlocked {
		t.Errorf("answer %+v", r)
	}
}

func TestAPaperWithAJobRunningIsWaitedFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.s.runningWait = 100 * time.Millisecond
	id := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
	e.exec(`INSERT INTO jobs (document_id, kind, state, payload, created_at, updated_at) VALUES (?, 'extract', 'running', '{}', 1, 1)`, id)
	before := e.state(id)
	_, err := e.s.Try(context.Background(), alex, id, "heron")
	if !errors.Is(err, store.ErrInvalid) || !strings.HasSuffix(err.Error(), "Try again.") || e.state(id) != before {
		t.Errorf("while it runs: %v", err)
	}
	// One that starts while the copy is made stops the change too.
	e.exec(`UPDATE jobs SET state = 'done' WHERE document_id = ?`, id)
	e.s.engine = fake{Engine: engineOfAll, looks: func(ctx context.Context, path, password string) ([]pdf.Look, error) {
		e.exec(`UPDATE jobs SET state = 'running' WHERE document_id = ?`, id)
		return engineOfAll.Looks(ctx, path, password)
	}}
	if _, err := e.s.Try(context.Background(), alex, id, "heron"); !errors.Is(err, store.ErrInvalid) || e.state(id) != before {
		t.Errorf("started meanwhile: %v", err)
	}
	e.s.engine = nil
	e.s.runningWait = time.Minute
	e.s.answerWait = time.Millisecond
	r := e.try(alex, id, "heron")
	e.exec(`UPDATE jobs SET state = 'done' WHERE document_id = ?`, id)
	e.s.Wait()
	if got, err := e.s.Outcome(context.Background(), alex, r.Try); err != nil || !got.Unlocked {
		t.Errorf("once it ended: %+v %v", got, err)
	}
}

func TestALongTryIsAskedForAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	var later atomic.Int64
	e.s.Now = func() time.Time { return now.Add(time.Duration(later.Load())) }
	e.s.answerWait = time.Millisecond
	mine := e.paper(alex.UserID, pdftest.Locked("heron", "payslip"))
	theirs := e.paper(sam.UserID, pdftest.Locked("tide", "statement"))
	held := make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	e.s.engine = fake{Engine: engineOfAll, unlock: func(ctx context.Context, path, password string, w io.Writer) (int, error) {
		<-held
		return engineOfAll.Unlock(ctx, path, password, w)
	}}

	first := e.try(alex, mine, "heron")
	if first.Try == "" || first.Unlocked || first.Opened != nil {
		t.Fatalf("answer %+v", first)
	}
	if _, err := e.s.Try(ctx, alex, mine, "heron"); err == nil || !strings.HasSuffix(err.Error(), "Archive is still trying the last password") {
		t.Errorf("a second try: %v", err)
	}
	second := e.try(sam, theirs, "tide")
	if _, err := e.s.Outcome(ctx, sam, first.Try); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another's try: %v", err)
	}
	release()
	e.s.Wait()
	for p, key := range map[*authz.Principal]string{&alex: first.Try, &sam: second.Try} {
		if r, err := e.s.Outcome(ctx, *p, key); err != nil || !r.Unlocked || r.Try != "" {
			t.Errorf("outcome %+v %v", r, err)
		}
	}
	later.Store(int64(11 * time.Minute))
	if _, err := e.s.Outcome(ctx, alex, first.Try); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after it was forgotten: %v", err)
	}
}

func TestARememberedPasswordOpensItsOwnersArrivingPaperOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	e.remember(alex, "heron")
	sams := e.arriving(sam.UserID, pdftest.Locked("heron", "Sam's"))
	again := e.arriving(alex.UserID, pdftest.Locked("heron", "read again"))
	e.exec(`INSERT INTO history (document_id, at, field) VALUES (?, 1, 'reread')`, again)
	waiting := e.paper(alex.UserID, pdftest.Locked("heron", "waiting"))
	mailed := e.arriving(alex.UserID, pdftest.Locked("heron", "mailed"))
	e.exec(`UPDATE documents SET source = 'email', mail_proven = 1 WHERE id = ?`, mailed)
	unproven := e.arriving(alex.UserID, pdftest.Locked("heron", "mailed by anybody"))
	e.exec(`UPDATE documents SET source = 'email', verified_from = 'alex@example.com' WHERE id = ?`, unproven)
	for what, id := range map[string]int64{"another's": sams, "read again": again, "already waiting": waiting, "from an unproven mail": unproven} {
		before := e.state(id)
		if ok, err := e.s.Arrived(ctx, id); ok || err != nil || e.state(id) != before {
			t.Errorf("%s: opened %v, %v", what, ok, err)
		}
	}

	if ok, err := e.s.Arrived(ctx, mailed); !ok || err != nil {
		t.Errorf("from a proven mail: %v %v", ok, err)
	}
	got := e.str(`SELECT status || '|' || (SELECT COUNT(*) FROM jobs WHERE document_id = d.id) FROM documents d WHERE id = ?`, mailed)
	if got != "processing|0" || e.stored(mailed) || e.passwords() != "1/2" {
		t.Errorf("paper %q, passwords %s", got, e.passwords())
	}
}

func TestAnArrivingPaperThatGetsNoCopyStaysAsItIs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	e.remember(alex, "heron")
	id := e.arriving(alex.UserID, pdftest.Locked("heron", "payslip"))
	before := e.state(id)

	e.s.engine = copyOfOther(t, pdftest.Locked("heron", "something else"))
	if ok, err := e.s.Arrived(ctx, id); ok || err != nil {
		t.Errorf("a copy that is not the same: %v %v", ok, err)
	}
	e.s.engine = fake{Engine: engineOfAll, unlock: func(context.Context, string, string, io.Writer) (int, error) {
		return 0, pdf.ErrUnread
	}}
	if ok, err := e.s.Arrived(ctx, id); ok || !errors.Is(err, pdf.ErrUnread) {
		t.Errorf("a failure that may pass: %v %v", ok, err)
	}
	// Removed while the copy was made: it stays removed.
	e.s.engine = fake{Engine: engineOfAll, looks: func(ctx context.Context, path, password string) ([]pdf.Look, error) {
		e.exec(`DELETE FROM pdf_passwords`)
		return engineOfAll.Looks(ctx, path, password)
	}}
	if ok, err := e.s.Arrived(ctx, id); ok || err != nil {
		t.Errorf("a password removed meanwhile: %v %v", ok, err)
	}
	if e.state(id) != before || e.passwords() != "0/0" {
		t.Errorf("paper %q, passwords %s", e.state(id), e.passwords())
	}
}

// Not parallel: it reads what everything logs.
func TestNoPasswordReachesTheLogOrAnError(t *testing.T) {
	var logged bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(was) })
	const password = "quietly-made-up"
	ctx := context.Background()
	e := newEnv(t)

	said := []any{e.try(alex, e.paper(alex.UserID, pdftest.Locked(password, "opens")), password)}
	id := e.paper(alex.UserID, pdftest.Locked(password, "fails"))
	e.paper(alex.UserID, pdftest.Locked(password, "fails too"))
	for _, f := range []fake{
		copyOfOther(t, pdftest.Locked(password, "something else")),
		{Engine: engineOfAll, unlock: func(context.Context, string, string, io.Writer) (int, error) { return 0, pdf.ErrFailed }},
	} {
		e.s.engine = f
		r, err := e.s.Try(ctx, alex, id, password)
		said = append(said, r, fmt.Sprint(err))
		arrived := e.arriving(alex.UserID, pdftest.Locked(password, fmt.Sprint("arriving ", len(said))))
		_, err = e.s.Arrived(ctx, arrived)
		said = append(said, fmt.Sprint(err))
	}
	list, err := e.s.Passwords(ctx, alex)
	if err != nil {
		t.Fatal(err)
	}
	answers, err := json.Marshal(append(said, list))
	if err != nil {
		t.Fatal(err)
	}
	if logged.Len() == 0 {
		t.Fatal("nothing was logged, so this proves nothing")
	}
	if strings.Contains(logged.String(), password) || strings.Contains(string(answers), password) {
		t.Errorf("the password was told:\n%s\n%s", logged.String(), answers)
	}
}

func TestTheListIsNamedByWhatItsOwnerStillSees(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	var ids []int64
	for i := range 3 {
		ids = append(ids, e.paper(alex.UserID, pdftest.Locked("heron", fmt.Sprint("paper ", i))))
	}
	e.try(alex, ids[0], "heron")
	listed := func(want api.PDFPassword) api.PDFPassword {
		t.Helper()
		list, err := e.s.Passwords(ctx, alex)
		if err != nil || len(list) != 1 {
			t.Fatalf("list %+v %v", list, err)
		}
		got := list[0]
		if got.From != want.From || got.File != want.File || got.Opened != 3 || got.LastOpened == "" {
			t.Errorf("entry %+v, want %+v", got, want)
		}
		return got
	}
	listed(api.PDFPassword{File: "payslip.pdf"})
	e.exec(`UPDATE documents SET sender_id = CASE id WHEN ? THEN 11 ELSE 10 END`, ids[0])
	listed(api.PDFPassword{From: "Acme Energy and 1 more"})
	// Two move out of Alex's reach, with their sender.
	e.exec(`UPDATE documents SET collection_id = 2, owner_id = 2 WHERE sender_id = 10`)
	listed(api.PDFPassword{From: "Birch Bank"})
	e.exec(`UPDATE documents SET trashed_at = 5`)
	entry := listed(api.PDFPassword{})

	if list, err := e.s.Passwords(ctx, sam); err != nil || len(list) != 0 {
		t.Errorf("Sam's list %+v %v", list, err)
	}
	if err := e.s.Forget(ctx, sam, entry.ID); !errors.Is(err, store.ErrNotFound) || e.passwords() != "1/3" {
		t.Errorf("Sam forgets Alex's: %v", err)
	}
	if err := e.s.Forget(ctx, alex, entry.ID); err != nil || e.passwords() != "0/0" {
		t.Errorf("Alex forgets: %v", err)
	}
}
