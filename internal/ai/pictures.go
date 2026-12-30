package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
)

// Look runs one structured call about JPEG pictures, sent in the order given
// after ask: the answer is JSON matching schema.
func (c *Client) Look(ctx context.Context, model, system, ask string, pictures [][]byte, schema json.RawMessage) (json.RawMessage, Usage, error) {
	if c.provider == Anthropic {
		content := []any{map[string]any{"type": "text", "text": ask}}
		for _, p := range pictures {
			content = append(content, map[string]any{"type": "image", "source": map[string]any{
				"type": "base64", "media_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString(p)}})
		}
		return c.anthropicStructured(ctx, model, []any{map[string]any{"type": "text", "text": system}}, content, schema)
	}
	content := []any{map[string]any{"type": "input_text", "text": ask}}
	for _, p := range pictures {
		content = append(content, map[string]any{"type": "input_image",
			"image_url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(p)})
	}
	return c.openAIStructured(ctx, model, system, content, schema)
}
