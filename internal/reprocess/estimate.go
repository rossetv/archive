package reprocess

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
)

const (
	bytesAToken  = 3.3 // until knownCalls calls of the model tell better
	knownCalls   = 5
	noHalfHolds  = 30 * 24 * time.Hour
	cent         = 10_000 // millionths of a dollar
	free         = "free"
	half         = "half"
	full         = "full"
	wayFill      = "fill"
	wayRedo      = "redo"
	wayOrigin    = "origin"
	originKey    = "origin"
	stateRunning = "running"
	stateStopped = "stopped"
	stateEnded   = "ended"
)

// The most output assumed of a call of a fill or a redo until its own is known:
// it says far less than a filing, and this leaves room for a model to think.
const assumedOutput = 400

// agreement is what an estimate was, as the person saw it. It goes out with the
// estimate and comes back with the start.
type agreement struct {
	Provider ai.Provider `json:"p"`
	Model    string      `json:"m"`
	Rate     string      `json:"r"`
	Cost     *int64      `json:"c"` // nil for not known
	Tokens   int64       `json:"t"`
	For      string      `json:"f"` // the ways and rule texts, hashed
}

func (a agreement) String() string {
	raw, _ := json.Marshal(a) // nothing in it can fail
	return base64.RawURLEncoding.EncodeToString(raw)
}

// covers reports whether what was agreed still allows what it would take now.
func (a agreement) covers(now agreement) bool {
	if a.For != now.For || a.Provider != now.Provider || a.Model != now.Model || a.Rate != now.Rate || (a.Cost == nil) != (now.Cost == nil) {
		return false
	}
	if a.Cost != nil {
		return withinCost(*now.Cost, *a.Cost)
	}
	return withinTokens(now.Tokens, a.Tokens)
}

func withinCost(cost, agreed int64) bool     { return float64(cost) <= float64(agreed)*1.25+cent }
func withinTokens(tokens, agreed int64) bool { return float64(tokens) <= float64(agreed)*1.25 }

// part is one subject worked out.
type part struct {
	subject Subject
	way     string
	scope   Scope
	nothing bool
	seen    int
	rate    string
	tokens  int64
	cost    int64 // if priced
	texts   []string
}

// wasFor names what an estimate was worked out for: not the attributes, since
// one estimated as a draft is started once it is stored.
func wasFor(parts []part) string {
	each := make([]string, len(parts))
	for i, pt := range parts {
		texts := make([]string, len(pt.texts))
		for j, t := range pt.texts {
			texts[j] = strings.TrimSpace(t)
		}
		slices.Sort(texts)
		raw, _ := json.Marshal(append([]string{pt.way}, texts...)) // nothing in it can fail
		each[i] = string(raw)
	}
	slices.Sort(each)
	sum := sha256.Sum256([]byte(strings.Join(each, "\n")))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

type plan struct {
	parts  []part
	agreed agreement
	noKey  bool
	out    api.Estimate
}

// Estimate is what reprocessing the subjects would take. It sends no document.
func (s *Service) Estimate(ctx context.Context, p authz.Principal, subjects []Subject) (api.Estimate, error) {
	pl, err := s.plan(ctx, p, subjects)
	return pl.out, err
}

func (s *Service) plan(ctx context.Context, p authz.Principal, subjects []Subject) (plan, error) {
	var pl plan
	if err := admin(p); err != nil {
		return pl, err
	}
	p = sight(p)
	if len(subjects) == 0 {
		return pl, ErrNotFound
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		return pl, err
	}
	paid := false
	for _, sub := range subjects {
		pt := part{subject: sub, rate: free}
		switch {
		case len(sub.Rules) > 0:
			pt.way, pt.texts = wayRedo, sub.Rules
		case sub.Draft != nil:
			// A draft of a changed rule redoes, as its start will.
			pt.way, pt.texts = wayFill, []string{sub.Draft.Rule}
			if sub.Way == wayRedo {
				pt.way = wayRedo
			}
		default:
			a, ok := set.ByKey(sub.Key)
			if !ok {
				return pl, ErrNotFound
			}
			switch {
			case a.ByArchive():
				pt.way = wayOrigin
			case sub.Way == wayFill || sub.Way == wayRedo:
				pt.way = sub.Way
			default:
				return pl, ErrNotStored
			}
			if pt.way != wayOrigin {
				pt.texts = []string{a.Rule}
			}
		}
		pt.subject.Way = pt.way
		paid = paid || pt.way != wayOrigin
		pl.parts = append(pl.parts, pt)
	}

	var price ai.Prices
	priced, rate, ready := true, free, false
	if paid {
		if pl.agreed.Provider, pl.agreed.Model, ready, err = s.Filer.Ready(ctx); err != nil {
			return pl, err
		}
		pl.noKey = !ready
		price, priced = ai.Price(pl.agreed.Provider, pl.agreed.Model)
		if rate, err = s.rate(ctx, pl.agreed.Provider, pl.agreed.Model, price, priced); err != nil {
			return pl, err
		}
	}

	pl.agreed.For = wasFor(pl.parts)

	var total, tokens int64
	seen := 0
	for i := range pl.parts {
		pt := &pl.parts[i]
		switch {
		case pt.way == wayOrigin:
		case len(pt.subject.Rules) > 0:
			if pt.scope, err = s.scope(ctx, set, pt.subject.Rules, ready); err != nil {
				return pl, err
			}
			pt.nothing = len(pt.scope.Details) == 0
		case pt.subject.Draft != nil:
			pt.scope = Scope{Text: true}
		default:
			pt.scope = Scope{Details: []string{pt.subject.Key}, Text: true}
		}
		if pt.nothing {
			continue
		}
		size, err := s.Filer.Size(ctx, p, pt.subject, pt.scope)
		if err != nil {
			return pl, err
		}
		pt.seen = size.Seen
		seen = max(seen, size.Seen)
		if pt.way == wayOrigin {
			continue
		}
		pt.rate = rate
		perToken, perCall, err := s.used(ctx, pl.agreed.Provider, pl.agreed.Model, pt.way, price)
		if err != nil {
			return pl, err
		}
		pt.tokens = int64(math.Ceil(float64(size.Bytes) / perToken))
		if priced {
			pt.cost = price.Cost(ai.Usage{InputTokens: int(pt.tokens), OutputTokens: int(math.Ceil(perCall * float64(size.Documents)))}, rate == half)
		}
		// Exact figures would tell how many documents there are, so only round
		// ones are shown, agreed, stored and logged.
		pt.tokens, pt.cost = roundUp(pt.tokens), roundUp(pt.cost)
		total, tokens = total+pt.cost, tokens+pt.tokens
	}

	nothing := true
	for _, pt := range pl.parts {
		nothing = nothing && pt.nothing
	}
	if nothing {
		rate = free
	}
	pl.agreed.Rate, pl.agreed.Tokens = rate, tokens
	if rate == free {
		pl.agreed.Provider, pl.agreed.Model, priced, pl.noKey = "", "", true, false
	}
	if priced {
		pl.agreed.Cost = &total
	}
	pl.out = api.Estimate{Documents: seen, Unseen: !p.AllCollections, Nothing: nothing, Rate: rate, Known: priced,
		Tokens: int(tokens), Within: within(rate, pl.agreed.Provider), NoKey: pl.noKey, Agreed: pl.agreed.String()}
	if priced && rate != free {
		pl.out.Cost = money(total)
	}
	return pl, nil
}

// scope asks what the instructions can change, and takes it to be everything
// where that can't be told.
func (s *Service) scope(ctx context.Context, set attributes.Set, rules []string, ready bool) (Scope, error) {
	if ready {
		sc, err := s.Filer.Scope(ctx, rules)
		if err == nil || ctx.Err() != nil {
			return sc, ctx.Err()
		}
	}
	all := Scope{Details: []string{"title", "date"}, Text: true}
	for _, a := range set {
		if a.On() && !a.ByArchive() {
			all.Details = append(all.Details, a.Key)
		}
	}
	return all, nil
}

func (s *Service) rate(ctx context.Context, provider ai.Provider, model string, price ai.Prices, known bool) (string, error) {
	if known && !price.Half {
		return full, nil
	}
	var refused bool
	err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM no_half_price WHERE provider = ? AND model = ? AND at > ?)`,
		provider, model, s.now().Add(-noHalfHolds).Unix()).Scan(&refused)
	if refused {
		return full, err
	}
	return half, err
}

// used is what earlier calls of the model tell: the bytes a token held, and the
// output tokens of a call of the way, or else what to assume.
func (s *Service) used(ctx context.Context, provider ai.Provider, model, way string, price ai.Prices) (perToken, perCall float64, err error) {
	var calls, bytes, input int64
	// A "copy" call sends pictures and records only its text's bytes, so it tells
	// nothing about the bytes a token holds.
	if err := s.DB.R.QueryRowContext(ctx, `SELECT COALESCE(sum(calls), 0), COALESCE(sum(bytes), 0), COALESCE(sum(input_tokens), 0)
		FROM ai_use WHERE provider = ? AND model = ? AND way <> 'copy'`, provider, model).Scan(&calls, &bytes, &input); err != nil {
		return 0, 0, err
	}
	perToken = bytesAToken
	if calls >= knownCalls && bytes > 0 && input > 0 {
		perToken = float64(bytes) / float64(input)
	}
	perCall = float64(min(assumedOutput, price.Thinks))
	var output int64
	var own bool
	err = s.DB.R.QueryRowContext(ctx, `SELECT way = ?, calls, output_tokens FROM ai_use WHERE provider = ? AND model = ? AND way IN (?, 'filing')
		AND calls >= ? ORDER BY way = 'filing' LIMIT 1`, way, provider, model, way, knownCalls).Scan(&own, &calls, &output)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return perToken, perCall, nil
	case err != nil:
		return 0, 0, err
	}
	if of := float64(output) / float64(calls); own || of < perCall {
		perCall = of
	}
	return perToken, perCall, nil
}

func within(rate string, provider ai.Provider) string {
	switch {
	case rate != half:
		return ""
	case provider == ai.OpenAI:
		return "usually_day"
	}
	return "day"
}

// money is a rough sum of dollars, rounded up to one digit below a dollar and to
// two above.
func money(micros int64) string {
	if micros < cent {
		return "less than $0.01"
	}
	step := int64(1)
	for step*10 <= micros {
		step *= 10
	}
	if micros >= 1_000_000 {
		step /= 10
	}
	up := (micros + step - 1) / step * step
	return fmt.Sprintf("$%d.%02d", up/1_000_000, up%1_000_000/cent)
}

// spent is money, with nothing for no sum at all.
func spent(micros int64) string {
	if micros <= 0 {
		return ""
	}
	return money(micros)
}

// roundUp rounds up to two digits.
func roundUp(n int64) int64 {
	step := int64(1)
	for step*100 <= n {
		step *= 10
	}
	return (n + step - 1) / step * step
}

// figure is what carrying on or trying again would take, as the person sees it
// and sends it back: dollars, or the tokens where no price is known.
func figure(run Run, s Spending) string {
	if run.Priced {
		return spent(s.Rest)
	}
	if s.RestTokens <= 0 {
		return ""
	}
	digits := strconv.FormatInt(roundUp(s.RestTokens), 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits + " tokens"
}

func parseAgreement(s string) (a agreement, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return a, false
	}
	return a, json.Unmarshal(raw, &a) == nil && a.Rate != ""
}
