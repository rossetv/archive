package ai

import (
	"math"
	"regexp"
)

// Prices are a model's, in dollars a million tokens, for single calls.
type Prices struct {
	In, Out, Write, Read float64
	// Half says the model can be sent in batches, at half of each price.
	Half bool
	// Thinks is the output tokens to expect of a call before any is known.
	Thinks int
}

// Read on 2026-12-27, from platform.claude.com/docs/en/about-claude/pricing and
// developers.openai.com/api/docs/pricing. Haiku 5.5 costs more over 100,000
// input tokens and OpenAI over 272,000, which a filing request never reaches.
var prices = map[Provider]map[string]Prices{
	Anthropic: {
		"claude-opus-5-6":   {4, 20, 5, 0.20, true, 1500},
		"claude-opus-5-5":   {4, 20, 5, 0.20, true, 1500},
		"claude-sonnet-5-6": {2, 10, 2.50, 0.10, true, 1500},
		"claude-sonnet-5-5": {2, 10, 2.50, 0.10, true, 1500},
		"claude-haiku-5-5":  {0.10, 0.50, 0.125, 0.01, true, 600},
		"claude-haiku-4-5":  {1, 5, 1.25, 0.10, true, 600},
	},
	OpenAI: {
		"gpt-6.1-terra": {1, 5, 1.25, 0.05, true, 600},
		"gpt-6-luna":    {0.10, 0.50, 0.125, 0.01, true, 600},
		"gpt-6.1-sol":   {2, 10, 2.50, 0.10, true, 600},
		"gpt-6.2-sol":   {2, 10, 2.50, 0.10, true, 600},
	},
}

// dated is the day a provider puts at the end of one release of a model's name.
var dated = regexp.MustCompile(`-(\d{8}|\d{4}-\d{2}-\d{2})$`)

// Price is what model costs; false when Archive does not know.
func Price(provider Provider, model string) (Prices, bool) {
	p, ok := prices[provider][dated.ReplaceAllString(model, "")]
	return p, ok
}

// Cost is what u costs, in millionths of a dollar, at the batch rate if half.
func (p Prices) Cost(u Usage, half bool) int64 {
	c := float64(u.InputTokens-u.CacheRead-u.CacheWrite)*p.In +
		float64(u.CacheRead)*p.Read + float64(u.CacheWrite)*p.Write + float64(u.OutputTokens)*p.Out
	if half {
		c /= 2
	}
	return int64(math.Round(c))
}
