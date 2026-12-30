package reprocess

import (
	"errors"
	"testing"

	"github.com/rossetv/archive/internal/ai"
)

func TestEstimateSaysWhatItWouldTake(t *testing.T) {
	type want struct {
		rate, cost, within string
		known, noKey       bool
		tokens, documents  int
	}
	// Four documents of a million tokens each, at $0.10 a million, half price.
	priced := want{rate: "half", cost: "$0.30", within: "usually_day", known: true, tokens: 4_000_000, documents: 4}
	with := func(change func(*want)) want { w := priced; change(&w); return w }
	for name, c := range map[string]struct {
		setup    func(*world)
		subjects []Subject
		want     want
	}{
		"a model with a price": {subjects: []Subject{fillCountry}, want: priced},
		"a model with no known price": {
			setup:    func(w *world) { w.f.model = "some-model" },
			subjects: []Subject{fillCountry},
			want:     with(func(w *want) { w.cost, w.known = "", false }),
		},
		"a model refused half price": {
			setup: func(w *world) {
				w.exec(`INSERT INTO no_half_price VALUES ('openai', 'gpt-6-luna', ?)`, noon.Unix())
			},
			subjects: []Subject{fillCountry},
			want:     with(func(w *want) { w.rate, w.cost, w.within = "full", "$0.50", "" }),
		},
		"a refusal that is a month old": {
			setup: func(w *world) {
				w.exec(`INSERT INTO no_half_price VALUES ('openai', 'gpt-6-luna', ?)`, noon.Add(-noHalfHolds).Unix())
			},
			subjects: []Subject{fillCountry},
			want:     priced,
		},
		"at Anthropic": {
			setup:    func(w *world) { w.f.provider, w.f.model = ai.Anthropic, "claude-haiku-5-5" },
			subjects: []Subject{fillCountry},
			want:     with(func(w *want) { w.within = "day" }),
		},
		"without a working key": {
			setup:    func(w *world) { w.f.noKey = true },
			subjects: []Subject{fillCountry},
			want:     with(func(w *want) { w.noKey = true }),
		},
		"Origin, which is free": {
			setup:    func(w *world) { w.f.noKey = true },
			subjects: []Subject{{Key: "origin", Way: "fill"}},
			want:     want{rate: "free", known: true, documents: 4},
		},
		"with what earlier calls used": {
			// 2 bytes a token by all ways, 1,000,000 output tokens a fill.
			setup: func(w *world) {
				w.exec(`INSERT INTO ai_use VALUES ('openai', 'gpt-6-luna', 'fill', 5, 1000, 500, 5000000)`)
				w.exec(`INSERT INTO ai_use VALUES ('openai', 'gpt-6-luna', 'filing', 1, 0, 0, 9000000)`)
				w.exec(`INSERT INTO ai_use VALUES ('openai', 'gpt-6-luna', 'copy', 5, 100, 100000, 1)`)
			},
			subjects: []Subject{fillCountry},
			want:     with(func(w *want) { w.tokens, w.cost = 6_600_000, "$1.40" }),
		},
		"with only filings known for the output": {
			setup: func(w *world) {
				w.exec(`INSERT INTO ai_use VALUES ('openai', 'gpt-6-luna', 'filing', 5, 5000, 2500, 5000000)`)
			},
			subjects: []Subject{fillCountry},
			want:     with(func(w *want) { w.tokens, w.cost = 6_600_000, "$0.40" }),
		},
		"with too few calls to go by": {
			setup: func(w *world) {
				w.exec(`INSERT INTO ai_use VALUES ('openai', 'gpt-6-luna', 'fill', 1, 1, 1, 9000000)`)
				w.exec(`INSERT INTO ai_use VALUES ('openai', 'gpt-6-luna', 'filing', 1, 1, 1, 9000000)`)
			},
			subjects: []Subject{fillCountry},
			want:     priced,
		},
		"two subjects as one sum": {
			subjects: []Subject{fillCountry, redoBritish},
			want:     with(func(w *want) { w.tokens, w.cost = 8_000_000, "$0.50" }),
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if c.setup != nil {
				c.setup(w)
			}
			e := w.estimate(c.subjects...)
			got := want{e.Rate, e.Cost, e.Within, e.Known, e.NoKey, e.Tokens, e.Documents}
			if got != c.want || e.Nothing || e.Unseen {
				t.Errorf("got %+v (nothing %v, unseen %v), want %+v", got, e.Nothing, e.Unseen, c.want)
			}
		})
	}
}

func TestOutputIsAssumedSmallUntilAFillOrRedoIsKnown(t *testing.T) {
	// Four documents of a thousand input tokens make 200, and each output
	// token a call adds one more, rounded up to two digits.
	for name, c := range map[string]struct {
		known  string
		agreed int64
	}{
		"nothing known":               {agreed: 600},
		"only filings, which put out": {known: `('openai', 'gpt-6-luna', 'filing', 5, 0, 0, 500)`, agreed: 300},
		"only filings, which think":   {known: `('openai', 'gpt-6-luna', 'filing', 5, 0, 0, 5000000)`, agreed: 600},
		"its own use":                 {known: `('openai', 'gpt-6-luna', 'fill', 5, 0, 0, 5000)`, agreed: 1_200},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.f.bytes = 3300
			if c.known != "" {
				w.exec(`INSERT INTO ai_use VALUES ` + c.known)
			}
			if got := w.run(w.start(fillCountry)[0].ID).Estimate; got != c.agreed {
				t.Errorf("agreed %d, want %d", got, c.agreed)
			}
		})
	}
}

func TestInstructionsThatChangeNothingAreNotStarted(t *testing.T) {
	w := newWorld(t)
	w.f.scope = Scope{}
	e := w.estimate(redoBritish)
	if !e.Nothing || e.Cost != "" || e.Tokens != 0 {
		t.Errorf("estimate %+v", e)
	}
	if _, err := w.s.Start(ctx, boss, []Subject{redoBritish}, e.Agreed); !errors.Is(err, ErrNothing) {
		t.Errorf("start: %v", err)
	}
}

func TestAScopeThatCannotBeToldIsEverythingWithTheText(t *testing.T) {
	w := newWorld(t)
	w.f.scopeErr = errors.New("down")
	id := w.start(redoBritish)[0].ID
	sc := w.run(id).Scope
	for _, key := range []string{"title", "date", "country"} {
		if !slicesHas(sc.Details, key) {
			t.Errorf("scope %v lacks %s", sc.Details, key)
		}
	}
	if !sc.Text || slicesHas(sc.Details, "origin") {
		t.Errorf("scope %+v", sc)
	}
}

func TestMoneyIsRoundedUp(t *testing.T) {
	t.Parallel()
	for micros, want := range map[int64]string{
		0: "less than $0.01", 9_999: "less than $0.01", 10_000: "$0.01", 10_001: "$0.02",
		230_000: "$0.30", 300_000: "$0.30", 999_000: "$1.00", 1_320_000: "$1.40",
		12_300_000: "$13.00", 234_000_000: "$240.00",
	} {
		if got := money(micros); got != want {
			t.Errorf("money(%d) = %q, want %q", micros, got, want)
		}
	}
}

// An exact total would tell how many documents there are, those unseen too.
func TestAnEstimateHoldsOnlyRoundSums(t *testing.T) {
	w := newWorld(t)
	w.f.bytes = docBytes + 333
	e := w.estimate(fillCountry)
	agreed, ok := parseAgreement(e.Agreed)
	if !ok || e.Tokens != 4_100_000 || agreed.Tokens != 4_100_000 || agreed.Cost == nil || *agreed.Cost != 210_000 {
		t.Errorf("%d tokens, agreed %+v", e.Tokens, agreed)
	}
	// Each of two subjects is rounded, so their shares are round too.
	runs := w.start(fillCountry, redoBritish)
	for _, r := range runs {
		if got := w.run(r.ID); got.Estimate != 210_000 || got.Tokens != 4_100_000 {
			t.Errorf("run %d is held to %d and %d tokens", r.ID, got.Estimate, got.Tokens)
		}
	}
}
