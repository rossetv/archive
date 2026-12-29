package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/jobs"
)

// spellings are ways to write one name, none of them the same to Archive.
var spellings = []string{
	"Northwind", "Northwind Power", "Northwind Power Ltd", "Northwind Power Limited", "Northwind Power Ltd.", "Northwind Energy",
	"The Northwind Company", "Northwind Customer Care", "Northwind Billing", "North-Wind", "North Wind", "Northwind plc",
}

// readers is a fake model that reads paper n and names what is in vary by
// spelling n, unless it was given a spelling to choose. The first `together`
// calls are answered only once all of them have come.
type readers struct {
	base     map[string]any
	vary     []string
	stubborn bool // never takes a name it was given
	names    []string
	once     bool // fails when asked about a paper again
	garbled  bool // answers with nothing readable when asked about a paper again
	rest     http.HandlerFunc

	mu       sync.Mutex
	together int
	all      chan struct{}
	inputs   map[int][]string // what was sent for each paper
}

func (r *readers) serve(w http.ResponseWriter, req *http.Request) {
	if strings.HasSuffix(req.URL.Path, "/embeddings") {
		r.rest(w, req)
		return
	}
	raw, _ := io.ReadAll(req.Body)
	body := string(raw)
	paper := 0
	if _, err := fmt.Sscanf(body[strings.Index(body, "Paper number ")+len("Paper number "):], "%d", &paper); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	r.inputs[paper] = append(r.inputs[paper], body)
	if r.together--; r.together == 0 {
		close(r.all)
	}
	again := r.once && len(r.inputs[paper]) > 1
	garbled := r.garbled && len(r.inputs[paper]) > 1
	r.mu.Unlock()
	if again {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	select {
	case <-r.all:
	case <-req.Context().Done():
		return
	}

	name := r.names[paper]
	for _, s := range r.names {
		if !r.stubborn && strings.Contains(body, `\"`+s+`\"`) {
			name = s
			break
		}
	}
	answer := maps.Clone(r.base)
	for _, key := range r.vary {
		if _, several := answer[key].([]string); several {
			answer[key] = []string{name}
		} else {
			answer[key] = name
		}
	}
	text, _ := json.Marshal(answer)
	if garbled {
		text = []byte(`{}`)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
		"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}})
}

// readBy has the model of e answer as readers do.
func (e *env) readBy(t *testing.T, together int, vary ...string) *readers {
	t.Helper()
	r := &readers{names: spellings, base: maps.Clone(e.fake.classified), vary: vary, rest: e.fake.serve, together: together, all: make(chan struct{}), inputs: map[int][]string{}}
	srv := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(srv.Close)
	e.p.Deps.Client = func(context.Context, string) (*ai.Client, error) {
		return ai.New(ai.OpenAI, "test-key", ai.WithBaseURL(srv.URL)), nil
	}
	return r
}

// papers puts read papers in the archive, owned by the owners in turn.
func (e *env) papers(t *testing.T, n int, owners ...int64) {
	t.Helper()
	for i := range n {
		e.exec(t, `INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at) VALUES (?, ?, ?, ?, 'upload', 1, 1)`,
			i+1, e.coll, owners[i%len(owners)], fmt.Sprintf("%064d", i+1))
		e.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, 1, ?, 'layer')`, i+1, fmt.Sprintf("Paper number %d of the year", i))
	}
}

// classifyAll files papers 1 to n, so many at a time.
func (e *env) classifyAll(t *testing.T, n, workers int) {
	t.Helper()
	next := make(chan int64, n)
	for i := range n {
		next <- int64(i + 1)
	}
	close(next)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for id := range next {
				if err := e.p.classify(context.Background(), jobs.Job{DocumentID: id, Kind: KindClassify}); err != nil {
					t.Errorf("paper %d: %v", id, err)
				}
			}
		})
	}
	wg.Wait()
}

func TestLettersOfOneNewSenderReadTogetherMakeOneSender(t *testing.T) {
	t.Parallel()
	for _, workers := range []int{2, 8, 12} {
		t.Run(fmt.Sprint(workers), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			e.readBy(t, workers, "sender")
			e.papers(t, len(spellings), e.alex.UserID)
			e.classifyAll(t, len(spellings), workers)
			if got := e.str(t, `SELECT group_concat(name, ', ') || ' on ' || (SELECT count(sender_id) FROM documents) FROM senders`); strings.Contains(got, ",") || !strings.HasSuffix(got, " on 12") {
				t.Errorf("senders: %s, want one on 12", got)
			}
		})
	}
}

func TestEveryKindOfNewNameIsMadeOnceByPapersReadTogether(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"type", "tags", "people", "list"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			table := map[string]string{"type": "types", "tags": "tags", "people": "people", "list": "attribute_values"}[kind]
			if kind == "list" {
				kind = e.own(t, "Property", "one", false)
			}
			before := e.str(t, `SELECT count(*) FROM `+table)
			e.readBy(t, 2, kind)
			e.papers(t, 2, e.alex.UserID)
			e.classifyAll(t, 2, 2)
			if got := e.str(t, `SELECT count(*) - ? FROM `+table, before); got != "1" {
				t.Errorf("%s names were made, want 1", got)
			}
		})
	}
}

func TestAPaperIsAskedAboutAtMostOnceMore(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	r := e.readBy(t, 8, "sender")
	r.stubborn = true
	e.papers(t, len(spellings), e.alex.UserID)
	e.classifyAll(t, len(spellings), 8)
	twice := 0
	for paper, sent := range r.inputs {
		if len(sent) > 2 {
			t.Errorf("paper %d was asked about %d times", paper, len(sent))
		}
		if len(sent) == 2 {
			twice++
		}
	}
	if twice < 7 {
		t.Errorf("%d papers were asked about again, want the 7 read beside the first", twice)
	}
}

func TestANameMadeInAnotherOwnersPrivatePaperIsNotShown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	r := e.readBy(t, 2, "sender")
	e.exec(t, `INSERT INTO users (id, email, name, created_at) VALUES (900, 'sam@example.com', 'Sam', 1)`)
	e.papers(t, 2, e.alex.UserID, 900)
	e.classifyAll(t, 2, 2)
	for paper, sent := range r.inputs {
		if len(sent) != 1 {
			t.Errorf("paper %d was asked about %d times, want once: nothing its owner may see was made", paper, len(sent))
		}
		for _, body := range sent {
			if other := spellings[1-paper]; strings.Contains(body, `\"`+other+`\"`) {
				t.Errorf("paper %d was sent %q, a name of the other owner", paper, other)
			}
		}
	}
	if got := e.str(t, `SELECT count(*) FROM senders`); got != "2" {
		t.Errorf("%s senders, want one of each owner", got)
	}
}

func TestAPaperWaitingOutAPauseLetsOthersNameAndEndsWithTheProgram(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	e.p.Limiter.GiveUp = 24 * time.Hour
	e.papers(t, 2, e.alex.UserID)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	last, err := e.p.lastIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	in := classify.Input{Attributes: e.attributes(t)}
	res := classify.Result{Fields: classify.FieldSender, Sender: "Northwind Power"}
	e.exec(t, `INSERT INTO senders (name) VALUES ('Northwind')`)
	e.exec(t, `UPDATE documents SET sender_id = (SELECT id FROM senders WHERE name = 'Northwind') WHERE id = 1`)

	refused := make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		held, err := e.p.nameOnce(ctx, "openai", document{id: 2, owner: e.alex.UserID}, last, &in, &res, func() error {
			close(refused)
			return &ai.Error{Kind: ai.Temporary, Pause: true, RetryAfter: time.Hour}
		})
		if held {
			e.p.naming.end()
			err = errors.New("the turn was kept")
		}
		ended <- err
	}()
	<-refused
	free, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := e.p.naming.wait(free); err != nil {
		t.Fatal("the turn is kept through the pause")
	}
	stop()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Errorf("the wait ended with %v", err)
	}
}

func TestANameMadeSinceIsShownThoughHundredsAreUsedMore(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0)
	e.papers(t, 2*namesPerKind+1, e.alex.UserID)
	e.exec(t, `INSERT INTO senders (name) SELECT 'Shop ' || id FROM documents WHERE id <= ?`, namesPerKind)
	e.exec(t, `UPDATE documents SET sender_id = (SELECT s.id FROM senders s WHERE s.name = 'Shop ' || ((documents.id - 1) % ? + 1)) WHERE id <= ?`,
		namesPerKind, 2*namesPerKind)
	last, err := e.p.lastIDs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO senders (name) VALUES ('Northwind')`)
	e.exec(t, `UPDATE documents SET sender_id = (SELECT id FROM senders WHERE name = 'Northwind') WHERE id = ?`, 2*namesPerKind+1)
	names, err := e.p.namesFor(context.Background(), e.attributes(t), "sender", e.alex, last)
	if err != nil {
		t.Fatal(err)
	}
	if got := names["sender"]; len(got) != namesPerKind || got[0].Name != "Northwind" {
		t.Errorf("%d names, the first %q, want Northwind first", len(got), got[0].Name)
	}
}

func TestPapersWithUnrelatedNewSendersAreAskedAboutOnce(t *testing.T) {
	t.Parallel()
	const papers = 40
	for _, form := range []string{"Firm%s Ltd", "The Firm%s", "Bank of Firm%s"} {
		t.Run(form, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			r := e.readBy(t, 8, "sender")
			r.names, r.stubborn = nil, true
			for i := range papers {
				r.names = append(r.names, fmt.Sprintf(form, fmt.Sprintf("%c%c", 'a'+i/26, 'a'+i%26)))
			}
			e.papers(t, papers, e.alex.UserID)
			e.classifyAll(t, papers, 8)
			asks := 0
			for _, sent := range r.inputs {
				asks += len(sent)
			}
			if asks != papers {
				t.Errorf("%d asks for %d papers", asks, papers)
			}
			if got := e.str(t, `SELECT count(*) FROM senders`); got != "40" {
				t.Errorf("%s senders", got)
			}
		})
	}
}

func TestNamesResembleThoughWrittenApart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b  string
		alike bool
	}{
		{"North Wind", "Northwind Power", true},
		{"NORTH-WIND", "northwind", true},
		{"Caf\u00e9 Sol", "Cafe Luna", true},
		{"Smith's", "Smiths Ltd", true},
		{"Amazon.co.uk", "Amazon", true},
		{"Booking.com", "Booking", true},
		{"www.northwind.org", "Northwind", true},
		{"Co-op", "Coop Bank", true},
		{"Acme Energy", "Zenith Water", false},
		{"Smith's", "Jones's", false},
		{"Acme.co.uk", "Zenith.co.uk", false},
		{"www.acme.com", "www.zenith.com", false},
		{"Acme S.A.", "Zenith S.A.", false},
		{"Acme B.V.", "Zenith B.V.", false},
		{"The Acme Co", "The Zenith Co", false},
	} {
		if got := resemble(c.a, c.b); got != c.alike || resemble(c.b, c.a) != c.alike {
			t.Errorf("%q and %q: alike %v, want %v", c.a, c.b, got, c.alike)
		}
	}
}

func TestAFailedSecondAskLeavesTheFirstAnswerToBeWritten(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(*readers){
		"refused": func(r *readers) { r.once = true },
		"garbled": func(r *readers) { r.garbled = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, 0)
			e.stop() // an embedding that works would clear the notice
			r := e.readBy(t, 2, "sender")
			fail(r)
			e.papers(t, 2, e.alex.UserID)
			e.classifyAll(t, 2, 2)
			if got := e.str(t, `SELECT group_concat(name, ', ') FROM (SELECT name FROM senders ORDER BY name)`); got != "Northwind, Northwind Power" {
				t.Errorf("senders %q, want each paper's first answer", got)
			}
			if got := e.str(t, `SELECT count(sender_id) || ' ' || count(*) FILTER (WHERE status = 'needs_look' AND ai_blocked <> 0) FROM documents`); got != "2 0" {
				t.Errorf("papers %q, want both filed and none stopped", got)
			}
			// The provider's fault is still told, though the paper is filed.
			if name == "refused" && !e.providerFailing() {
				t.Error("the provider is not said to be failing")
			}
		})
	}
}
