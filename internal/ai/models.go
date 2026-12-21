package ai

import (
	"context"
	"encoding/json"
	"strings"
)

// ListModels returns the provider's models. For OpenAI only chat/vision
// families (gpt-*, o-series, chatgpt-*) and text-embedding-* are kept, minus
// audio, realtime, image, search, tts, transcribe and moderation variants.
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
		mod := Model{ID: m.ID, DisplayName: m.DisplayName}
		if mod.DisplayName == "" {
			mod.DisplayName = m.ID
		}
		if c.provider == OpenAI {
			keep, emb := openAIFamily(m.ID)
			if !keep {
				continue
			}
			mod.Embedding = emb
		}
		out = append(out, mod)
	}
	return out, nil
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
