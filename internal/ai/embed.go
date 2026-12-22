package ai

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/rossetv/archive/internal/limits"
)

// DefaultEmbedModel is used when no embedding model is chosen.
const DefaultEmbedModel = "text-embedding-3-small"

// EmbedBatch is the most inputs sent in one embeddings call.
const EmbedBatch = 100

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
	for start := 0; start < len(inputs); start += EmbedBatch {
		batch := inputs[start:min(start+EmbedBatch, len(inputs))]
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
