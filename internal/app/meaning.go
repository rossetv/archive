package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/mcp"
	"github.com/rossetv/archive/internal/pipeline"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/settings"
)

const (
	// How long the Library waits for a vector, how long it keeps one, and how
	// many it keeps.
	meaningWait = 5 * time.Second
	meaningKeep = 12 * time.Hour
	meaningMost = 500
)

// meaning makes the vector of what somebody typed. The Library's are kept in
// memory alone, so that the same search sends nothing twice.
type meaning struct {
	settings *settings.Store
	clients  func(context.Context, string) (*ai.Client, error)
	now      func() time.Time
	wait     time.Duration

	mu    sync.Mutex
	asked map[question]*answer
	order []question // those answered, oldest first
}

type question struct {
	user        int64
	model, text string
}

// answer is a vector being made, until done is closed, and made after.
type answer struct {
	done chan struct{}
	vec  []float32
	err  error
	at   time.Time
}

func newMeaning(s *settings.Store, clients func(context.Context, string) (*ai.Client, error), now func() time.Time) *meaning {
	return &meaning{settings: s, clients: clients, now: now, wait: meaningWait, asked: map[question]*answer{}}
}

// client is what makes vectors, and the model. It answers
// mcp.ErrMeaningNotSet while no embedding model or key is set.
func (m *meaning) client(ctx context.Context) (*ai.Client, string, error) {
	cfg, err := m.settings.AI(ctx)
	if err != nil {
		return nil, "", err
	}
	if cfg.Embed.Provider != string(ai.OpenAI) {
		return nil, "", mcp.ErrMeaningNotSet
	}
	model := cfg.Embed.Model
	if model == "" {
		model = ai.DefaultEmbedModel
	}
	c, err := m.clients(ctx, cfg.Embed.Provider)
	if errors.Is(err, pipeline.ErrNoKey) {
		return nil, "", mcp.ErrMeaningNotSet
	}
	return c, model, err
}

// vector asks the provider for text's vector.
func (m *meaning) vector(ctx context.Context, text string) (string, []float32, error) {
	c, model, err := m.client(ctx)
	if err != nil {
		return "", nil, err
	}
	vecs, _, err := c.Embed(ctx, model, []string{text})
	if err != nil {
		return "", nil, err
	}
	if len(vecs) != 1 {
		return "", nil, errors.New("meaning search: no vector returned")
	}
	return model, vecs[0], nil
}

// Model is the embedding model, and whether search by meaning is set up.
func (m *meaning) Model(ctx context.Context) (string, bool, error) {
	_, model, err := m.client(ctx)
	if errors.Is(err, mcp.ErrMeaningNotSet) {
		return "", false, nil
	}
	return model, err == nil, err
}

// Vector is text's vector, from memory where user has asked for it before. Two
// asking at once send one, which goes on though the first to ask has gone. A
// failure is not kept.
func (m *meaning) Vector(ctx context.Context, user int64, model, text string) ([]float32, error) {
	q := question{user, model, text}
	m.mu.Lock()
	m.forget()
	a := m.asked[q]
	if a == nil {
		a = &answer{done: make(chan struct{})}
		m.asked[q] = a
		go m.ask(context.WithoutCancel(ctx), q, a)
	}
	m.mu.Unlock()
	select {
	case <-a.done:
		return a.vec, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *meaning) ask(ctx context.Context, q question, a *answer) {
	ctx, cancel := context.WithTimeout(ctx, m.wait)
	defer cancel()
	model, vec, err := m.vector(ctx, q.text)
	if err == nil && model != q.model {
		err = errors.New("meaning search: the model changed")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a.vec, a.err, a.at = vec, err, m.now()
	if err != nil {
		delete(m.asked, q)
	} else {
		m.order = append(m.order, q)
		m.forget()
	}
	close(a.done)
}

// forget drops what was kept too long, and the oldest beyond the most kept. The
// lock is held.
func (m *meaning) forget() {
	for len(m.order) > 0 && (len(m.order) > meaningMost || m.now().Sub(m.asked[m.order[0]].at) >= meaningKeep) {
		delete(m.asked, m.order[0])
		m.order = m.order[1:]
	}
}

// connectorMeaning is the meaning search of the connector: the question is
// embedded and matched against the stored vectors.
func (a *App) connectorMeaning(m *meaning) mcp.MeaningFunc {
	return func(ctx context.Context, p authz.Principal, text string, f query.Filter, k int) ([]search.Match, error) {
		model, vec, err := m.vector(ctx, text)
		if err != nil {
			return nil, err
		}
		return search.Similar(ctx, a.DB.R, p, f, model, vec, k)
	}
}
