package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

const (
	// offerPapers is on how many documents a detail has to raise a question
	// before clearer words are offered for its rule.
	offerPapers = 5
	offerWindow = 30 * 24 * time.Hour
	// offerRead caps the documents looked through, newest first.
	offerRead = 1000
	// offerWhys caps the different reasons sent to the AI.
	offerWhys    = 20
	maxWhyRunes  = 200
	maxLineName  = 40
	offerFlights = rulecheck.List("clearer")
	// offerRest is how long after a failure nothing is asked.
	offerRest = time.Hour
)

// ruleOffers offers clearer words for a rule that keeps causing questions.
type ruleOffers struct {
	*settingsAPI
	advice *ruleAdvice
	// asking is held while the AI is asked, about one rule at a time, and guards
	// restUntil.
	asking    sync.Mutex
	restUntil time.Time
}

func (s *ruleOffers) routes(r *Registry) {
	r.Handle("GET", "/api/rule-offers", authz.ManageSettings, s.get)
	r.Handle("POST", "/api/rule-offers/{id}/use", authz.ManageSettings, s.use)
	r.Handle("POST", "/api/rule-offers/{id}/undo", authz.ManageSettings, s.undo)
	r.Handle("POST", "/api/rule-offers/{id}/keep", authz.ManageSettings, s.keep)
}

func (s *ruleOffers) get(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	offer, _, err := s.ready(r.Context(), p, r.URL.Query().Get("field"))
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.RuleOfferResponse{Offer: offer})
}

// Clearer adds to the questions p is shown the clearer words that are ready for
// their rules. Where the AI has not looked at a rule yet, it is asked behind the
// answer, for the next time.
func (set *Settings) Clearer(ctx context.Context, p authz.Principal, doubts []api.Doubt) {
	if !p.Has(authz.ManageSettings) {
		return
	}
	s := set.offers
	for i := range doubts {
		offer, unasked, err := s.ready(ctx, p, doubts[i].Field)
		if err != nil {
			slog.Warn("web: look for clearer words", "err", err)
			return
		}
		doubts[i].Clearer = offer
		if unasked != nil {
			s.ask(ctx, *unasked)
		}
	}
}

// ready is what p is offered for the rule behind the questions about field, or
// nil. unasked is set where the AI is still to be asked about them.
func (s *ruleOffers) ready(ctx context.Context, p authz.Principal, field string) (offer *api.RuleOffer, unasked *rulecheck.Questions, err error) {
	if !p.Has(authz.View) {
		return nil, nil, nil
	}
	q, subjects, err := rulesBehind(ctx, s.DB.R, field)
	if err != nil || len(q.Rules) == 0 {
		return nil, nil, err
	}
	papers, whys, err := s.papersAbout(ctx, p, field)
	if err != nil || papers < offerPapers {
		return nil, nil, err
	}
	found, known, err := rulecheck.FindClearer(ctx, s.DB, field, q.Rules)
	switch {
	case err != nil:
		return nil, nil, err
	case !known && len(whys) > 0:
		q.Whys = whys
		return nil, &q, nil
	case found.ID == 0:
		return nil, nil, nil
	}
	if ok, err := s.seesAll(ctx, p, found.Papers); err != nil || !ok {
		return nil, nil, err
	}
	return &api.RuleOffer{ID: found.ID, Subject: subjects[found.Line], Was: found.Was, Words: found.Words, Reason: found.Reason, Papers: papers}, nil, nil
}

// rulesBehind is the rules that say how field is filled in, with what the page
// is told of each: an attribute's own, or the numbered ones for the title and
// the date. There are none for anything else.
func rulesBehind(ctx context.Context, from db.Queryer, field string) (rulecheck.Questions, []api.RuleOfferSubject, error) {
	q := rulecheck.Questions{Field: field}
	switch field {
	case "title":
		q.Name = "Title"
	case "date":
		q.Name = "Date"
	default:
		set, err := attributes.Load(ctx, from)
		if err != nil {
			return q, nil, err
		}
		a, ok := set.ByKey(field)
		if !ok || !a.On() || a.ByArchive() || strings.TrimSpace(a.Rule) == "" {
			return q, nil, nil
		}
		q.Name, q.Kind, q.Rules = a.Name, a.Kind, []string{a.Rule}
		return q, []api.RuleOfferSubject{{Kind: "attribute", Key: a.Key, Name: a.Name}}, nil
	}
	stored, err := storedRules(ctx, from)
	if err != nil {
		return q, nil, err
	}
	q.Rules = ruleTexts(stored)
	subjects := make([]api.RuleOfferSubject, len(stored))
	for i, rule := range stored {
		subjects[i] = api.RuleOfferSubject{Kind: "line", ID: rule.ID, Line: i + 1}
		if name, _, ok := strings.Cut(rule.Text, ": "); ok && utf8.RuneCountInString(name) <= maxLineName {
			subjects[i].Name = name
		}
	}
	return q, subjects, nil
}

// papersAbout counts the documents p sees, added within offerWindow, on which
// field was asked about or a person corrected it, and gives the reasons for
// the questions, each once, newest first.
func (s *ruleOffers) papersAbout(ctx context.Context, p authz.Principal, field string) (papers int, whys []rulecheck.Why, err error) {
	vis, args := authz.Visible(p, "d", authz.Live)
	args = append(append([]any{attributes.HistoryField(field)}, args...), s.now().Add(-offerWindow).Unix(), offerRead)
	// A change of many documents at once puts them in order; it corrects no filing.
	//nolint:gosec // vis is a condition with placeholders
	rows, err := s.DB.R.QueryContext(ctx, `SELECT r.id, r.doubts, COALESCE(q.doubts, ''), EXISTS (SELECT 1 FROM history h
			WHERE h.document_id = r.id AND h.field = ? AND h.user_id IS NOT NULL AND h.via_claude = 0 AND h.batch IS NULL AND h.undone_at IS NULL
			AND h.old NOT IN ('', 'null', '[]', '""') AND h.new NOT IN ('', 'null', '[]', '""'))
		FROM (SELECT d.id, d.doubts, d.created_at FROM documents d WHERE `+vis+` AND COALESCE(d.created_at, 0) >= ?
			ORDER BY COALESCE(d.created_at, 0) DESC, d.id DESC LIMIT ?) r
		LEFT JOIN held_questions q ON q.document_id = r.id ORDER BY r.created_at DESC, r.id DESC`, args...)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var now, held string
		var counts bool
		if err := rows.Scan(&id, &now, &held, &counts); err != nil {
			return 0, nil, err
		}
		for _, why := range append(whysAbout(now, field), whysAbout(held, field)...) {
			counts = true
			// It names somebody. The question counts, its words are not sent.
			if strings.HasPrefix(why, classify.NotSureAbout) {
				continue
			}
			if len(whys) < offerWhys && !slices.ContainsFunc(whys, func(w rulecheck.Why) bool { return w.Text == why }) {
				whys = append(whys, rulecheck.Why{Paper: id, Text: why})
			}
		}
		if counts {
			papers++
		}
	}
	return papers, whys, rows.Err()
}

// whysAbout is why field was asked about, from a document's stored questions.
// Those Archive asks of itself have no rule behind them: that the date is
// missing, and which account it is, which may also tell of an account the
// reader may not see.
func whysAbout(stored, field string) (out []string) {
	if stored == "" {
		return nil
	}
	var doubts []classify.Doubt
	if err := json.Unmarshal([]byte(stored), &doubts); err != nil {
		slog.Warn("web: read a document's questions", "err", err)
		return nil
	}
	for _, d := range doubts {
		why := cleantext.Blanks(cleantext.Line(d.Why, maxWhyRunes))
		if d.Field == field && strings.TrimSpace(why) != "" && why != classify.DateMissing && len(d.Accounts) == 0 {
			out = append(out, why)
		}
	}
	return out
}

// ask has the AI look at the rules of q, which goes on after it returns. It does
// nothing while another look goes on, or for offerRest after one that failed.
func (s *ruleOffers) ask(ctx context.Context, q rulecheck.Questions) {
	if !s.asking.TryLock() {
		return
	}
	if !s.mayAsk(ctx) {
		s.asking.Unlock()
		return
	}
	go func() {
		defer s.asking.Unlock()
		// Outside a request, a panic would end the program.
		defer func() {
			if v := recover(); v != nil {
				slog.Error("asking for clearer words panicked", "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			}
		}()
		words := q.Field + "\x00" + strings.Join(q.Rules, "\x00")
		f, err := s.advice.join(context.WithoutCancel(ctx), ruleJob{key: ruleKey{offerFlights, words}, all: words,
			check: func(ctx context.Context, c *ai.Client, model string) (rulecheck.Advice, error) {
				asked, err := rulecheck.AskClearer(ctx, s.DB, c, model, q)
				return rulecheck.Advice{Asked: asked, Failed: err != nil}, err
			}}, true)
		if err != nil || f.err != nil {
			s.restUntil = s.now().Add(offerRest)
		}
	}()
}

// mayAsk reports whether the AI that files documents can be asked now. The caller
// holds asking.
func (s *ruleOffers) mayAsk(ctx context.Context) bool {
	if s.now().Before(s.restUntil) {
		return false
	}
	if ready, _, err := s.aiState(ctx); err != nil || !ready {
		return false
	}
	cfg, err := s.Store.AI(ctx)
	return err == nil && (s.Paused == nil || !s.Paused(cfg.Classify.Provider))
}

// seesAll reports whether p may see each of the documents. An offer may tell of
// those it was written from.
func (s *ruleOffers) seesAll(ctx context.Context, p authz.Principal, papers []int64) (bool, error) {
	if seesEverything(p) {
		return true, nil
	}
	// One document may have given two of the reasons.
	papers = slices.Compact(slices.Sorted(slices.Values(papers)))
	ids, err := json.Marshal(papers)
	if err != nil {
		return false, err
	}
	vis, args := visibleDocs(p, "d")
	var n int
	//nolint:gosec // vis is a condition with placeholders
	err = s.DB.R.QueryRowContext(ctx, `SELECT count(*) FROM documents d WHERE d.id IN (SELECT value FROM json_each(?)) AND `+vis,
		append([]any{string(ids)}, args...)...).Scan(&n)
	return n == len(papers), err
}

// pruneOffers forgets the offers for rules that are gone. The save it follows
// stands whether or not this works.
func (s *settingsAPI) pruneOffers(ctx context.Context) {
	if err := rulecheck.PruneClearers(context.WithoutCancel(ctx), s.DB); err != nil {
		slog.Error("web: prune the offers of clearer words", "err", err)
	}
}

// named finds the offer a request is about, among those its sender may be shown.
// For any other it answers errStale: it was kept, or went with its rule.
func (s *ruleOffers) named(r *http.Request) (rulecheck.Clearer, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return rulecheck.Clearer{}, errStale
	}
	o, err := rulecheck.ClearerByID(r.Context(), s.DB, id)
	if errors.Is(err, sql.ErrNoRows) {
		return o, errStale
	}
	if err != nil {
		return o, err
	}
	p, _ := PrincipalFrom(r.Context())
	ok, err := s.seesAll(r.Context(), p, o.Papers)
	if err == nil && (!ok || !p.Has(authz.View)) {
		err = errStale
	}
	return o, err
}

func (s *ruleOffers) keep(w http.ResponseWriter, r *http.Request) {
	o, err := s.named(r)
	if err == nil {
		var kept bool
		kept, err = rulecheck.KeepClearer(r.Context(), s.DB, o, func(tx *sql.Tx) ([]string, error) {
			q, _, err := rulesBehind(r.Context(), tx, o.Field)
			return q.Rules, err
		})
		if err == nil && !kept {
			err = errStale
		}
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *ruleOffers) use(w http.ResponseWriter, r *http.Request) {
	o, err := s.named(r)
	var rules []string
	if err == nil {
		rules, err = s.reword(r, o.Field, o.Was, o.Words)
	}
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	// The rule is saved, whatever becomes of the offer.
	if err := rulecheck.UsedClearer(context.WithoutCancel(r.Context()), s.DB, o, rules); err != nil {
		slog.Error("web: note that clearer words were used", "err", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// undo puts back the words that use replaced, and with them the offer.
func (s *ruleOffers) undo(w http.ResponseWriter, r *http.Request) {
	o, err := s.named(r)
	if err == nil {
		_, err = s.reword(r, o.Field, o.Words, o.Was)
	}
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// reword saves a rule behind field as Settings does, unless it no longer reads
// from, and returns those rules as they now read.
func (s *ruleOffers) reword(r *http.Request, field, from, to string) ([]string, error) {
	if field == "title" || field == "date" {
		return s.rewordLine(r, from, to)
	}
	p, _ := PrincipalFrom(r.Context())
	a, err := s.Attributes.Edit(r.Context(), p, field, attrchange.Patch{Rule: &to, RuleWas: &from})
	if errors.Is(err, attrchange.ErrRuleChanged) || errors.Is(err, store.ErrNotFound) {
		return nil, errStale
	}
	if err == nil {
		s.auditAttribute(r, "edit", map[string]any{"name": a.Name, "key": a.Key})
	}
	return []string{to}, err
}

func (s *ruleOffers) rewordLine(r *http.Request, from, to string) ([]string, error) {
	ctx := r.Context()
	detail := map[string]any{"setting": "rules"}
	release := s.rules.hold()
	defer release()
	var before, after []string
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		old, err := storedRules(ctx, tx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(old, func(rule api.FilingRule) bool { return strings.TrimSpace(rule.Text) == from })
		if i < 0 {
			return errStale
		}
		next := slices.Clone(old)
		next[i].Text = to
		before, after = ruleTexts(old), ruleTexts(next)
		filingChanges(detail, old, next)
		_, err = tx.ExecContext(ctx, `UPDATE classification_rules SET text = ? WHERE id = ?`, to, old[i].ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, seclog.SettingChanged, detail)
	s.filingSaved(ctx, before, after, release)
	return after, nil
}
