package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

const (
	// maxRuleChecks is how many rules may be with the AI at once.
	maxRuleChecks    = 3
	ruleCheckTimeout = time.Minute
)

// plainRules reads the plain-language rules of list. The other collection rules
// hold addresses and names, which never go to a provider.
func (s *settingsAPI) plainRules(ctx context.Context, list rulecheck.List) ([]string, error) {
	if list == rulecheck.Filing {
		rules, err := storedRules(ctx, s.DB.R)
		out := make([]string, len(rules))
		for i, r := range rules {
			out[i] = r.Text
		}
		return out, err
	}
	rows, err := s.DB.R.QueryContext(ctx, `SELECT value FROM collection_rules WHERE kind = ? ORDER BY position, id`, collections.AI)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, rows.Err()
}

// pruneAdvice forgets the advice on rules a save has removed. The save stands
// whether or not this works.
func (s *settingsAPI) pruneAdvice(ctx context.Context, list rulecheck.List) {
	ctx = context.WithoutCancel(ctx)
	rules, err := s.plainRules(ctx, list)
	if err == nil {
		err = rulecheck.Prune(ctx, s.DB, list, rules)
	}
	if err != nil {
		slog.Error("web: prune rule advice", "list", list, "err", err)
	}
}

// ruleAdvice serves the advice on rules and holds the checks now running.
type ruleAdvice struct {
	*settingsAPI
	mu      sync.Mutex
	flights map[ruleKey]*ruleFlight
}

type ruleKey struct {
	list rulecheck.List
	text string
}

// ruleFlight is one running check; its answer is read once done is closed.
type ruleFlight struct {
	done   chan struct{}
	advice rulecheck.Advice
	err    error
}

// mayAdvise answers the request with a refusal unless its sender may change
// the rules of list.
func mayAdvise(w http.ResponseWriter, r *http.Request, list rulecheck.List) bool {
	switch list {
	case rulecheck.Filing:
		return true // the route's permission is that of the rules' save
	case rulecheck.Collection:
		if p, _ := PrincipalFrom(r.Context()); !seesEverything(p) {
			settingsFail(w, sightRefusal(p, errNeedsAllCollections))
			return false
		}
		return true
	}
	settingsFail(w, settingsBad("unknown list"))
	return false
}

// named reads a request about one rule, and finds it among those stored now.
func (s *ruleAdvice) named(w http.ResponseWriter, r *http.Request) (list rulecheck.List, rules []string, i int, ok bool) {
	var req api.RuleAdviceRequest
	if !settingsDecode(w, r, &req) {
		return "", nil, 0, false
	}
	list = rulecheck.List(req.List)
	if !mayAdvise(w, r, list) {
		return "", nil, 0, false
	}
	rules, err := s.plainRules(r.Context(), list)
	if err != nil {
		settingsFail(w, err)
		return "", nil, 0, false
	}
	text := strings.TrimSpace(req.Text)
	i = slices.IndexFunc(rules, func(rule string) bool { return strings.TrimSpace(rule) == text })
	if i < 0 {
		settingsFail(w, &apiErr{http.StatusNotFound, "not found"})
		return "", nil, 0, false
	}
	return list, rules, i, true
}

func adviceBody(a rulecheck.Advice) api.RuleAdvice {
	return api.RuleAdvice{Text: a.Text, Verdict: string(a.Verdict), Reason: a.Reason, Rewrite: a.Rewrite, Note: a.Note,
		Kept: a.Kept, Due: a.Due, Failed: a.Failed}
}

func (s *ruleAdvice) list(w http.ResponseWriter, r *http.Request) {
	list := rulecheck.List(r.URL.Query().Get("list"))
	if !mayAdvise(w, r, list) {
		return
	}
	ctx := r.Context()
	rules, err := s.plainRules(ctx, list)
	if err != nil {
		settingsFail(w, err)
		return
	}
	advice, err := rulecheck.ForRules(ctx, s.DB, list, rules)
	if err != nil {
		settingsFail(w, err)
		return
	}
	ready, err := s.aiReady(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.RuleAdviceResponse{Ready: ready, Advice: []api.RuleAdvice{}}
	for _, a := range advice {
		out.Advice = append(out.Advice, adviceBody(a))
	}
	JSON(w, http.StatusOK, out)
}

// filingAI is the client and the choice of model that file documents; a nil
// client means there is none to ask.
func (s *settingsAPI) filingAI(ctx context.Context) (*ai.Client, settings.AIChoice, error) {
	cfg, err := s.Store.AI(ctx)
	if err != nil {
		return nil, cfg.Classify, err
	}
	if _, ok := providers[cfg.Classify.Provider]; !ok || cfg.Classify.Model == "" {
		return nil, cfg.Classify, nil
	}
	c, _, err := s.client(ctx, cfg.Classify.Provider)
	if errors.Is(err, secrets.ErrNeedsReentry) || errors.Is(err, secrets.ErrHostMismatch) {
		return nil, cfg.Classify, nil
	}
	return c, cfg.Classify, err
}

// aiReady goes by what was last heard of the provider: it asks it nothing.
func (s *settingsAPI) aiReady(ctx context.Context) (bool, error) {
	c, choice, err := s.filingAI(ctx)
	if err != nil || c == nil || s.Health == nil {
		return c != nil, err
	}
	part := providers[choice.Provider].part
	return !slices.ContainsFunc(s.Health.Snapshot(), func(st health.Status) bool {
		return st.Part == part && !st.OK && (st.Fault == health.FaultKey || st.Fault == health.FaultBilling)
	}), nil
}

func (s *ruleAdvice) check(w http.ResponseWriter, r *http.Request) {
	list, rules, i, ok := s.named(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	stored, err := rulecheck.ForRules(ctx, s.DB, list, rules[i:i+1])
	if err != nil {
		settingsFail(w, err)
		return
	}
	// A verdict already held needs no free slot.
	if a := stored[0]; a.Verdict != "" && !a.Due && !a.Failed {
		JSON(w, http.StatusOK, adviceBody(a))
		return
	}

	key := ruleKey{list, strings.TrimSpace(rules[i])}
	s.mu.Lock()
	f, running := s.flights[key]
	if !running {
		if len(s.flights) >= maxRuleChecks {
			s.mu.Unlock()
			ruleCheckBusy(w)
			return
		}
		f = &ruleFlight{done: make(chan struct{}), err: errors.New("web: the rule check did not finish")}
		s.flights[key] = f
	}
	s.mu.Unlock()
	if running {
		select {
		case <-f.done:
		case <-ctx.Done():
			return
		}
	} else {
		s.fly(ctx, key, f, rules, i)
	}

	switch {
	case errors.Is(f.err, rulecheck.ErrNotReady):
		JSON(w, http.StatusConflict, api.RuleAdviceRefusal{Error: "No AI is set up, so the rule was not checked.", NotReady: true})
	case f.advice.Failed:
		out := adviceBody(f.advice)
		out.Fault = checkFault(f.err)
		JSON(w, http.StatusOK, out)
	case errors.Is(f.err, context.Canceled):
		ruleCheckBusy(w)
	case f.err != nil:
		settingsFail(w, f.err)
	default:
		JSON(w, http.StatusOK, adviceBody(f.advice))
	}
}

func ruleCheckBusy(w http.ResponseWriter) {
	JSON(w, http.StatusTooManyRequests, api.RuleAdviceRefusal{Error: "Archive is busy; try again in a moment.", Busy: true})
}

// fly runs the check of f. It goes on if its asker leaves, and ends with the
// program.
func (s *ruleAdvice) fly(ctx context.Context, key ruleKey, f *ruleFlight, rules []string, i int) {
	defer func() {
		s.mu.Lock()
		delete(s.flights, key)
		s.mu.Unlock()
		close(f.done)
	}()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ruleCheckTimeout)
	defer cancel()
	if s.Stopping != nil {
		defer context.AfterFunc(s.Stopping, cancel)()
	}
	c, choice, err := s.filingAI(ctx)
	if err != nil {
		f.err = err
		return
	}
	f.advice, f.err = rulecheck.Check(ctx, s.DB, c, choice.Model, key.list, rules, i)
	if f.advice.Failed && f.err != nil {
		slog.Warn("web: check a rule", "list", key.list, "err", f.err)
	}
}

// checkFault names a failure that would meet the next check too.
func checkFault(err error) string {
	var e *ai.Error
	switch {
	case !errors.As(err, &e):
		return ""
	case e.Fault == health.FaultKey:
		return "key"
	case e.Fault == health.FaultBilling:
		return "billing"
	case e.Kind == ai.Temporary:
		return "unreachable"
	}
	return ""
}

func (s *ruleAdvice) keep(w http.ResponseWriter, r *http.Request) {
	list, rules, i, ok := s.named(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := rulecheck.Keep(ctx, s.DB, list, rules[i]); err != nil {
		settingsFail(w, err)
		return
	}
	stored, err := rulecheck.ForRules(ctx, s.DB, list, rules[i:i+1])
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, adviceBody(stored[0]))
}
