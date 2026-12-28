package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pipeline"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

// embedder is an OpenAI that counts what it is asked for vectors. It refuses
// while fail is set, and answers nothing until hold is closed.
type embedder struct {
	mu    sync.Mutex
	sent  []string
	fail  bool
	hold  chan struct{}
	asked chan struct{}
}

func (e *embedder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var in struct{ Input []string }
	_ = json.Unmarshal(body, &in)
	e.mu.Lock()
	e.sent = append(e.sent, in.Input...)
	fail, hold := e.fail, e.hold
	e.mu.Unlock()
	if e.asked != nil {
		e.asked <- struct{}{}
	}
	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	if fail {
		http.Error(w, "no", http.StatusBadRequest)
		return
	}
	vec := make([]float32, limits.EmbedDims)
	vec[0] = 1
	_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"index": 0, "embedding": vec}}})
}

func (e *embedder) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.sent)
}

const embedModel = "text-embedding-3-small"

// hearingFixture is an app whose vectors come from e, and the Library's memory
// of them with a clock that stands until moved.
func hearingFixture(t *testing.T, e *embedder) (*fixture, *meaning, *time.Time) {
	t.Helper()
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	opt := ai.WithBaseURL(srv.URL)
	f := newFixture(t, func(c *Config) { c.AIOptions = []ai.Option{opt} })
	choice := settings.AIChoice{Provider: "openai", Model: embedModel}
	if err := f.app.Settings.Put(context.Background(), settings.KeyAI, settings.AI{Embed: choice}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	m := newMeaning(f.app.Settings, pipeline.SecretClients(f.app.Secrets, opt), func() time.Time { return now })
	return f, m, &now
}

func hear(t *testing.T, m *meaning, user int64, text string) {
	t.Helper()
	if _, err := m.Vector(context.Background(), user, embedModel, text); err != nil {
		t.Fatal(err)
	}
}

func TestMeaningASearchAskedAgainOrFilteredSendsOnce(t *testing.T) {
	e := &embedder{}
	f, _, _ := hearingFixture(t, e)
	session, err := f.app.Auth.CreateSession(context.Background(), f.alex.UserID, auth.KindNormal, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, filter := range []string{"", "", "?year=2025", "?status=ready"} {
		got := f.as(t, session, "POST", "/api/search/close"+filter, `{"text":"cover if it breaks"}`)
		if !strings.Contains(got, `"state":"ok"`) {
			t.Fatalf("%q: %s", filter, got)
		}
	}
	if e.count() != 1 {
		t.Errorf("sent %q", e.sent)
	}
}

func TestMeaningWithoutAKeyOrSwitchedOffSendsNothing(t *testing.T) {
	e := &embedder{}
	f, _, _ := hearingFixture(t, e)
	session, err := f.app.Auth.CreateSession(context.Background(), f.alex.UserID, auth.KindNormal, "192.0.2.1", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	off := func(why string) {
		t.Helper()
		if got := f.as(t, session, "POST", "/api/search/close", `{"text":"cover if it breaks"}`); !strings.Contains(got, `"state":"off"`) {
			t.Errorf("%s: %s", why, got)
		}
	}
	if err := f.app.Secrets.Remove(context.Background(), secrets.OpenAIKey); err != nil {
		t.Fatal(err)
	}
	off("no key")
	if err := f.app.Settings.Put(context.Background(), settings.KeyAI, settings.AI{}); err != nil {
		t.Fatal(err)
	}
	off("switched off")
	if e.count() != 0 {
		t.Errorf("sent %q", e.sent)
	}
}

func TestMeaningIsKeptByPersonModelAndTextForTwelveHoursAndNoMoreThan500(t *testing.T) {
	e := &embedder{}
	_, m, now := hearingFixture(t, e)
	sends := func(want int, why string) {
		t.Helper()
		if e.count() != want {
			t.Errorf("%s: %d sent, want %d", why, e.count(), want)
		}
	}
	hear(t, m, 1, "heating cover")
	*now = now.Add(12*time.Hour - time.Second)
	hear(t, m, 1, "heating cover")
	sends(1, "within twelve hours")
	hear(t, m, 2, "heating cover")
	sends(2, "another person")
	*now = now.Add(time.Second)
	hear(t, m, 1, "heating cover")
	sends(3, "after twelve hours")
	// Another model was chosen: what the old one made is of no use.
	choice := settings.AIChoice{Provider: "openai", Model: "text-embedding-3-large"}
	if err := m.settings.Put(context.Background(), settings.KeyAI, settings.AI{Embed: choice}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Vector(context.Background(), 1, choice.Model, "heating cover"); err != nil {
		t.Fatal(err)
	}
	sends(4, "another model")
	for i := range meaningMost {
		if _, err := m.Vector(context.Background(), 3, choice.Model, "text "+strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	before := e.count()
	if _, err := m.Vector(context.Background(), 3, choice.Model, "text "+strconv.Itoa(meaningMost-1)); err != nil {
		t.Fatal(err)
	}
	sends(before, "the newest")
	if _, err := m.Vector(context.Background(), 1, choice.Model, "heating cover"); err != nil {
		t.Fatal(err)
	}
	sends(before+1, "the oldest, pushed out")
}

func TestMeaningAFailureOrNoAnswerIsNotKept(t *testing.T) {
	e := &embedder{fail: true}
	_, m, _ := hearingFixture(t, e)
	if _, err := m.Vector(context.Background(), 1, embedModel, "heating cover"); err == nil {
		t.Fatal("a refusal gave a vector")
	}
	e.mu.Lock()
	e.fail, e.hold = false, make(chan struct{})
	e.mu.Unlock()
	m.wait = 100 * time.Millisecond
	if _, err := m.Vector(context.Background(), 1, embedModel, "heating cover"); err == nil {
		t.Fatal("no answer gave a vector")
	}
	close(e.hold)
	m.wait = meaningWait
	hear(t, m, 1, "heating cover")
	if e.count() != 3 {
		t.Errorf("sent %d, want each failure asked again", e.count())
	}
}

func TestMeaningTheSecondAskerStillHearsWhenTheFirstHasGone(t *testing.T) {
	e := &embedder{hold: make(chan struct{}), asked: make(chan struct{}, 2)}
	_, m, _ := hearingFixture(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error)
	go func() {
		_, err := m.Vector(ctx, 1, embedModel, "heating cover")
		first <- err
	}()
	<-e.asked
	cancel()
	if err := <-first; err == nil {
		t.Error("the first asker was kept waiting")
	}
	second := make(chan error)
	go func() {
		_, err := m.Vector(context.Background(), 1, embedModel, "heating cover")
		second <- err
	}()
	close(e.hold)
	if err := <-second; err != nil {
		t.Errorf("the second asker: %v", err)
	}
	if e.count() != 1 {
		t.Errorf("sent %d", e.count())
	}
}
