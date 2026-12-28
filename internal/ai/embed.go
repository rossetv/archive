package ai

import (
	"context"
	"encoding/json"
	"sort"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/limits"
)

// DefaultEmbedModel is used when no embedding model is chosen.
const DefaultEmbedModel = "text-embedding-3-small"

// EmbedBatch is the most inputs sent in one embeddings call.
const EmbedBatch = 100

// embedBatchLetters ends a call early: a script that takes several tokens a
// letter would otherwise pass the provider's limit on tokens in one request.
const embedBatchLetters = 75_000

// Embed returns one vector of limits.EmbedDims floats per input (OpenAI only).
func (c *Client) Embed(ctx context.Context, model string, inputs []string) ([][]float32, Usage, error) {
	var usage Usage
	if c.provider != OpenAI {
		return nil, usage, &Error{Kind: Permanent, Message: "Anthropic has no embeddings; choose OpenAI for meaning search"}
	}
	if model == "" {
		model = DefaultEmbedModel
	}
	out := make([][]float32, 0, len(inputs))
	for start := 0; start < len(inputs); {
		batch := embedBatch(inputs[start:])
		start += len(batch)
		body, err := c.do(ctx, "POST", "/v1/embeddings", map[string]any{
			"model": model, "input": batch, "dimensions": limits.EmbedDims, "encoding_format": "float",
		})
		if err != nil {
			return nil, usage, err
		}
		var r struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
			Usage struct {
				PromptTokens int `json:"prompt_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &r) != nil || len(r.Data) != len(batch) {
			return nil, usage, malformed()
		}
		sort.Slice(r.Data, func(i, j int) bool { return r.Data[i].Index < r.Data[j].Index })
		for _, d := range r.Data {
			if len(d.Embedding) != limits.EmbedDims {
				return nil, usage, malformed()
			}
			out = append(out, d.Embedding)
		}
		usage.InputTokens += r.Usage.PromptTokens
	}
	return out, usage, nil
}

// embedBatch is the inputs from the front that go in one call, at least one.
func embedBatch(inputs []string) []string {
	n, letters := 0, 0
	for ; n < min(EmbedBatch, len(inputs)); n++ {
		letters += utf8.RuneCountInString(inputs[n])
		if n > 0 && letters > embedBatchLetters {
			break
		}
	}
	return inputs[:n]
}
