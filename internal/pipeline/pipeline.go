// Package pipeline holds the job handlers that turn a stored file into a
// searchable, classified document: extract, ocr, classify and embed. Each
// handler records its result and queues the next in one transaction, and none
// holds a transaction across an AI call or a render.
package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/copies"
	"github.com/rossetv/archive/internal/copycheck"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
)

// Job kinds, in the order a document passes through them.
const (
	KindExtract  = "extract"
	KindOCR      = "ocr"
	KindClassify = "classify"
	KindEmbed    = "embed"
)

// Processing steps shown while a document is being worked on.
const (
	stepReading     = "text"
	stepClassifying = "classifying"
	stepFiling      = "filing"
)

// What the person can fix by hand when a document needs a look.
const (
	fixRetry  = "retry"
	fixDate   = "date"
	fixSender = "sender"
)

// reasonProviderDown is shown on a document whose AI call failed for a
// reason that may pass; the retry that follows takes it back to processing.
const reasonProviderDown = store.ReasonProviderDown

const reasonNoKey = "Set a model and its key in Settings"

// reasonUnsure is shown where the model was unsure and did not say of what.
const reasonUnsure = "The details may be wrong"

// reasonBadDate is shown where the document's date was read as one that cannot be.
const reasonBadDate = "The date on this document could not be used"

// reasonGaveUp says a job ran out of tries. One the AI had stopped was waiting
// for the provider all along.
const reasonGaveUp = "Processing failed after several tries"

// fileAttempts is how many tries a file that cannot be read gets: waiting does
// not change it, unlike a provider outage.
const fileAttempts = 3

// errFile marks a failure of reading the stored file itself.
var errFile = errors.New("the file could not be read")

// errUnlock marks a failure of trying the remembered passwords on a locked PDF.
var errUnlock = errors.New("the remembered passwords could not be tried")

// fileProblem marks err, from opening, decoding or rendering the stored file,
// as one that is retried only a few times. A stop, or the PDF engine having
// been shut down, is passed through: neither names the file.
func fileProblem(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, pdf.ErrClosed) {
		return err
	}
	return jobs.Limited(fmt.Errorf("%w: %w", errFile, err), fileAttempts)
}

// mayPass reports whether err, from a page of a PDF, is one that the job's next
// try may not meet, and there is one: the machine or the disk had a bad moment.
func mayPass(err error, job jobs.Job) bool {
	return (errors.Is(err, pdf.ErrTooSlow) || errors.Is(err, pdf.ErrUnread)) && job.LimitedTries()+1 < fileAttempts
}

// ErrBusy answers a rerun of a document that is being processed.
var ErrBusy = errors.New("pipeline: document is being processed")

// ErrNoKey means no usable key or model is set for the provider asked for.
var ErrNoKey = errors.New("pipeline: no key or model set")

// PDFOpener opens a stored PDF; the PDF engine is the one implementation, and
// a test stands in for it to make opening fail.
type PDFOpener interface {
	Open(ctx context.Context, path string) (*pdf.Doc, error)
}

// Deps are what the handlers need.
type Deps struct {
	DB       *db.DB
	Settings *settings.Store
	Files    *files.Store
	PDF      PDFOpener
	// Heavy is the one slot shared with every other image and PDF decode.
	Heavy imaging.Heavy
	Queue *jobs.Queue
	// Limiter caps AI calls in flight; New makes one when nil.
	Limiter *jobs.Limiter
	// Client returns the client for a provider ("anthropic" or "openai"), or
	// an error wrapping ErrNoKey when no key is set.
	Client func(ctx context.Context, provider string) (*ai.Client, error)
	// Copies holds a second scan of a paper before it is filed; nil checks nothing.
	Copies *copycheck.Service
	// Health, when set, shows a provider as failing while its calls fail.
	Health *health.Registry
	// Unlock, when set, tries the owner's remembered passwords on a paper that
	// has just come in; true once its file is replaced.
	Unlock func(ctx context.Context, id int64) (bool, error)
	Now    func() time.Time
}

// Pipeline runs the document jobs.
type Pipeline struct {
	// scopes keeps what instructions can change, under mu.
	scopes map[string]reprocess.Scope
	Deps
	mu   sync.Mutex
	seen *inUse // nil until first looked at
	// pictures is the room for the page pictures that readings have in memory,
	// in bytes and across all papers, so that a provider refusing them, which
	// keeps them waiting, cannot fill the memory.
	pictures *semaphore.Weighted
	// decoding is held by the jobs that open or draw a stored file. They all want
	// the one decode slot, which goes to whoever waited longest: a person opening
	// a page waits behind these few and not behind every job there is.
	decoding *semaphore.Weighted
	// naming is the turn of the one paper that may make new names: it lasts until
	// they are written, so that the next paper is given them.
	naming turn
	// What is asked of a PDF's page; a test replaces them to fail.
	hasImage   func(doc *pdf.Doc, ctx context.Context, page int) (bool, error)
	pageText   func(doc *pdf.Doc, ctx context.Context, page int) (pdf.Text, error)
	pageImages func(doc *pdf.Doc, ctx context.Context, page int) ([][]byte, error)
	worked     func(doc *pdf.Doc) time.Duration

	wakeFill chan struct{}
	// The last pause of the fill for a provider that is down, 0 when it answers.
	// Only Fill touches it.
	fillPause time.Duration
	fillWait  time.Duration // fillCallWait, shorter in a test
	// The attribute and document Fill is on, under mu: a run does not ask for
	// them meanwhile, or the answer would be paid for twice.
	filling [2]int64
	// Whether a form is being tried, and what was asked for meanwhile.
	trying, tryAgain, tryForce bool
}

// New returns a pipeline over d.
func New(d Deps) *Pipeline {
	if d.Limiter == nil {
		d.Limiter = jobs.NewGrowingLimiter(leastCalls, mostCalls)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Pipeline{Deps: d, hasImage: (*pdf.Doc).HasImage, pageText: (*pdf.Doc).PageText, pageImages: (*pdf.Doc).PageJPEGs,
		worked: (*pdf.Doc).Worked, pictures: semaphore.NewWeighted(pictureRoom), decoding: semaphore.NewWeighted(decoders), wakeFill: make(chan struct{}, 1), fillWait: fillCallWait}
}

// Handlers returns the job handlers by kind, for jobs.Runner.
func (p *Pipeline) Handlers() map[string]jobs.Handler {
	handlers := map[string]jobs.Handler{
		KindExtract:  p.extract,
		KindOCR:      p.ocr,
		KindClassify: p.classify,
		KindEmbed:    p.embed,
	}
	for kind, run := range handlers {
		handlers[kind] = func(ctx context.Context, j jobs.Job) error {
			if err := p.putOffTrashed(ctx, j.DocumentID); err != nil {
				return err
			}
			return run(ctx, j)
		}
	}
	return handlers
}

// putOffTrashed parks the job of a document in the Trash, so that no more is
// spent on it until it is taken out.
func (p *Pipeline) putOffTrashed(ctx context.Context, id int64) error {
	var trashed bool
	err := p.DB.R.QueryRowContext(ctx, `SELECT trashed_at IS NOT NULL FROM documents WHERE id = ?`, id).Scan(&trashed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err == nil && trashed {
		return jobs.Park()
	}
	return err
}

// SecretClients builds the Client dependency from the stored provider keys.
// Options (a test server's base URL, say) go to every client made.
func SecretClients(s *secrets.Store, opts ...ai.Option) func(context.Context, string) (*ai.Client, error) {
	return func(ctx context.Context, provider string) (*ai.Client, error) {
		name, host := secrets.AnthropicKey, secrets.AnthropicHost
		switch ai.Provider(provider) {
		case ai.Anthropic:
		case ai.OpenAI:
			name, host = secrets.OpenAIKey, secrets.OpenAIHost
		default:
			return nil, ErrNoKey
		}
		key, err := s.Use(ctx, name, host)
		if errors.Is(err, secrets.ErrNeedsReentry) || errors.Is(err, secrets.ErrHostMismatch) {
			return nil, ErrNoKey
		}
		if err != nil {
			return nil, err
		}
		return ai.New(ai.Provider(provider), key, opts...), nil
	}
}

// OnFailed is the jobs.Runner hook for a job that failed for good: the
// document stays stored and shows as needing a look.
func (p *Pipeline) OnFailed(j jobs.Job, err error) {
	// On its last try a job is failed even by a provider that only asks to wait.
	if wait, ok := asksToWait(err); ok && !p.jobWaitedLongEnough(j) {
		p.putBack(j, wait)
		return
	}
	slog.Error("job failed", "kind", j.Kind, "document", j.DocumentID, "err", err)
	ctx := context.Background()
	// The paper still waits for its password, and must show where to type it.
	if errors.Is(err, errUnlock) {
		if werr := p.needsLook(ctx, j.DocumentID, store.ReasonLocked, ""); werr != nil {
			slog.Error("could not mark failed document", "document", j.DocumentID, "err", werr)
		}
		return
	}
	if j.Kind == KindEmbed && !p.processing(ctx, j.DocumentID) {
		return
	}
	var pl struct {
		Restore *filed `json:"restore"`
	}
	payloadOf(j, &pl)
	// A file that cannot be read, or stops the process, must say so.
	if pl.Restore != nil && !errors.Is(err, jobs.ErrInterrupted) && !errors.Is(err, errFile) {
		restored := false
		werr := p.DB.Write(ctx, func(tx *sql.Tx) (werr error) {
			var e *ai.Error
			outage := errors.As(err, &e) && e.Kind == ai.Temporary
			restored, werr = p.restoreIfNothingRead(ctx, tx, j.DocumentID, pl.Restore, false, outage)
			return werr
		})
		if werr == nil && restored {
			return
		}
	}
	reason, fix := reasonGaveUp, fixRetry
	switch {
	case errors.Is(err, jobs.ErrInterrupted):
		reason, fix = "This file stopped Archive while processing; it was set aside", ""
	case errors.Is(err, errFile):
		reason = "This file could not be read"
	case errors.Is(err, imaging.ErrTooSlow):
		reason = "Reading this picture took too long. Try again, or add a smaller copy of it."
	}
	if werr := p.needsLook(ctx, j.DocumentID, reason, fix); werr != nil {
		slog.Error("could not mark failed document", "document", j.DocumentID, "err", werr)
	}
}

// OnRetry is the jobs.Runner hook for a job that will run again.
func (p *Pipeline) OnRetry(j jobs.Job, err error, next time.Time) {
	if wait, ok := asksToWait(err); ok && !p.jobWaitedLongEnough(j) {
		slog.Warn("job waits for its provider", "kind", j.Kind, "document", j.DocumentID, "err", err)
		p.putBack(j, wait)
		return
	}
	slog.Warn("job will retry", "kind", j.Kind, "document", j.DocumentID, "err", err, "next", next)
}

// needsLook marks the document as needing a person and ends its processing;
// it returns nil so a handler can return it as its result.
func (p *Pipeline) needsLook(ctx context.Context, id int64, reason, fix string) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE documents SET status = 'needs_look', step = ?, reason = ?, updated_at = ? WHERE id = ?`,
			fix, reason, p.Now().Unix(), id)
		return err
	})
}

// setStep shows which step a document is on while it is processing; it also
// takes a document waiting on the provider back to processing.
func (p *Pipeline) setStep(ctx context.Context, id int64, step string) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE documents SET status = 'processing', step = ?, reason = '', ai_blocked = 0, updated_at = ?
			WHERE id = ? AND (status = 'processing' OR (status = 'needs_look' AND reason = ?))`,
			step, p.Now().Unix(), id, reasonProviderDown)
		return err
	})
}

// next queues the following job inside the caller's transaction; the caller
// wakes the queue after commit.
func (p *Pipeline) next(ctx context.Context, tx *sql.Tx, id int64, kind string, payload any) error {
	_, err := p.Queue.Enqueue(ctx, tx, id, kind, payload)
	return err
}

// client returns the client for a configured choice, or ErrNoKey.
func (p *Pipeline) client(ctx context.Context, c settings.AIChoice) (*ai.Client, error) {
	if c.Provider == "" || c.Model == "" {
		return nil, ErrNoKey
	}
	return p.Deps.Client(ctx, c.Provider)
}

// aiFailure turns an error from setting up or making an AI call into a job
// result: a temporary one is returned to be retried, any other puts the
// document in needs-a-look and ends the job.
func (p *Pipeline) aiFailure(ctx context.Context, id int64, kind string, err error) error {
	// A provider that only asks to wait is no fault of the paper, which stays as
	// it is while its job goes back.
	if _, ok := asksToWait(err); ok && !p.runningWaitedLongEnough(ctx, id, kind) {
		return err
	}
	var e *ai.Error
	// A failed re-embed of a finished document must not take it back to needs-a-look.
	if kind == KindEmbed && !p.processing(ctx, id) {
		if errors.Is(err, ErrNoKey) || errors.As(err, &e) && e.Kind != ai.Temporary {
			slog.Warn("could not embed a document", "document", id, "err", err)
			return nil
		}
		return err
	}
	switch {
	case errors.Is(err, ErrNoKey):
		return p.blocked(ctx, id, reasonNoKey)
	case errors.As(err, &e) && e.Kind != ai.Temporary:
		return p.blocked(ctx, id, e.Message)
	}
	if errors.As(err, &e) {
		if werr := p.blocked(ctx, id, reasonProviderDown); werr != nil {
			return werr
		}
	}
	return err
}

// blocked is needsLook for a document the AI stopped, which saving the AI
// settings starts again.
func (p *Pipeline) blocked(ctx context.Context, id int64, reason string) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE documents SET status = 'needs_look', step = ?, reason = ?, ai_blocked = ?, updated_at = ? WHERE id = ?`,
			fixRetry, reason, stoppedByAI, p.Now().Unix(), id)
		return err
	})
}

// processing reports whether the document is still being processed, which
// includes waiting for the provider to return.
func (p *Pipeline) processing(ctx context.Context, id int64) bool {
	var one int
	err := p.DB.R.QueryRowContext(ctx, `SELECT 1 FROM documents WHERE id = ?
		AND (status = 'processing' OR (status = 'needs_look' AND reason = ?))`, id, reasonProviderDown).Scan(&one)
	return err == nil
}

// errStale marks a refusal of settings or a key that have since been saved
// over, so the job runs again with the new ones.
var errStale = errors.New("the AI settings changed during the call")

// reportCalls runs the AI calls of one step and reports the provider's health
// from the result; call makes each through request. document is the one the
// calls are about; cfg and c are what the job began with.
func (p *Pipeline) reportCalls(ctx context.Context, document int64, cfg settings.AI, provider string, c *ai.Client, call func() error) error {
	err := call()
	var e *ai.Error
	if errors.As(err, &e) && e.Kind != ai.Temporary && p.changed(ctx, cfg, provider, c) {
		return errStale
	}
	if p.Health == nil {
		return err
	}
	part := health.AIOpenAI
	if ai.Provider(provider) == ai.Anthropic {
		part = health.AIAnthropic
	}
	refusedInARow := 0
	// A refusal that names no fault of the key or the model is about the document.
	if errors.As(err, &e) && e.Kind == ai.Permanent && e.Summary != "" && e.Fault == "" {
		refusedInARow = p.Health.Refused(part, document)
	}
	switch {
	case err == nil:
		p.Health.Set(part, true, "")
		key := secrets.OpenAIKey
		if part == health.AIAnthropic {
			key = secrets.AnthropicKey
		}
		if merr := secrets.MarkUsed(ctx, p.DB, key); merr != nil {
			slog.Warn("could not record that a key works", "err", merr)
		}
	case errors.As(err, &e) && (e.Kind != ai.Permanent || e.NoModel):
		p.Health.SetFailed(part, e.Fault, e.Summary, e.Message)
	case refusedInARow >= 3:
		p.Health.SetFailed(part, health.FaultModel, ai.Provider(provider).Name()+" has refused several documents in a row; the model may be the cause, so choose another under Settings, AI.", e.Message)
	}
	return err
}

// changed reports whether the AI settings, or the provider's key, are no longer
// the ones c was made from.
func (p *Pipeline) changed(ctx context.Context, cfg settings.AI, provider string, c *ai.Client) bool {
	now, err := p.Settings.AI(ctx)
	if err != nil {
		return false
	}
	if now != cfg {
		return true
	}
	cur, err := p.Deps.Client(ctx, provider)
	if err != nil {
		return errors.Is(err, ErrNoKey)
	}
	return !cur.SameAs(c)
}

// document is the row a handler works from.
type document struct {
	id         int64
	sha, mime  string
	filename   string
	receivedAt string
	owner      int64
	bits       classify.Field
	held       bool // waits for a person to choose between two scans
}

// load reads a document; ok is false when it no longer exists.
func (p *Pipeline) load(ctx context.Context, id int64) (d document, ok bool, err error) {
	d.id = id
	var owner sql.NullInt64
	var bits int64
	err = p.DB.R.QueryRowContext(ctx, `SELECT sha256, mime, filename, received_at_address, owner_id, set_by_person, held
		FROM documents WHERE id = ?`, id).Scan(&d.sha, &d.mime, &d.filename, &d.receivedAt, &owner, &bits, &d.held)
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	d.owner, d.bits = owner.Int64, classify.Field(bits)
	return d, err == nil, err
}

// Resume sends documents left processing with no job to needs-a-look so they
// can be rerun, and queues embedding for documents that have none under the
// current model, or only vectors of an older kind. Call it once when the app starts.
func (p *Pipeline) Resume(ctx context.Context) error {
	if err := p.rescueStranded(ctx); err != nil {
		return err
	}
	// A refused form is still refused after a restart.
	if err := p.showForm(ctx); err != nil {
		return err
	}
	p.mu.Lock()
	first := p.seen == nil
	p.mu.Unlock()
	if first {
		if _, err := p.changes(ctx); err != nil {
			return err
		}
	}
	return p.Reembed(ctx)
}

// SettingsChanged is the settings.Store OnChange hook: saving the AI settings
// starts again the documents the AI stopped whose next step has another
// provider, model or key, and a new embedding model re-embeds every document.
func (p *Pipeline) SettingsChanged(ctx context.Context, key string) {
	if key != settings.KeyAI {
		return
	}
	ctx = context.WithoutCancel(ctx)
	changed, err := p.changes(ctx)
	if err == nil {
		// Restarting comes first: Resume leaves alone a document that is processing.
		err = errors.Join(p.restartBlocked(ctx, &changed, ""), p.Resume(ctx))
	}
	if err != nil {
		slog.Error("could not apply the AI settings", "err", err)
	}
}

// RestartStopped starts again the documents that stopped for a provider's key,
// account or connection: an account topped up at the provider changes nothing
// here. What a model or a document was refused for waits for another model, or
// for a person to retry it.
func (p *Pipeline) RestartStopped(ctx context.Context, provider ai.Provider) {
	ctx = context.WithoutCancel(ctx)
	if err := errors.Join(p.restartBlocked(ctx, nil, provider), p.reembedFinished(ctx, provider)); err != nil {
		slog.Error("could not restart the documents the AI stopped", "err", err)
	}
}

// restartBlocked queues the documents the AI stopped from the step that failed,
// those in the Trash too, whose jobs wait until they are taken out. With changed
// nil they are the ones stoppedFor provider, never one whose unread pages were
// given up on: reading those is paid for again.
// One a person has accepted with no text is read as well. It is the archive
// acting, not a person, so no one's scope applies.
func (p *Pipeline) restartBlocked(ctx context.Context, changed *steps, provider ai.Provider) error {
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return err
	}
	err = p.DB.Write(ctx, func(tx *sql.Tx) error {
		// An accepted document keeps why it had stopped with its acceptance.
		rows, err := tx.QueryContext(ctx, `SELECT d.id, d.status = 'ready', d.ai_blocked, d.step, d.reason,
			CASE WHEN d.status = 'ready' THEN COALESCE((SELECT json_extract(h.old, '$.reason') FROM history h
				WHERE h.document_id = d.id AND h.field = 'confirmed' ORDER BY h.id DESC LIMIT 1), '') ELSE d.reason END,
			`+withText+`, `+filedByAI+` FROM documents d WHERE d.ai_blocked <> 0
			AND (d.status = 'needs_look' OR d.status = 'ready' AND NOT EXISTS (SELECT 1 FROM pages g WHERE g.document_id = d.id AND TRIM(g.text) <> ''))
			AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state = 'running')`)
		if err != nil {
			return err
		}
		type stopped struct {
			id       int64
			accepted bool // by a person, with no text
			blocked  int
			stopped  string // why the AI had stopped it
			was      filed
			// What it has so far, which says what its restart runs on.
			hasText, classified bool
		}
		var docs []stopped
		for rows.Next() {
			var d stopped
			if err := rows.Scan(&d.id, &d.accepted, &d.blocked, &d.was.Step, &d.was.Reason, &d.stopped, &d.hasText, &d.classified); err != nil {
				_ = rows.Close()
				return err
			}
			docs = append(docs, d)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, d := range docs {
			kind, step, _, payload, err := p.rerunPlan(ctx, tx, d.id, "retry")
			if err != nil {
				return err
			}
			// Proving a key changes nothing that was read or given up on, so a filing
			// that stopped is all that is done again.
			if changed == nil && d.hasText {
				if kind, step, payload, err = stoppedFiling(ctx, tx, d.id, kind, step, payload); err != nil {
					return err
				}
			}
			unasked := d.blocked == pagesNeverAsked && cfg.OCR.Provider == string(provider)
			if changed == nil && !unasked && (d.blocked != stoppedByAI || !stoppedFor(d.stopped, kind, cfg, provider)) {
				continue
			}
			leftPages := d.blocked == pagesLeftByAI || d.blocked == pagesNeverAsked
			if !changed.restarts(kind, leftPages || d.accepted, d.hasText, d.classified) {
				continue
			}
			// Reading it replaces the acceptance, which must not be undone after.
			if d.accepted {
				res, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, field) VALUES (?, ?, 'reread')`, d.id, p.Now().Unix())
				if err != nil {
					return err
				}
				if d.was.Entry, err = res.LastInsertId(); err != nil {
					return err
				}
				d.was.Accepted = true
			}
			if kind == KindExtract {
				// A payload here asks for a forced read that was left unfinished.
				forced := payload != nil
				pl := extractPayload{ForceOCR: forced, KeepBlank: true}
				if d.accepted || leftPages && !forced {
					if d.was.Missed, err = missedPages(ctx, tx, d.id); err != nil {
						return err
					}
					pl.Restore = &d.was
				}
				payload = pl
			}
			if err := p.requeue(ctx, tx, d.id, kind, step, payload); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		p.Queue.Wake()
	}
	return err
}

// stoppedFor reports whether a document stopped at a job of kind for something
// that a working key and account of provider put right.
func stoppedFor(reason, kind string, cfg settings.AI, provider ai.Provider) bool {
	for _, refusal := range append([]string{ai.OutOfCredit, ai.SpendCapped}, ai.KeyRefusals...) {
		if strings.HasPrefix(reason, provider.Name()+refusal) {
			return true
		}
	}
	if reason != reasonProviderDown && reason != reasonNoKey && reason != reasonGaveUp {
		return false
	}
	// These name no provider: it is the one set for the step the document is at.
	at := map[string][]settings.AIChoice{KindExtract: {cfg.OCR, cfg.Classify}, KindOCR: {cfg.OCR}, KindClassify: {cfg.Classify}, KindEmbed: {cfg.Embed}}
	return slices.ContainsFunc(at[kind], func(c settings.AIChoice) bool { return c.Provider == string(provider) })
}

// stoppedFiling gives the plan for the document's newest job when that filed or
// embedded it, and the one given otherwise.
func stoppedFiling(ctx context.Context, tx *sql.Tx, id int64, kind, step string, payload any) (string, string, any, error) {
	var last, had string
	// A job started anew has not been waiting.
	err := tx.QueryRowContext(ctx, `SELECT kind, json_remove(payload, '$.waiting_since') FROM jobs WHERE document_id = ? ORDER BY id DESC LIMIT 1`, id).Scan(&last, &had)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return "", "", nil, err
	case last == KindClassify:
		return last, stepClassifying, json.RawMessage(had), nil
	case last == KindEmbed:
		return last, stepFiling, nil, nil
	}
	return kind, step, payload, nil
}

// ReadAfresh queues a document to be read from the start, inside the caller's
// transaction; the caller wakes the queue after commit.
func (p *Pipeline) ReadAfresh(ctx context.Context, tx *sql.Tx, id int64) error {
	return p.requeue(ctx, tx, id, KindExtract, stepReading, nil)
}

// requeue replaces the document's queued jobs with a new chain starting at kind.
func (p *Pipeline) requeue(ctx context.Context, tx *sql.Tx, id int64, kind, step string, payload any) error {
	now := p.Now().Unix()
	// One job chain per document: claiming runs in this same writer, so a job
	// still queued here cannot start once it is deleted.
	if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE document_id = ? AND state = 'queued'`, id); err != nil {
		return err
	}
	if f, _ := payload.(map[string]bool); f["force_ocr"] { // a forced read stays pending until it finishes
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO reread (document_id, started_at) VALUES (?, ?)`, id, now); err != nil {
			return err
		}
	}
	open, all, err := openDetails(ctx, tx, id)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET status = 'processing', step = ?, reason = '', ai_blocked = 0, updated_at = ? WHERE id = ?`, step, now, id); err != nil {
		return err
	}
	// What the document waits to have confirmed is a guess from here on, as the
	// question about it goes.
	if all || len(open) > 0 {
		keys, err := p.unconfirmed(ctx, tx, id)
		if err != nil {
			return err
		}
		if !all {
			keys = slices.DeleteFunc(keys, func(key string) bool { return !slices.Contains(open, key) })
		}
		if err := store.SetUnsure(ctx, tx, id, store.Unsure{Guessed: keys}); err != nil {
			return err
		}
	}
	return p.next(ctx, tx, id, kind, payload)
}

// openDetails are the details that a document waits to be told about, or all of
// them after a poor reading that asks about none. The doubts that a document
// keeps while it waits for something else, or for nothing, are answered.
func openDetails(ctx context.Context, tx *sql.Tx, id int64) (keys []string, all bool, err error) {
	var step, reason, stored string
	var doubt bool
	err = tx.QueryRowContext(ctx, `SELECT step, reason, doubts, doubt FROM documents WHERE id = ? AND status = 'needs_look'`, id).
		Scan(&step, &reason, &stored, &doubt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	unread, err := missedPages(ctx, tx, id)
	if err != nil {
		return nil, false, err
	}
	if !doubt && step != fixDate && step != fixSender && (len(unread) == 0 || reason != store.UnreadReason(unread)) {
		return nil, false, nil
	}
	doubts, err := storedDoubts(stored)
	if err != nil {
		slog.Warn("could not read a document's questions", "document", id, "err", err)
	}
	for _, q := range doubts {
		keys = append(keys, q.Field)
	}
	// A sender taken off a document that was filed says nothing of the rest.
	return keys, len(keys) == 0 && (doubt || step == fixSender && reason != "The sender is missing"), nil
}

// unconfirmed are the details that hold a value no person has set, on a document
// that is being processed.
func (p *Pipeline) unconfirmed(ctx context.Context, tx *sql.Tx, id int64) ([]string, error) {
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return nil, err
	}
	all := []string{"title", "date"}
	for _, a := range set {
		all = append(all, a.Key)
	}
	f, err := p.lookAt(ctx, tx, reprocess.Run{Scope: reprocess.Scope{Details: all}}, id)
	return slices.DeleteFunc(f.details, func(key string) bool { return isEmpty(f.current[key]) }), err
}

// rescueStranded moves documents that are processing with no queued or
// running job, which nothing else would ever finish, to needs-a-look.
func (p *Pipeline) rescueStranded(ctx context.Context) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE documents SET status = 'needs_look', step = ?, reason = ?, updated_at = ?
			WHERE status = 'processing' AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = documents.id AND j.state IN ('queued','running'))`,
			fixRetry, "Processing was interrupted", p.Now().Unix())
		return err
	})
}

// Rerun queues the pages to be read again (what "text", which then
// classifies), the document to be classified again (what "classify"; one with no
// pages yet is read first) or the step that failed to be run again (what "retry";
// a re-read that did not finish is read again, from the first page not yet staged)
// for each id the principal may edit, and returns how many it queued and how many it refused because a
// job of theirs is running or the document is still processing. Ids that are
// missing, out of scope or in the Trash are skipped. Jobs still queued are
// replaced by the new chain.
func (p *Pipeline) Rerun(ctx context.Context, pr authz.Principal, ids []int64, what string, limit int) (queued, busy int, err error) {
	switch what {
	case "text", "classify", "retry":
	default:
		return 0, 0, fmt.Errorf("%w: unknown rerun %q", store.ErrInvalid, what)
	}
	if !pr.Has(authz.View) {
		return 0, 0, store.ErrNotFound
	}
	if !pr.Has(authz.Edit) {
		return 0, 0, store.ErrForbidden
	}
	if limit <= 0 {
		limit = limits.WebBulkCap
	}
	if len(ids) == 0 || len(ids) > limit {
		return 0, 0, fmt.Errorf("%w: between 1 and %d ids", store.ErrInvalid, limit)
	}
	vis, args := authz.Visible(pr, "d", authz.Live)
	var retried []string // the files of the documents queued
	err = p.DB.Write(ctx, func(tx *sql.Tx) error {
		queued, busy, retried = 0, 0, nil
		now := p.Now().Unix()
		for _, id := range ids {
			// A document still 'processing' has a chain queued or running: a second
			// rerun must not delete it. A queued embed alone leaves it 'ready'.
			var running bool
			var held bool
			var sha string
			err := tx.QueryRowContext(ctx, `SELECT d.status = 'processing' OR EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = d.id AND j.state = 'running'), `+query.Held("d")+`, d.sha256
				FROM documents d WHERE d.id = ? AND `+vis,
				append([]any{id}, args...)...).Scan(&running, &held, &sha)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			// To whoever may not answer it, a paper that waits is one still being
			// processed.
			if held && !running {
				pair, err := copies.Asked(ctx, tx, pr, id)
				if err != nil {
					return err
				}
				running = pair == nil
			}
			if running {
				busy++
				continue
			}
			kind, step, field, payload, err := p.rerunPlan(ctx, tx, id, what)
			if err != nil {
				return err
			}
			if what == "text" || what == "classify" {
				if err := clearReread(ctx, tx, id); err != nil {
					return err
				}
			}
			// Pages the model could not read, and that a person now has it try again,
			// are not tried once more by every Retry all.
			if kind == KindExtract {
				if _, err := tx.ExecContext(ctx, `UPDATE documents SET unread_retried = 1
					WHERE id = ? AND status = 'needs_look' AND ai_blocked <> ? AND missed_pages <> '[]'`, id, stoppedByAI); err != nil {
					return err
				}
			}
			if err := p.requeue(ctx, tx, id, kind, step, payload); err != nil {
				return err
			}
			var user any
			if pr.UserID != 0 {
				user = pr.UserID
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO history (document_id, at, user_id, via_claude, field) VALUES (?, ?, ?, ?, ?)`,
				id, now, user, pr.ViaClaude, field); err != nil {
				return err
			}
			queued++
			retried = append(retried, sha)
		}
		// Before the commit lets the new jobs be taken.
		for _, sha := range retried {
			if err := pdf.ForgetSlow(p.Files, p.Heavy, sha); err != nil {
				slog.Warn("could not forget a slow photo", "sha", sha, "err", err)
			}
		}
		return nil
	})
	if err == nil {
		p.Queue.Wake()
	}
	return queued, busy, err
}

// filedByAI holds once the AI has set something on the document d.
const filedByAI = `EXISTS (SELECT 1 FROM history h WHERE h.document_id = d.id AND ` + copies.ByAI + `)`

// rerunPlan says which job starts a rerun of the document. "retry" picks the
// step that failed: reading when the pages are missing or incomplete,
// embedding when only that is missing, classifying otherwise.
func (p *Pipeline) rerunPlan(ctx context.Context, tx *sql.Tx, id int64, what string) (kind, step, field string, payload any, err error) {
	switch what {
	case "text":
		return KindExtract, stepReading, "reread", map[string]bool{"force_ocr": true}, nil
	case "classify":
		var pages int
		if err = tx.QueryRowContext(ctx, `SELECT pages FROM documents WHERE id = ?`, id).Scan(&pages); err != nil {
			return
		}
		// Nothing to file from. As "reread", nobody's remembered password opens it.
		if pages == 0 {
			return KindExtract, stepReading, "reread", nil, nil
		}
		return KindClassify, stepClassifying, "reclassify", nil, nil
	}
	var rereading bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM reread WHERE document_id = ?)`, id).Scan(&rereading); err != nil {
		return
	}
	if rereading {
		return KindExtract, stepReading, "reread", map[string]bool{"force_ocr": true}, nil
	}
	var hasText, unread, classified, waiting bool
	err = tx.QueryRowContext(ctx, `SELECT `+withText+`, d.missed_pages <> '[]',
			`+filedByAI+`,
			d.awaiting_rules
		FROM documents d WHERE d.id = ?`, id).Scan(&hasText, &unread, &classified, &waiting)
	if err != nil {
		return
	}
	// Extract finds what is left to read.
	if !hasText || unread {
		return KindExtract, stepReading, "reread", nil, nil
	}
	// Embedding alone ends in Ready, which a document still waiting for the rules must not.
	if classified && !waiting {
		cfg, err := p.Settings.AI(ctx)
		if err != nil {
			return "", "", "", nil, err
		}
		if model := embedModel(cfg); model != "" {
			var embedded bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM embeddings WHERE document_id = ? AND model = ? AND prep = ?)`,
				id, model, search.Prep).Scan(&embedded); err != nil {
				return "", "", "", nil, err
			}
			if !embedded {
				return KindEmbed, stepFiling, "reclassify", nil, nil
			}
		}
	}
	return KindClassify, stepClassifying, "reclassify", nil, nil
}

// AskCopies makes the one call that compares two scans, with the model that
// reads them. A failure is the caller's to bear: it is shown on no paper.
func (p *Pipeline) AskCopies(ctx context.Context, bytes int, call func(*ai.Client, string) (ai.Usage, error)) error {
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return err
	}
	c, err := p.client(ctx, cfg.OCR)
	if err != nil {
		return err
	}
	var used ai.Usage
	err = p.request(ctx, cfg.OCR.Provider, 0, func() (err error) {
		used, err = call(c, cfg.OCR.Model)
		return err
	})
	p.used(ctx, ai.Provider(cfg.OCR.Provider), cfg.OCR.Model, "copy", bytes, used)
	return err
}

// payloadOf decodes a job's payload, ignoring a missing or empty one.
func payloadOf(j jobs.Job, v any) {
	_ = json.Unmarshal(j.Payload, v)
}
