package pipeline

// The form that asks for the household's attributes, which a provider may
// refuse: what it answered is kept by provider, model and form.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/settings"
)

// badRequest reports a 400 that may be about what was sent.
func badRequest(err error) bool {
	var e *ai.Error
	return errors.As(err, &e) && e.BadRequest
}

// formTrial is what the provider and model last answered to the form of set.
func (p *Pipeline) formTrial(ctx context.Context, c settings.AIChoice, set attributes.Set) (found, ok bool, message string, err error) {
	err = p.DB.R.QueryRowContext(ctx, `SELECT ok, message FROM form_trials WHERE provider = ? AND model = ? AND form = ?`,
		c.Provider, c.Model, []byte(classify.FormHash(set))).Scan(&ok, &message)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, "", nil
	}
	return err == nil, ok, message, err
}

func (p *Pipeline) formRefused(ctx context.Context, c settings.AIChoice, set attributes.Set) (bool, error) {
	found, ok, _, err := p.formTrial(ctx, c, set)
	return found && !ok, err
}

// showForm sets the attributes' health from what is known of the form filing
// would send now.
func (p *Pipeline) showForm(ctx context.Context) error {
	if p.Health == nil {
		return nil
	}
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return err
	}
	set, err := attributes.Load(ctx, p.DB.R)
	if err != nil {
		return err
	}
	found, ok, message, err := p.formTrial(ctx, cfg.Classify, set)
	if err != nil {
		return err
	}
	if hasAdded(set) && found && !ok {
		p.Health.SetFailed(health.Attributes, "", ai.Provider(cfg.Classify.Provider).Name()+" refused your attributes", message)
	} else {
		p.Health.Forget(health.Attributes)
	}
	return nil
}

// TryForm tries the form that asks for the household's attributes, unless it is
// already known to work. It returns at once; one trial runs at a time. Call it
// when the attributes, the provider, the model or the key change.
func (p *Pipeline) TryForm(ctx context.Context) { p.tryForm(ctx, false) }

// tryForm is TryForm; with force a form known to work is tried again, as after
// a document it was refused for.
func (p *Pipeline) tryForm(ctx context.Context, force bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tryAgain, p.tryForce = true, p.tryForce || force
	if p.trying {
		return
	}
	p.trying = true
	go func() {
		for {
			p.mu.Lock()
			if !p.tryAgain || ctx.Err() != nil {
				p.trying, p.tryAgain, p.tryForce = false, false, false
				p.mu.Unlock()
				return
			}
			force := p.tryForce
			p.tryAgain, p.tryForce = false, false
			p.mu.Unlock()
			if err := p.trial(ctx, force); err != nil && ctx.Err() == nil {
				slog.Warn("could not try the form of the attributes", "err", err)
			}
		}
	}()
}

// trial runs outside the job runner, so a panic ends here and not the program.
func (p *Pipeline) trial(ctx context.Context, force bool) (err error) {
	defer func() {
		if v := recover(); v != nil {
			slog.Error("trial of the form panicked", "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			err = fmt.Errorf("trial panicked: %v", v)
		}
	}()
	return p.tryOnce(ctx, force)
}

func (p *Pipeline) tryOnce(ctx context.Context, force bool) error {
	cfg, err := p.Settings.AI(ctx)
	if err != nil {
		return err
	}
	set, err := attributes.Load(ctx, p.DB.R)
	if err != nil {
		return err
	}
	found, ok, _, err := p.formTrial(ctx, cfg.Classify, set)
	if err != nil {
		return err
	}
	c, err := p.client(ctx, cfg.Classify)
	if errors.Is(err, ErrNoKey) || !hasAdded(set) || found && ok && !force {
		return p.showForm(ctx)
	}
	if err != nil {
		return err
	}
	if err := p.Limiter.Acquire(ctx); err != nil {
		return err
	}
	answer := func() error {
		defer p.Limiter.Release()
		return classify.Try(ctx, c, cfg.Classify.Model, set)
	}()
	message := ""
	switch {
	case badRequest(answer):
		message = answer.Error()
	case answer != nil:
		// Says nothing about the form.
		return errors.Join(answer, p.showForm(ctx))
	}
	err = p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO form_trials (provider, model, form, ok, message, at) VALUES (?, ?, ?, ?, ?, ?)`,
			cfg.Classify.Provider, cfg.Classify.Model, []byte(classify.FormHash(set)), answer == nil, message, p.Now().Unix())
		return err
	})
	if err != nil {
		return err
	}
	return p.showForm(ctx)
}
