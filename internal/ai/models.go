package ai

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// recommended are the models suggested first, in order of preference.
var recommended = []string{"claude-sonnet-5-6", "claude-haiku-5-5", "gpt-6.1-terra", "gpt-6-luna", DefaultEmbedModel}

// rank is a model's place among the recommended, after all of them if it is none.
func rank(id string) int {
	if i := slices.Index(recommended, id); i >= 0 {
		return i
	}
	return len(recommended)
}

// ListModels returns the provider's models, recommended ones first. For OpenAI
// only chat/vision families (gpt-*, o-series, chatgpt-*) and text-embedding-*
// are kept, minus audio, realtime, image, search, tts, transcribe and
// moderation variants and those openAICannot names.
func (c *Client) ListModels(ctx context.Context) ([]Model, error) {
	path := "/v1/models"
	if c.provider == Anthropic {
		path += "?limit=1000"
	}
	body, err := c.do(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &r) != nil {
		return nil, malformed()
	}
	out := []Model{}
	for _, m := range r.Data {
		if m.ID == "" {
			continue
		}
		mod := Model{ID: m.ID, DisplayName: m.DisplayName, Recommended: rank(m.ID) < len(recommended)}
		if mod.DisplayName == "" {
			mod.DisplayName = m.ID
		}
		if c.provider == OpenAI {
			keep, emb := openAIFamily(m.ID)
			if !keep || openAICannot(m.ID) {
				continue
			}
			mod.Embedding = emb
			mod.NoImages = strings.HasPrefix(m.ID, "o3-mini")
		}
		out = append(out, mod)
	}
	slices.SortStableFunc(out, func(a, b Model) int { return cmp.Compare(rank(a.ID), rank(b.ID)) })
	return out, nil
}

// openAICannot reports a model no step works with: Embed asks for a vector size
// ada-002 cannot give, and the others cannot answer to a schema.
func openAICannot(id string) bool {
	if id == "text-embedding-ada-002" || id == "gpt-4" || id == "gpt-4o-2024-05-13" {
		return true
	}
	for _, old := range []string{"gpt-3.5", "gpt-4-", "chatgpt-4o", "o1-mini", "o1-preview"} {
		if strings.HasPrefix(id, old) {
			return true
		}
	}
	return false
}

func openAIFamily(id string) (keep, embedding bool) {
	if strings.HasPrefix(id, "text-embedding-") {
		return true, true
	}
	for _, bad := range []string{"audio", "realtime", "image", "search", "tts", "transcribe", "moderation", "instruct", "codex"} {
		if strings.Contains(id, bad) {
			return false, false
		}
	}
	if strings.HasPrefix(id, "gpt-") || strings.HasPrefix(id, "chatgpt-") {
		return true, false
	}
	// o1, o3, o4-mini ...
	if len(id) >= 2 && id[0] == 'o' && id[1] >= '0' && id[1] <= '9' {
		return true, false
	}
	return false, false
}
