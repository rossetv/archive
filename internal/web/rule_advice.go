package web

import (
	"context"
	"database/sql"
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
func plainRules(ctx context.Context, q querier, list rulecheck.List) ([]string, error) {
	if list == rulecheck.Filing {
		rules, err := storedRules(ctx, q)
		out := make([]string, len(rules))
		for i, r := range rules {
			out[i] = r.Text
		}
		return out, err
	}
	rows, err := q.QueryContext(ctx, `SELECT value FROM collection_rules WHERE kind = ? ORDER BY position, id`, collections.AI)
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

var errStillStored = errors.New("web: the rule is still stored")

// pruneAdvice forgets the advice on rules that are no longer stored. What led to
// it stands whether or not this works. It forgets nothing while a rule of
// unless, given trimmed, is stored: a suggestion an earlier check of it made may
// still be on screen.
func (s *settingsAPI) pruneAdvice(ctx context.Context, list rulecheck.List, unless ...string) {
	ctx = context.WithoutCancel(ctx)
	err := rulecheck.Prune(ctx, s.DB, list, func(tx *sql.Tx) ([]string, error) {
		rules, err := plainRules(ctx, tx, list)
		if slices.ContainsFunc(rules, func(rule string) bool { return slices.Contains(unless, strings.TrimSpace(rule)) }) {
			return nil, errStillStored
		}
		return rules, err
	})
	if err != nil && !errors.Is(err, errStillStored) {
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
	list   string // the whole list it judges the rule in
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
	rules, err := plainRules(r.Context(), s.DB.R, list)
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
	rules, err := plainRules(ctx, s.DB.R, list)
	if err != nil {
		settingsFail(w, err)
		return
	}
	advice, err := rulecheck.ForRules(ctx, s.DB, list, rules)
	if err != nil {
		settingsFail(w, err)
		return
	}
	ready, fault, err := s.aiState(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.RuleAdviceResponse{Ready: ready, NotWorking: fault != "", Fault: fault, Advice: []api.RuleAdvice{}}
	for _, a := range advice {
		out.Advice = append(out.Advice, adviceBody(a))
	}
	JSON(w, http.StatusOK, out)
}

// filingAI is the client and the choice of model that file documents; a nil
// client and no error means no AI is set up. See unusableKey for the errors.
func (s *settingsAPI) filingAI(ctx context.Context) (*ai.Client, settings.AIChoice, error) {
	cfg, err := s.Store.AI(ctx)
	if err != nil {
		return nil, cfg.Classify, err
	}
	p, ok := providers[cfg.Classify.Provider]
	if !ok || cfg.Classify.Model == "" {
		return nil, cfg.Classify, nil
	}
	// Use reports a key never saved like one that cannot be read.
	if st, err := s.Secrets.Status(ctx, p.secret); err != nil || !st.Set {
		return nil, cfg.Classify, err
	}
	c, _, err := s.client(ctx, cfg.Classify.Provider)
	return c, cfg.Classify, err
}

// unusableKey reports whether err means that a key is saved and cannot be used.
func unusableKey(err error) bool {
	return errors.Is(err, secrets.ErrNeedsReentry) || errors.Is(err, secrets.ErrHostMismatch)
}

// aiState says whether rules can be checked unasked, and why the AI that is set
// up does not work, if it does not. It asks the provider nothing.
func (s *settingsAPI) aiState(ctx context.Context) (ready bool, fault string, err error) {
	c, choice, err := s.filingAI(ctx)
	if unusableKey(err) {
		return false, health.FaultKey, nil
	}
	if err != nil || c == nil {
		return false, "", err
	}
	fault = s.refusing(providers[choice.Provider].part)
	return fault == "", fault, nil
}

// refusing is why part was last heard to refuse every call: its key, or its
// account out of credit. It is "" when it was not.
func (s *settingsAPI) refusing(part string) string {
	if s.Health == nil {
		return ""
	}
	for _, st := range s.Health.Snapshot() {
		if st.Part == part && !st.OK && (st.Fault == health.FaultKey || st.Fault == health.FaultBilling) {
			return st.Fault
		}
	}
	return ""
}

func (s *ruleAdvice) check(w http.ResponseWriter, r *http.Request) {
	list, rules, i, ok := s.named(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	stored, err := rulecheck.ForRules(ctx, s.DB, list, rules)
	if err != nil {
		settingsFail(w, err)
		return
	}
	// A verdict already held needs no free slot.
	if a := stored[i]; a.Verdict != "" && !a.Due && !a.Failed {
		JSON(w, http.StatusOK, adviceBody(a))
		return
	}

	key := ruleKey{list, strings.TrimSpace(rules[i])}
	f, ok := s.run(ctx, w, key, strings.Join(rules, "\x00"), func(ctx context.Context, c *ai.Client, model string) (rulecheck.Advice, error) {
		return rulecheck.Check(ctx, s.DB, c, model, key.list, rules, i)
	}, func(ctx context.Context) {
		// The rule may have been removed while the AI was thinking.
		s.pruneAdvice(ctx, key.list, key.text)
	})
	if ok {
		s.answer(w, f, stored[i])
	}
}

// checkFunc asks the AI about one rule; keep what it says in the database.
type checkFunc func(ctx context.Context, c *ai.Client, model string) (rulecheck.Advice, error)

// run waits for the check of key, starting it unless one is already in flight
// for the same words; all is what the flight judges it among. Once the AI was
// asked, asked runs, where given. It answers w and returns false when no flight
// finished.
func (s *ruleAdvice) run(ctx context.Context, w http.ResponseWriter, key ruleKey, all string, check checkFunc, asked func(context.Context)) (*ruleFlight, bool) {
	var f *ruleFlight
	var running bool
	for {
		s.mu.Lock()
		f, running = s.flights[key]
		if !running {
			if len(s.flights) >= maxRuleChecks {
				s.mu.Unlock()
				ruleCheckBusy(w)
				return nil, false
			}
			f = &ruleFlight{list: all, done: make(chan struct{}), err: errors.New("web: the rule check did not finish")}
			s.flights[key] = f
		}
		s.mu.Unlock()
		if !running || f.list == all {
			break
		}
		// Its answer is for another list. Waiting for it, not flying beside it,
		// keeps the older verdict from being recorded last.
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, false
		}
		// A failure that came from asking answers this request too: asking again
		// would pay twice. A request that never left was no try.
		var e *ai.Error
		if f.advice.Asked && f.advice.Failed && (!errors.As(f.err, &e) || !e.Unsent) {
			break
		}
	}
	if running {
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, false
		}
	} else {
		s.fly(ctx, key, f, check, asked)
	}
	return f, true
}

// answer words the outcome of the flight f; stored is what was held before it.
func (s *ruleAdvice) answer(w http.ResponseWriter, f *ruleFlight, stored rulecheck.Advice) {
	switch {
	case errors.Is(f.err, rulecheck.ErrNotReady):
		JSON(w, http.StatusConflict, api.RuleAdviceRefusal{Error: "No AI is set up, so the rule was not checked.", NotReady: true})
	case unusableKey(f.err):
		out := adviceBody(stored)
		out.Failed, out.Fault = true, "key"
		JSON(w, http.StatusOK, out)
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
func (s *ruleAdvice) fly(ctx context.Context, key ruleKey, f *ruleFlight, check checkFunc, asked func(context.Context)) {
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
	f.advice, f.err = check(ctx, c, choice.Model)
	if f.advice.Failed && f.err != nil {
		slog.Warn("web: check a rule", "list", key.list, "err", f.err)
	}
	// A verdict already stored says nothing of the provider today.
	if f.advice.Asked {
		if asked != nil {
			asked(ctx)
		}
		s.note(ctx, providers[choice.Provider], f.err)
	}
}

// note records what a check heard of the provider where that changes whether it
// is asked unasked. An answer after a refusal also starts what had stopped, as
// trying the saved model in Settings does.
func (s *ruleAdvice) note(ctx context.Context, p provider, err error) {
	var e *ai.Error
	switch {
	case errors.As(err, &e) && (e.Fault == health.FaultKey || e.Fault == health.FaultBilling):
		s.heard(ctx, p, err)
	case err == nil && s.refusing(p.part) != "":
		s.proved(p.part)
		s.heard(ctx, p, nil)
		s.restartStopped(ctx, p)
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
	stored, err := rulecheck.ForRules(ctx, s.DB, list, rules)
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, adviceBody(stored[i]))
}
