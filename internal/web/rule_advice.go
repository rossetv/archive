package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/cleantext"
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
	maxAnswerText    = 300
)

// answerFlights is the list of the flights that answer a pair's question.
const answerFlights rulecheck.List = "answer"

var errRuleBusy = errors.New("web: too many rule checks at once")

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
	defer s.rules.hold()()
	s.prune(ctx, list, unless...)
}

// prune is pruneAdvice for a caller that already holds the signals' lock.
func (s *settingsAPI) prune(ctx context.Context, list rulecheck.List, unless ...string) {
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
	// unstored is what was asked and could not be stored: nothing asks about it
	// by itself until a check of it is stored, or a restart.
	unstored map[ruleKey]bool
	// refused is the AI whose model the provider last refused, nil when none:
	// nothing asks it by itself again until the AI settings change.
	refused *askedAI
	timeout time.Duration // of one call to the AI
}

// askedAI is the model and the client a check was made with.
type askedAI struct {
	choice settings.AIChoice
	client *ai.Client
}

type ruleKey struct {
	list rulecheck.List
	text string
}

// ruleFlight is one running check; its answer is read once done is closed.
type ruleFlight struct {
	list       string // the whole list it judges the rule in
	background bool   // flown unasked: it takes none of the requests' slots
	done       chan struct{}
	advice     rulecheck.Advice
	err        error
}

// ruleJob is one thing to ask the AI.
type ruleJob struct {
	key   ruleKey
	all   string // what it is judged among: a flight for anything else is not joined
	check checkFunc
	asked func(context.Context) // runs once the AI was asked, where given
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

// holdBack gives the advice on what could not be stored as failed and not due: a
// page checks by itself what is due, which would pay at every visit.
func (s *ruleAdvice) holdBack(body *api.RuleAdvice, key ruleKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unstored[key] {
		body.Due, body.Failed = false, true
	}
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
	out := api.RuleAdviceResponse{Ready: ready, NotWorking: fault != "", Fault: fault, Advice: []api.RuleAdvice{}, Pairs: []api.RulePair{}}
	for _, a := range advice {
		body := adviceBody(a)
		s.holdBack(&body, ruleKey{list, strings.TrimSpace(a.Text)})
		out.Advice = append(out.Advice, body)
	}
	if list == rulecheck.Filing {
		if _, out.Pairs, err = s.filingPairs(ctx); err != nil {
			settingsFail(w, err)
			return
		}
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

// aiChanged reports whether the AI that files documents, or its key, is no longer
// what was asked. Settings that cannot be read are taken as unchanged.
func (s *settingsAPI) aiChanged(ctx context.Context, asked askedAI) bool {
	c, choice, err := s.filingAI(ctx)
	if err != nil {
		return unusableKey(err)
	}
	return choice != asked.choice || c == nil || !c.SameAs(asked.client)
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
		s.send(ctx, w, list, adviceBody(a))
		return
	}
	if f, ok := s.run(ctx, w, s.listJob(list, rules, i)); ok {
		s.answer(ctx, w, list, f, stored[i])
	}
}

// listJob checks rules[i] of list.
func (s *ruleAdvice) listJob(list rulecheck.List, rules []string, i int) ruleJob {
	key := ruleKey{list, strings.TrimSpace(rules[i])}
	return ruleJob{key: key, all: strings.Join(rules, "\x00"),
		check: func(ctx context.Context, c *ai.Client, model string) (rulecheck.Advice, error) {
			return rulecheck.Check(ctx, s.DB, c, model, key.list, rules, i)
		},
		// The rule may have been removed while the AI was thinking.
		asked: func(ctx context.Context) { s.pruneAdvice(ctx, key.list, key.text) },
	}
}

// checkFunc asks the AI about one rule; keep what it says in the database.
type checkFunc func(ctx context.Context, c *ai.Client, model string) (rulecheck.Advice, error)

// run is join for a request: it answers w and returns false when no flight
// finished.
func (s *ruleAdvice) run(ctx context.Context, w http.ResponseWriter, job ruleJob) (*ruleFlight, bool) {
	f, err := s.join(ctx, job, false)
	if errors.Is(err, errRuleBusy) {
		ruleCheckBusy(w)
	}
	return f, err == nil
}

// join waits for the check of the job's words, starting it unless one is already
// in flight for them. Requests share maxRuleChecks slots; the background, which
// runs one check at a time, is never refused one.
func (s *ruleAdvice) join(ctx context.Context, job ruleJob, background bool) (*ruleFlight, error) {
	var f *ruleFlight
	var running bool
	for {
		s.mu.Lock()
		f, running = s.flights[job.key]
		if !running {
			requests := 0
			for _, other := range s.flights {
				if !other.background {
					requests++
				}
			}
			if !background && requests >= maxRuleChecks {
				s.mu.Unlock()
				return nil, errRuleBusy
			}
			f = &ruleFlight{list: job.all, background: background, done: make(chan struct{}), err: errors.New("web: the rule check did not finish")}
			s.flights[job.key] = f
		}
		s.mu.Unlock()
		if !running || f.list == job.all {
			break
		}
		// Its answer is for another list. Waiting for it, not flying beside it,
		// keeps the older verdict from being recorded last.
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, ctx.Err()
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
			return nil, ctx.Err()
		}
	} else {
		s.fly(ctx, job, f)
	}
	return f, nil
}

// send writes the answer to a check, with the pairs where the list has them.
func (s *ruleAdvice) send(ctx context.Context, w http.ResponseWriter, list rulecheck.List, out api.RuleAdvice) {
	if list == rulecheck.Filing {
		_, pairs, err := s.filingPairs(ctx)
		if err != nil {
			settingsFail(w, err)
			return
		}
		out.Pairs = &pairs
	}
	JSON(w, http.StatusOK, out)
}

// answer words the outcome of the flight f; stored is what was held before it.
func (s *ruleAdvice) answer(ctx context.Context, w http.ResponseWriter, list rulecheck.List, f *ruleFlight, stored rulecheck.Advice) {
	switch {
	case errors.Is(f.err, rulecheck.ErrNotReady):
		ruleCheckNotReady(w)
	case unusableKey(f.err):
		out := adviceBody(stored)
		out.Failed, out.Fault = true, "key"
		s.send(ctx, w, list, out)
	case f.advice.Failed:
		out := adviceBody(f.advice)
		out.Fault = checkFault(f.err)
		s.send(ctx, w, list, out)
	case errors.Is(f.err, context.Canceled):
		ruleCheckBusy(w)
	case f.err != nil:
		settingsFail(w, f.err)
	default:
		s.send(ctx, w, list, adviceBody(f.advice))
	}
}

func ruleCheckNotReady(w http.ResponseWriter) {
	JSON(w, http.StatusConflict, api.RuleAdviceRefusal{Error: "No AI is set up, so the rule was not checked.", NotReady: true})
}

func ruleCheckBusy(w http.ResponseWriter) {
	JSON(w, http.StatusTooManyRequests, api.RuleAdviceRefusal{Error: "Archive is busy; try again in a moment.", Busy: true})
}

// fly runs the check of f. It goes on if its asker leaves, and ends with the
// program.
func (s *ruleAdvice) fly(asker context.Context, job ruleJob, f *ruleFlight) {
	defer func() {
		s.mu.Lock()
		delete(s.flights, job.key)
		s.mu.Unlock()
		close(f.done)
	}()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(asker), s.timeout)
	defer cancel()
	// The background's asker is the program: when it leaves, the check does too.
	if f.background {
		defer context.AfterFunc(asker, cancel)()
	}
	if s.Stopping != nil {
		defer context.AfterFunc(s.Stopping, cancel)()
	}
	c, choice, err := s.filingAI(ctx)
	if err != nil {
		f.err = err
		return
	}
	f.advice, f.err = job.check(ctx, c, choice.Model)
	unstored := errors.Is(f.err, rulecheck.ErrUnstored)
	if unstored || f.advice.Failed && f.err != nil {
		slog.Warn("web: check a rule", "list", job.key.list, "err", f.err)
	}
	if unstored {
		s.mu.Lock()
		if s.unstored == nil {
			s.unstored = map[ruleKey]bool{}
		}
		s.unstored[job.key] = true
		s.mu.Unlock()
	} else if f.err == nil {
		s.mu.Lock()
		delete(s.unstored, job.key)
		s.mu.Unlock()
	}
	// A verdict already stored says nothing of the provider today.
	if f.advice.Asked {
		asked := askedAI{choice, c}
		var e *ai.Error
		s.mu.Lock()
		if errors.As(f.err, &e) && e.NoModel {
			s.refused = &asked
		} else if f.err == nil {
			s.refused = nil
		}
		s.mu.Unlock()
		if job.asked != nil {
			job.asked(ctx)
		}
		s.note(ctx, asked, f.err)
	}
}

// note records what a check heard of the provider where that changes whether it
// is asked unasked. An answer after a refusal also starts what had stopped, as
// trying the saved model in Settings does.
func (s *ruleAdvice) note(ctx context.Context, asked askedAI, err error) {
	p := providers[asked.choice.Provider]
	var e *ai.Error
	switch {
	case errors.As(err, &e) && (e.Fault == health.FaultKey || e.Fault == health.FaultBilling):
		// A refusal of a key or a model since replaced says nothing of the new one.
		if !s.aiChanged(ctx, asked) {
			s.heard(ctx, p, err)
		}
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

// filingPairs reads the numbered rules as stored, and the pairs among them as
// the page is given them.
func (s *ruleAdvice) filingPairs(ctx context.Context) ([]string, []api.RulePair, error) {
	stored, err := storedRules(ctx, s.DB.R)
	if err != nil {
		return nil, nil, err
	}
	rules := ruleTexts(stored)
	pairs, err := rulecheck.Pairs(ctx, s.DB, rules)
	if err != nil {
		return nil, nil, err
	}
	out := []api.RulePair{}
	for _, p := range pairs {
		out = append(out, pairBody(p, stored))
	}
	return rules, out, nil
}

func ruleTexts(stored []api.FilingRule) []string {
	out := make([]string, len(stored))
	for i, r := range stored {
		out[i] = r.Text
	}
	return out
}

// pairID names a pair by the ids of its rules, the smaller first.
func pairID(p rulecheck.Pair, stored []api.FilingRule) string {
	a, b := stored[p.Upper].ID, stored[p.Lower].ID
	return fmt.Sprintf("%d-%d", min(a, b), max(a, b))
}

// pairBody is p, found among the stored rules, as the page is given it.
func pairBody(p rulecheck.Pair, stored []api.FilingRule) api.RulePair {
	out := api.RulePair{ID: pairID(p, stored), Texts: p.Texts, Quotes: p.Quotes, Same: p.Same, Reason: p.Reason, Note: p.Note,
		Rewrite: p.Rewrite, Merged: p.Merged, Question: p.Question, Answers: append([]string{}, p.Answers...), Said: p.Said, Kept: p.Kept}
	if p.First != nil {
		out.First = &api.RuleQuestion{Question: p.First.Question, Answers: append([]string{}, p.First.Answers...)}
	}
	return out
}

// pairOf finds the pair of the two rules that read texts, in either order.
func pairOf(pairs []api.RulePair, texts [2]string) (api.RulePair, bool) {
	x, y := strings.TrimSpace(texts[0]), strings.TrimSpace(texts[1])
	i := slices.IndexFunc(pairs, func(p api.RulePair) bool {
		return p.Texts == [2]string{x, y} || p.Texts == [2]string{y, x}
	})
	if i < 0 {
		return api.RulePair{}, false
	}
	return pairs[i], true
}

func pairGone(w http.ResponseWriter) { settingsFail(w, &apiErr{http.StatusNotFound, "not found"}) }

func (s *ruleAdvice) keepBoth(w http.ResponseWriter, r *http.Request) {
	var req api.RuleKeepBothRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	ctx := r.Context()
	stored, err := storedRules(ctx, s.DB.R)
	if err != nil {
		settingsFail(w, err)
		return
	}
	p, ok, err := rulecheck.KeepPair(ctx, s.DB, ruleTexts(stored), req.Texts)
	switch {
	case err != nil:
		settingsFail(w, err)
	case !ok:
		pairGone(w)
	default:
		JSON(w, http.StatusOK, pairBody(p, stored))
	}
}

func (s *ruleAdvice) answerPair(w http.ResponseWriter, r *http.Request) {
	var req api.RuleAnswerRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	if cleantext.Line(req.Answer, math.MaxInt) == "" || utf8.RuneCountInString(strings.TrimSpace(req.Answer)) > maxAnswerText {
		settingsFail(w, settingsBad(fmt.Sprintf("Give an answer of at most %d characters.", maxAnswerText)))
		return
	}
	ctx := r.Context()
	rules, pairs, err := s.filingPairs(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	pair, ok := pairOf(pairs, req.Texts)
	if !ok {
		pairGone(w)
		return
	}
	job := ruleJob{
		key: ruleKey{answerFlights, strings.Join(pair.Texts[:], "\x00")},
		all: fmt.Sprintf("%q %q %t", rules, req.Answer, req.Again),
		check: func(ctx context.Context, c *ai.Client, model string) (rulecheck.Advice, error) {
			_, err := rulecheck.Answer(ctx, s.DB, c, model, rules, pair.Texts, req.Answer, req.Again)
			if err != nil {
				slog.Warn("web: answer a question about rules", "err", err)
			}
			var e *ai.Error
			return rulecheck.Advice{Asked: err == nil || errors.As(err, &e) && !e.Unsent}, err
		},
	}
	f, ok := s.run(ctx, w, job)
	if !ok {
		return
	}
	switch {
	case errors.Is(f.err, rulecheck.ErrNoPair):
		pairGone(w)
	case errors.Is(f.err, rulecheck.ErrNotReady):
		ruleCheckNotReady(w)
	case unusableKey(f.err):
		JSON(w, http.StatusOK, api.RuleAnswerResponse{Failed: true, Fault: "key"})
	case errors.Is(f.err, context.Canceled):
		ruleCheckBusy(w)
	case f.err != nil && !errors.Is(f.err, rulecheck.ErrNotAsked):
		JSON(w, http.StatusOK, api.RuleAnswerResponse{Failed: true, Fault: checkFault(f.err)})
	default:
		// Whoever joined the flight reads what it stored. Where nothing was asked,
		// an earlier answer led on and its response may never have arrived.
		_, now, err := s.filingPairs(ctx)
		if err != nil {
			settingsFail(w, err)
			return
		}
		if pair, ok = pairOf(now, pair.Texts); !ok {
			pairGone(w)
			return
		}
		JSON(w, http.StatusOK, api.RuleAnswerResponse{Pair: &pair})
	}
}
