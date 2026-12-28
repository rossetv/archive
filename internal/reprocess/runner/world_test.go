package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/reprocess"
)

const (
	model   = "claude-haiku-5-5"
	british = "Always write in British English"
	short   = "Keep titles short"
	// 100,000 tokens a document, which costs 5,150 millionths at half price.
	docBytes = 330_000
	perDoc   = 5_150
)

var (
	boss = authz.Principal{UserID: 1, Perms: authz.ManageSettings, AllCollections: true}
	noon = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
)

// made is a batch the fake provider holds.
type made struct {
	id        string
	docs      []int64
	ids       []string
	created   time.Time
	ended     bool
	cancelled bool
	deleted   bool
}

// provider is Anthropic's batch routes, in memory.
type provider struct {
	mu      sync.Mutex
	now     func() time.Time
	batches []*made
	hold    bool // batches stay in progress until end
	lose    bool // the next create is made and its reply lost
	tooMany int  // how many creates to refuse with 429
	most    int  // the most items a create takes, 0 for any
	room    int  // the most documents it takes on at once, 0 for any
	refuse  string
	failDel int
	models  []string
	input   int              // tokens a document costs
	errs    map[int64]string // the error type a document comes back with
	omit    map[int64]bool   // documents left out of the answers
	// on is run as a route is called: "create", "results" or "delete". A true
	// answer drops the connection.
	on      func(string) bool
	cancels int
	// unlisted keeps every batch out of the list, as one only just made may be.
	unlisted bool
}

func (s *provider) hook(name string) bool {
	s.mu.Lock()
	f := s.on
	s.mu.Unlock()
	return f != nil && f(name)
}

func (s *provider) find(id string) *made {
	for _, b := range s.batches {
		if b.id == id && !b.deleted {
			return b
		}
	}
	return nil
}

func (s *provider) json(b *made) map[string]any {
	status, results := "in_progress", ""
	if b.ended {
		status, results = "ended", "/results"
	}
	return map[string]any{"id": b.id, "processing_status": status, "created_at": b.created, "results_url": results,
		"request_counts": map[string]int{"processing": len(b.docs)}}
}

func refusal(w http.ResponseWriter, status int, kind, why string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"type": kind, "message": why}})
}

func (s *provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, "/v1/messages/batches")
	id, action, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	switch {
	case r.URL.Path == "/v1/models":
		data := []any{}
		for _, m := range s.models {
			data = append(data, map[string]string{"id": m})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	case r.Method == "POST" && path == "":
		s.create(w, body)
	case r.Method == "GET" && path == "":
		s.mu.Lock()
		defer s.mu.Unlock()
		data := []any{}
		for _, b := range slices.Backward(s.batches) {
			if !b.deleted && !s.unlisted {
				data = append(data, s.json(b))
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	case action == "results":
		if s.hook("results") {
			panic(http.ErrAbortHandler)
		}
		s.results(w, id)
	case r.Method == "DELETE":
		if s.hook("delete") {
			panic(http.ErrAbortHandler)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		b := s.find(id)
		switch {
		case b == nil:
			refusal(w, 404, "not_found_error", "no batch")
		case s.failDel > 0:
			s.failDel--
			refusal(w, 500, "api_error", "later")
		case !b.ended:
			refusal(w, 400, "invalid_request_error", "still going")
		default:
			b.deleted = true
			_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
		}
	default:
		s.mu.Lock()
		defer s.mu.Unlock()
		b := s.find(id)
		if b == nil {
			refusal(w, 404, "not_found_error", "no batch")
			return
		}
		if action == "cancel" {
			s.cancels++
			if !b.ended {
				b.ended, b.cancelled = true, true
			}
		}
		_ = json.NewEncoder(w).Encode(s.json(b))
	}
}

func (s *provider) create(w http.ResponseWriter, body []byte) {
	var in struct {
		Requests []struct {
			ID     string `json:"custom_id"`
			Params struct {
				Messages []struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"messages"`
			} `json:"params"`
		} `json:"requests"`
	}
	if json.Unmarshal(body, &in) != nil {
		refusal(w, 400, "invalid_request_error", "unreadable")
		return
	}
	if s.hook("create") {
		panic(http.ErrAbortHandler)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	waiting := len(in.Requests)
	for _, b := range s.batches {
		if !b.ended {
			waiting += len(b.docs)
		}
	}
	switch {
	case s.tooMany > 0 || s.most > 0 && len(in.Requests) > s.most || s.room > 0 && waiting > s.room:
		s.tooMany--
		refusal(w, 429, "rate_limit_error", "too much waiting")
		return
	case s.refuse != "":
		refusal(w, 400, "invalid_request_error", s.refuse)
		return
	}
	b := &made{id: "batch_" + strconv.Itoa(len(s.batches)+1), created: s.now(), ended: !s.hold}
	for _, q := range in.Requests {
		doc, _ := strconv.ParseInt(q.Params.Messages[0].Content[0].Text, 10, 64)
		b.docs, b.ids = append(b.docs, doc), append(b.ids, q.ID)
	}
	s.batches = append(s.batches, b)
	if s.lose {
		s.lose = false
		panic(http.ErrAbortHandler)
	}
	_ = json.NewEncoder(w).Encode(s.json(b))
}

func (s *provider) results(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.find(id)
	if b == nil || !b.ended {
		refusal(w, 404, "not_found_error", "not ready")
		return
	}
	for i, doc := range b.docs {
		var result map[string]any
		switch kind := s.errs[doc]; {
		case s.omit[doc]:
			continue
		case b.cancelled:
			result = map[string]any{"type": "canceled"}
		case kind == "broken":
			result = s.message("max_tokens", "")
		case kind == "refusal":
			result = s.message("refusal", "")
		case kind != "":
			result = map[string]any{"type": "errored", "error": map[string]any{"error": map[string]string{"type": kind, "message": "no"}}}
		default:
			result = s.message("end_turn", `{"doc":`+strconv.FormatInt(doc, 10)+`}`)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"custom_id": b.ids[i], "result": result})
	}
}

func (s *provider) message(stop, text string) map[string]any {
	return map[string]any{"type": "succeeded", "message": map[string]any{"stop_reason": stop,
		"content": []any{map[string]string{"type": "text", "text": text}},
		"usage":   map[string]int{"input_tokens": s.input, "output_tokens": 600}}}
}

func (s *provider) set(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// end lets every batch in progress finish.
func (s *provider) end() {
	s.set(func() {
		s.hold = false
		for _, b := range s.batches {
			b.ended = true
		}
	})
}

// paid is how many answers of each document were billed.
func (s *provider) paid() map[int64]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[int64]int{}
	for _, b := range s.batches {
		for _, d := range b.docs {
			if !b.cancelled {
				out[d]++
			}
		}
	}
	return out
}

func (s *provider) made() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.batches)
}

func (s *provider) undeleted() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.batches {
		if !b.deleted {
			n++
		}
	}
	return n
}

// filer is the pipeline: Ask sends the document's id, Use writes it on the title.
type filer struct {
	reprocess.Filer
	w *world

	mu      sync.Mutex
	need    map[int64]reprocess.Need
	outcome map[int64]reprocess.Outcome
	used    map[int64]int
	calls   map[int64]int
	looked  map[int64]int
	asked   func(int64) // as a request is built
	using   func(int64) // as a document is about to be written
	call    func(int64) error
	// send, when set, makes a full-price call a real request of the client.
	send  func(context.Context, *ai.Client, ai.Ask) (json.RawMessage, ai.Usage, error)
	noKey bool
	// lookedAt is told of each document an origin run looks at.
	lookedAt chan int64
	// apart gives the second instruction a detail of its own.
	apart bool
	// changed counts the writes to a document's detail.
	changed map[string]int
}

// held is what a document holds in the details of a run.
func (f *filer) held(run reprocess.Run, doc int64) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := "held"
	for _, d := range run.Scope.Details {
		out += " " + strconv.Itoa(f.changed[fmt.Sprint(doc, d)])
	}
	return []byte(out)
}

func (f *filer) Ready(context.Context) (ai.Provider, string, bool, error) {
	return ai.Anthropic, model, true, nil
}

func (f *filer) Scope(_ context.Context, rules []string) (reprocess.Scope, error) {
	if f.apart && rules[0] == short {
		return reprocess.Scope{Details: []string{"date"}, Text: true}, nil
	}
	return reprocess.Scope{Details: []string{"title"}, Text: true}, nil
}

func (f *filer) Size(context.Context, authz.Principal, reprocess.Subject, reprocess.Scope) (reprocess.Size, error) {
	n := int(f.w.count(`SELECT count(*) FROM documents`))
	return reprocess.Size{Documents: n, Seen: n, Bytes: int64(n) * docBytes}, nil
}

func (f *filer) Choose(ctx context.Context, tx *sql.Tx, run reprocess.Run) (int, error) {
	r, err := tx.ExecContext(ctx, `INSERT INTO reprocess_documents (run_id, document_id) SELECT ?, id FROM documents`, run.ID)
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	return int(n), err
}

func (f *filer) Ask(_ context.Context, run reprocess.Run, doc int64) (ai.Ask, []byte, reprocess.Need, error) {
	f.mu.Lock()
	need, asked := f.need[doc], f.asked
	f.mu.Unlock()
	if asked != nil {
		asked(doc)
	}
	return ai.Ask{User: strconv.FormatInt(doc, 10), Schema: json.RawMessage(`{}`)}, f.held(run, doc), need, nil
}

func (f *filer) write(ctx context.Context, doc int64, in reprocess.Hold, o reprocess.Outcome, counts map[int64]int) error {
	wrote := false
	err := f.w.d.Write(ctx, func(tx *sql.Tx) error {
		ok, err := in.Go(tx)
		if err != nil || !ok {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET title = 'Changed' WHERE id = ?`, doc); err != nil {
			return err
		}
		wrote = true
		return in.End(tx, o)
	})
	if err == nil && wrote {
		f.mu.Lock()
		counts[doc]++
		f.mu.Unlock()
	}
	return err
}

func (f *filer) Use(ctx context.Context, run reprocess.Run, doc int64, held []byte, raw json.RawMessage, in reprocess.Hold) error {
	if !strings.HasPrefix(string(held), "held") || string(raw) != `{"doc":`+strconv.FormatInt(doc, 10)+`}` {
		f.w.t.Errorf("document %d is used with %q and %s", doc, held, raw)
	}
	if f.using != nil {
		f.using(doc)
	}
	if !slices.Equal(held, f.held(run, doc)) {
		return f.write(ctx, doc, in, reprocess.Again, map[int64]int{})
	}
	before := f.used[doc]
	err := f.write(ctx, doc, in, f.outcome[doc], f.used)
	if f.used[doc] > before && f.outcome[doc] == reprocess.Changed {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, d := range run.Scope.Details {
			f.changed[fmt.Sprint(doc, d)]++
		}
	}
	return err
}

func (f *filer) Look(ctx context.Context, _ reprocess.Run, doc int64, in reprocess.Hold) error {
	err := f.write(ctx, doc, in, f.outcome[doc], f.looked)
	if f.lookedAt != nil {
		f.lookedAt <- doc
	}
	return err
}

func (f *filer) Client(context.Context, ai.Provider) (*ai.Client, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noKey {
		return nil, reprocess.ErrNoKey
	}
	return ai.New(ai.Anthropic, "key", ai.WithBaseURL(f.w.url)), nil
}

func (f *filer) Call(ctx context.Context, _ reprocess.Run, doc int64, c *ai.Client, ask ai.Ask) (json.RawMessage, ai.Usage, error) {
	f.mu.Lock()
	f.calls[doc]++
	call, send := f.call, f.send
	f.mu.Unlock()
	if send != nil {
		return send(ctx, c, ask)
	}
	if call != nil {
		if err := call(doc); err != nil {
			return nil, ai.Usage{}, err
		}
	}
	return json.RawMessage(`{"doc":` + strconv.FormatInt(doc, 10) + `}`), ai.Usage{InputTokens: 100_000, OutputTokens: 600}, nil
}

type world struct {
	t     *testing.T
	d     *db.DB
	url   string
	s     *reprocess.Service
	r     *Runner
	f     *filer
	p     *provider
	mu    sync.Mutex
	clock time.Time
}

func (w *world) now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.clock
}

func (w *world) pass(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.clock = w.clock.Add(d)
}

// migrated is an empty database, made once since migrating one is slow.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "runner")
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

// newWorld has docs documents and two instructions.
func newWorld(t *testing.T, docs int) *world {
	t.Helper()
	t.Parallel()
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
	w := &world{t: t, d: d, clock: noon}
	w.p = &provider{now: w.now, input: 100_000, models: []string{model}, errs: map[int64]string{}, omit: map[int64]bool{}}
	server := httptest.NewServer(w.p)
	t.Cleanup(server.Close)
	w.url = server.URL
	w.f = &filer{w: w, need: map[int64]reprocess.Need{}, outcome: map[int64]reprocess.Outcome{},
		used: map[int64]int{}, calls: map[int64]int{}, looked: map[int64]int{}, changed: map[string]int{}}
	w.s = &reprocess.Service{DB: d, Filer: w.f, Now: w.now,
		RunCounts: func(context.Context, authz.Principal, string) (int, error) { return 0, nil }}
	w.restart()
	w.exec(`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 1)`)
	w.exec(`INSERT INTO collections (id, name) VALUES (1, 'Household')`)
	for id := 1; id <= docs; id++ {
		w.exec(`INSERT INTO documents (id, collection_id, owner_id, title, status, filename, mime, sha256, size, pages, source, created_at, updated_at)
			VALUES (?, 1, 1, 'Bill', 'ready', 'f.pdf', 'application/pdf', ?, 1, 1, 'upload', 1, 1)`, id, fmt.Sprintf("%064d", id))
	}
	w.exec(`INSERT INTO classification_rules (position, text) VALUES (1, ?), (2, ?)`, british, short)
	return w
}

// restart is the program starting again: all the runner had in memory is gone.
func (w *world) restart() {
	w.r = New(w.s)
	w.s.Wake = w.r.Wake
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.d.W.ExecContext(context.Background(), q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

func (w *world) count(q string, args ...any) (n int64) {
	w.t.Helper()
	if err := w.d.R.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (w *world) start(subjects ...reprocess.Subject) []api.Run {
	w.t.Helper()
	ctx := context.Background()
	e, err := w.s.Estimate(ctx, boss, subjects)
	if err != nil {
		w.t.Fatal(err)
	}
	runs, err := w.s.Start(ctx, boss, subjects, e.Agreed)
	if err != nil {
		w.t.Fatal(err)
	}
	return runs
}

// begin starts the run over one instruction.
func (w *world) begin() int64 {
	w.t.Helper()
	return w.start(reprocess.Subject{Rules: []string{british}})[0].ID
}

func (w *world) run(id int64) reprocess.Run {
	w.t.Helper()
	r, err := reprocess.Get(context.Background(), w.d.R, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// step looks once, and lets the time it asks for pass.
func (w *world) step(ctx context.Context) { w.pass(w.r.look(ctx)) }

// until looks until done, or fails after enough looks.
func (w *world) until(what string, done func() bool) {
	w.t.Helper()
	for range 200 {
		if done() {
			return
		}
		w.step(context.Background())
	}
	w.t.Fatalf("never %s: %s", what, w.state())
}

func (w *world) state() string {
	rows, err := w.d.R.QueryContext(context.Background(), `SELECT 'run ' || id || ' ' || state || ' ' || why || ' ' || resting FROM reprocess_runs
		UNION ALL SELECT 'batch ' || id || ' ' || state FROM reprocess_batches
		UNION ALL SELECT state || ' ' || count(*) FROM reprocess_documents GROUP BY state`)
	if err != nil {
		return err.Error()
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// finish looks until the run has ended and nothing is left at the provider.
func (w *world) finish(id int64) {
	w.t.Helper()
	w.until("ended", func() bool {
		return w.run(id).State == "ended" && w.count(`SELECT count(*) FROM reprocess_batches WHERE state <> 'ended'`) == 0
	})
}

func (w *world) docs(id int64, state string) int64 {
	return w.count(`SELECT count(*) FROM reprocess_documents WHERE run_id = ? AND state = ?`, id, state)
}

// onceEach fails unless each document was billed and used exactly once.
func (w *world) onceEach(n int64) {
	w.t.Helper()
	paid := w.p.paid()
	for doc := int64(1); doc <= n; doc++ {
		if paid[doc] != 1 || w.f.used[doc] != 1 {
			w.t.Errorf("document %d: paid %d times, used %d times", doc, paid[doc], w.f.used[doc])
		}
	}
}

// clean fails if the provider still holds any document text.
func (w *world) clean() {
	w.t.Helper()
	if n := w.p.undeleted(); n != 0 {
		w.t.Errorf("%d batches left at the provider", n)
	}
}
