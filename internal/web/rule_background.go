package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/rulecheck"
)

const (
	// A page open after a save asks first, and shows that it is waiting.
	ruleLookDelay = 10 * time.Second
	ruleLookEvery = time.Hour
)

// ruleSignals is what a save and the checks tell each other. A nil one, of a
// settingsAPI with no checks, does nothing.
type ruleSignals struct {
	mu   sync.Mutex // keeps a check's pruning out of a save
	wake chan struct{}
}

func (g *ruleSignals) hold() (release func()) {
	if g == nil {
		return func() {}
	}
	g.mu.Lock()
	return sync.OnceFunc(g.mu.Unlock)
}

func (g *ruleSignals) look() {
	if g == nil {
		return
	}
	select {
	case g.wake <- struct{}{}:
	default:
	}
}

// WakeRules tells CheckRules there may be rules to check. It never blocks.
func (set *Settings) WakeRules() { set.advice.rules.look() }

// CheckRules has the AI look through the rules unasked, one at a time, until ctx
// ends: after a start, after each wake and every hour.
func (set *Settings) CheckRules(ctx context.Context) {
	delay := set.advice.RuleLookDelay
	if delay == 0 {
		delay = ruleLookDelay
	}
	next := time.NewTimer(delay)
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-set.advice.rules.wake:
			next.Reset(delay)
		case <-next.C:
			set.advice.lookThrough(ctx)
			next.Reset(ruleLookEvery)
		}
	}
}

// lookThrough checks every rule that wants it, until there is none left or
// something would stop the next check too. It runs outside the job runner, so a
// panic is caught here.
func (s *ruleAdvice) lookThrough(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			slog.Error("rule check panicked", "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
		}
	}()
	// Once each: a rule that stayed due must not be paid for again and again.
	s.mu.Lock()
	seen := map[ruleKey]bool{}
	maps.Copy(seen, s.unstored)
	refused := s.refused
	s.mu.Unlock()
	if refused != nil && !s.aiChanged(ctx, *refused) {
		return
	}
	for ctx.Err() == nil {
		ready, _, err := s.aiState(ctx)
		if err == nil && !ready {
			return
		}
		var job ruleJob
		var ok bool
		if err == nil {
			job, ok, err = s.wanted(ctx, seen)
		}
		if err != nil {
			slog.Warn("web: look for rules to check", "err", err)
			return
		}
		if !ok {
			return
		}
		seen[job.key] = true
		f, err := s.join(ctx, job, true)
		if err != nil || stopsLooking(f) {
			return
		}
	}
}

// stopsLooking reports whether what befell f would befall the next check too:
// the provider's trouble, a wait as long again, an answer lost on the way, or a
// failure of our own. An answer that could not be used, and a request refused,
// are the rule's own.
func stopsLooking(f *ruleFlight) bool {
	var e *ai.Error
	switch {
	case f.err == nil:
		return false
	case rulecheck.ProviderTrouble(f.err), errors.Is(f.err, context.DeadlineExceeded),
		errors.As(f.err, &e) && e.Lost:
		return true
	}
	return !f.advice.Asked || !f.advice.Failed
}

// wanted is the first rule to check that is not in seen: the numbered ones
// first, then those of the attributes that are on, then the plain-language
// collection rules.
func (s *ruleAdvice) wanted(ctx context.Context, seen map[ruleKey]bool) (ruleJob, bool, error) {
	now := s.now()
	ofList := func(list rulecheck.List) (ruleJob, bool, error) {
		rules, err := plainRules(ctx, s.DB.R, list)
		if err != nil {
			return ruleJob{}, false, err
		}
		advice, err := rulecheck.ForRules(ctx, s.DB, list, rules)
		if err != nil {
			return ruleJob{}, false, err
		}
		for i, a := range advice {
			if job := s.listJob(list, rules, i); a.Wanted(now) && !seen[job.key] {
				return job, true, nil
			}
		}
		return ruleJob{}, false, nil
	}
	if job, ok, err := ofList(rulecheck.Filing); ok || err != nil {
		return job, ok, err
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return ruleJob{}, false, err
	}
	for _, a := range set {
		if !a.On() {
			continue
		}
		draft := attributeDraft(a)
		advice, err := rulecheck.ForAttribute(ctx, s.DB, draft)
		if err != nil {
			return ruleJob{}, false, err
		}
		if job := s.attributeJob(draft); advice.Wanted(now) && !seen[job.key] {
			return job, true, nil
		}
	}
	return ofList(rulecheck.Collection)
}

func attributeDraft(a attributes.Attribute) rulecheck.Draft {
	return rulecheck.Draft{Key: a.Key, Name: a.Name, Kind: a.Kind, Rule: a.Rule}
}
