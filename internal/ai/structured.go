package ai

import (
	"context"
	"encoding/json"
)

// Classify runs one structured call: the answer is JSON matching schema.
// rules is static text; on Anthropic it is cached across calls.
func (c *Client) Classify(ctx context.Context, model, system, rules, user string, schema json.RawMessage) (json.RawMessage, Usage, error) {
	if c.provider == Anthropic {
		sys := []any{}
		if system != "" {
			sys = append(sys, map[string]any{"type": "text", "text": system})
		}
		if rules != "" {
			sys = append(sys, map[string]any{"type": "text", "text": rules, "cache_control": map[string]any{"type": "ephemeral"}})
		}
		return c.anthropicStructured(ctx, model, sys, []any{map[string]any{"type": "text", "text": user}}, schema)
	}
	instr := system
	if rules != "" {
		instr += "\n\n" + rules
	}
	return c.openAIStructured(ctx, model, instr, []any{map[string]any{"type": "input_text", "text": user}}, schema)
}

func (c *Client) anthropicStructured(ctx context.Context, model string, system, content []any, schema json.RawMessage) (json.RawMessage, Usage, error) {
	body, err := c.do(ctx, "POST", "/v1/messages", map[string]any{
		"model":      model,
		"max_tokens": 16000,
		"system":     system,
		"messages":   []any{map[string]any{"role": "user", "content": content}},
		"tools": []any{map[string]any{"name": "answer", "description": "Return the answer.",
			"input_schema": schema}},
		"tool_choice": map[string]any{"type": "tool", "name": "answer"},
	})
	if err != nil {
		return nil, Usage{}, err
	}
	var r struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type  string          `json:"type"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		Usage struct {
			In    int `json:"input_tokens"`
			Out   int `json:"output_tokens"`
			Cache int `json:"cache_read_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &r) != nil {
		return nil, Usage{}, malformed()
	}
	u := Usage{InputTokens: r.Usage.In, OutputTokens: r.Usage.Out, CacheRead: r.Usage.Cache}
	if r.StopReason == "refusal" {
		return nil, u, refused()
	}
	if r.StopReason == "max_tokens" {
		return nil, u, malformed()
	}
	for _, b := range r.Content {
		if b.Type == "tool_use" && len(b.Input) > 0 {
			return b.Input, u, nil
		}
	}
	return nil, u, malformed()
}

func (c *Client) openAIStructured(ctx context.Context, model, instructions string, content []any, schema json.RawMessage) (json.RawMessage, Usage, error) {
	body, err := c.do(ctx, "POST", "/v1/responses", map[string]any{
		"model":        model,
		"instructions": instructions,
		"input":        []any{map[string]any{"role": "user", "content": content}},
		"text": map[string]any{"format": map[string]any{
			"type": "json_schema", "name": "answer", "schema": schema, "strict": true}},
	})
	if err != nil {
		return nil, Usage{}, err
	}
	var r struct {
		Status string `json:"status"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			In      int `json:"input_tokens"`
			Out     int `json:"output_tokens"`
			Details struct {
				Cached int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &r) != nil {
		return nil, Usage{}, malformed()
	}
	u := Usage{InputTokens: r.Usage.In, OutputTokens: r.Usage.Out, CacheRead: r.Usage.Details.Cached}
	for _, o := range r.Output {
		for _, ct := range o.Content {
			switch ct.Type {
			case "refusal":
				return nil, u, refused()
			case "output_text":
				if !json.Valid([]byte(ct.Text)) {
					return nil, u, malformed()
				}
				return json.RawMessage(ct.Text), u, nil
			}
		}
	}
	return nil, u, malformed()
}
