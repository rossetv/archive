// Package reprocess goes through the filed documents again under a new or
// changed rule: what it would cost, the runs that do it and how they end. It
// sends nothing to a provider itself.
package reprocess

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

// Draft is an attribute not stored yet.
type Draft = api.ReprocessDraft

// Subject is what a reprocessing is about: a stored attribute (Key and Way),
// one not stored yet (Draft) or instructions (Rules).
type Subject struct {
	Key, Way string
	Draft    *Draft
	Rules    []string
}

// Scope is the details a reprocessing can change, and whether judging them needs
// the document's text.
type Scope struct {
	Details []string `json:"details"`
	Text    bool     `json:"text"`
}

// Size is what a reprocessing would go through: the documents, those of them the
// caller sees, and the bytes their requests would send.
type Size struct {
	Documents, Seen int
	Bytes           int64
}

// Need is what Ask found for one document.
type Need int

const (
	Send    Need = iota // the ask is to be sent
	Nothing             // done without asking
	Later               // not now
	Gone                // no longer one to go through
)

// Outcome is what came of one document.
type Outcome int

const (
	Changed Outcome = iota
	Same
	Empty
	Again // a value changed since it was sent
	Unusable
)

// Hold is run inside the write of a document: Go refuses it once the run no
// longer runs, End records what came of it.
type Hold interface {
	Go(tx *sql.Tx) (bool, error)
	End(tx *sql.Tx, o Outcome) error
}

// Filer is what a run needs of the pipeline.
type Filer interface {
	// Ready is the filing model, and whether a key for it works.
	Ready(ctx context.Context) (provider ai.Provider, model string, ok bool, err error)
	// Scope is what the instructions can change. No Details means nothing.
	Scope(ctx context.Context, rules []string) (Scope, error)
	Size(ctx context.Context, p authz.Principal, s Subject, sc Scope) (Size, error)
	// Choose writes the run's reprocess_documents and returns how many.
	Choose(ctx context.Context, tx *sql.Tx, run Run) (int, error)
	Ask(ctx context.Context, run Run, doc int64) (ask ai.Ask, held []byte, need Need, err error)
	Use(ctx context.Context, run Run, doc int64, held []byte, raw json.RawMessage, in Hold) error
	// Look does a document of an origin run, which asks no AI.
	Look(ctx context.Context, run Run, doc int64, in Hold) error
	Client(ctx context.Context, p ai.Provider) (*ai.Client, error)
	// Call is one full-price call, within the limiter.
	Call(ctx context.Context, run Run, doc int64, c *ai.Client, ask ai.Ask) (json.RawMessage, ai.Usage, error)
}

// Run is a row of reprocess_runs. Times are Unix seconds, 0 for never, and
// money millionths of a dollar.
type Run struct {
	ID          int64
	Batch       string // shared by the runs of one press, and on their history entries
	Way         string // "fill", "redo" or "origin"
	AttributeID int64  // 0 for instructions
	Key         string // of the attribute
	// Rules are the instructions, or the attribute's rule and name as they were.
	Rules     []string
	Name      string
	Scope     Scope
	Provider  ai.Provider
	Model     string
	Rate      string // "free", "half" or "full"
	State     string // "running", "stopped" or "ended"
	Why       string
	Resting   string
	UserID    int64
	ViaClaude bool
	StartedAt int64
	EndedAt   int64 // or since when it is stopped
	UndoneAt  int64
	Estimate  int64 // sends may pass it by a quarter and a cent, if Priced
	Tokens    int64 // and the input by a quarter
	// What was agreed at the start. Estimate and Tokens move with Carry on.
	FirstEstimate int64
	FirstTokens   int64
	Cost          int64
	Priced        bool
	InputTokens   int64
	OutputTokens  int64
	Billed        int64 // calls that used input tokens
}

var (
	ErrForbidden      = errors.New("reprocess: not allowed")
	ErrNotFound       = errors.New("reprocess: not found")
	ErrNoKey          = errors.New("reprocess: no key works")
	ErrAlreadyRunning = errors.New("reprocess: already running")
	ErrNotStored      = errors.New("reprocess: not stored as given")
	ErrNothing        = errors.New("reprocess: nothing on filed documents can change")
	ErrRunning        = errors.New("reprocess: still running")
	ErrUndone         = errors.New("reprocess: already undone")
)

// EstimateChanged refuses a start whose agreed estimate no longer holds.
type EstimateChanged struct{ Estimate api.Estimate }

func (*EstimateChanged) Error() string { return "reprocess: the estimate changed" }

// RunChanged refuses to carry on or try again because the run is no longer as
// the person saw it.
type RunChanged struct{ Run api.Run }

func (*RunChanged) Error() string { return "reprocess: the run changed" }

// Service is the door to reprocessing.
type Service struct {
	DB    *db.DB
	Filer Filer
	// UndoRun takes back what the runs of a batch changed, marks them undone and
	// returns the documents it left. Its principal must see every document.
	UndoRun    func(ctx context.Context, p authz.Principal, batch string) ([]api.SkippedDocument, error)
	RunChanges func(ctx context.Context, p authz.Principal, batch string, after int64, limit int) (api.ReprocessChanges, error)
	RunCounts  func(ctx context.Context, p authz.Principal, batch string) (changed int, err error)
	Now        func() time.Time // time.Now if nil
	Wake       func()           // tells the loop there is work
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) wake() {
	if s.Wake != nil {
		s.Wake()
	}
}

func admin(p authz.Principal) error {
	if !p.Has(authz.ManageSettings) {
		return ErrForbidden
	}
	return nil
}

const selectRuns = `SELECT r.id, r.batch, r.way, COALESCE(r.attribute_id, 0), COALESCE(a.key, ''), r.rules, r.name, r.scope,
	r.provider, r.model, r.rate, r.state, r.why, r.resting, COALESCE(r.user_id, 0), r.via_claude, r.started_at,
	COALESCE(r.ended_at, 0), COALESCE(r.undone_at, 0), COALESCE(r.estimate, 0), r.tokens, r.cost, r.priced,
	r.input_tokens, r.output_tokens, COALESCE(r.first_estimate, 0), r.first_tokens, r.billed
	FROM reprocess_runs r LEFT JOIN attributes a ON a.id = r.attribute_id `

// runs reads the runs that match the condition.
func runs(ctx context.Context, q db.Queryer, where string, args ...any) ([]Run, error) {
	rows, err := q.QueryContext(ctx, selectRuns+where, args...) //nolint:gosec // fixed text
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Run
	for rows.Next() {
		var r Run
		var rules, scope string
		if err := rows.Scan(&r.ID, &r.Batch, &r.Way, &r.AttributeID, &r.Key, &rules, &r.Name, &scope,
			&r.Provider, &r.Model, &r.Rate, &r.State, &r.Why, &r.Resting, &r.UserID, &r.ViaClaude, &r.StartedAt,
			&r.EndedAt, &r.UndoneAt, &r.Estimate, &r.Tokens, &r.Cost, &r.Priced, &r.InputTokens, &r.OutputTokens, &r.FirstEstimate, &r.FirstTokens, &r.Billed); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(rules), &r.Rules), json.Unmarshal([]byte(scope), &r.Scope)); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// Get reads one run.
func Get(ctx context.Context, q db.Queryer, id int64) (Run, error) {
	out, err := runs(ctx, q, "WHERE r.id = ?", id)
	if err != nil {
		return Run{}, err
	}
	if len(out) == 0 {
		return Run{}, ErrNotFound
	}
	return out[0], nil
}

// Open reads the runs that are running or stopped, oldest first.
func (s *Service) Open(ctx context.Context) ([]Run, error) {
	return runs(ctx, s.DB.R, "WHERE r.state <> 'ended' ORDER BY r.id")
}

// sameRule reports whether two runs are of one rule.
func sameRule(a, b Run) bool {
	if a.AttributeID != 0 || b.AttributeID != 0 {
		return a.AttributeID == b.AttributeID
	}
	return slices.ContainsFunc(a.Rules, func(t string) bool { return slices.Contains(b.Rules, t) })
}
