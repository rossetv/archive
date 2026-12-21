package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
)

const ocrSystem = "You transcribe scanned pages. Transcribe each page image faithfully, keeping the reading order. " +
	"Add no commentary, summary or translation. Mark any part you cannot read as [unreadable]. " +
	"Return every page, numbered from 1 in the order given."

var ocrSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["pages"],"properties":{"pages":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["page","text"],"properties":{"page":{"type":"integer"},"text":{"type":"string"}}}}}}`)

// OCR reads JPEG page images and returns the text of each, in the order given.
// The caller keeps each call within the page and byte limits.
func (c *Client) OCR(ctx context.Context, model string, pages [][]byte) ([]string, Usage, error) {
	if len(pages) == 0 {
		return nil, Usage{}, nil
	}
	const ask = "Transcribe these pages."
	var raw json.RawMessage
	var u Usage
	var err error
	if c.provider == Anthropic {
		content := []any{map[string]any{"type": "text", "text": ask}}
		for _, p := range pages {
			content = append(content, map[string]any{"type": "image", "source": map[string]any{
				"type": "base64", "media_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString(p)}})
		}
		raw, u, err = c.anthropicStructured(ctx, model, []any{map[string]any{"type": "text", "text": ocrSystem}}, content, ocrSchema)
	} else {
		content := []any{map[string]any{"type": "input_text", "text": ask}}
		for _, p := range pages {
			content = append(content, map[string]any{"type": "input_image",
				"image_url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(p)})
		}
		raw, u, err = c.openAIStructured(ctx, model, ocrSystem, content, ocrSchema)
	}
	if err != nil {
		return nil, u, err
	}
	var r struct {
		Pages []struct {
			Page int    `json:"page"`
			Text string `json:"text"`
		} `json:"pages"`
	}
	if json.Unmarshal(raw, &r) != nil || len(r.Pages) != len(pages) {
		return nil, u, malformed()
	}
	out := make([]string, len(pages))
	seen := make([]bool, len(pages))
	for _, p := range r.Pages {
		if p.Page < 1 || p.Page > len(pages) || seen[p.Page-1] {
			return nil, u, malformed()
		}
		seen[p.Page-1] = true
		out[p.Page-1] = p.Text
	}
	return out, u, nil
}
