package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

// Ask is one structured request, as Classify takes it.
type Ask struct {
	System, Rules, User string
	Schema              json.RawMessage
}

// Bytes is the length of everything the ask sends for the model to read.
func (a Ask) Bytes() int { return len(a.System) + len(a.Rules) + len(a.User) + len(a.Schema) }

// Classify runs one structured call: the answer is JSON matching schema.
// rules is static text; on Anthropic it is cached across calls.
func (c *Client) Classify(ctx context.Context, model, system, rules, user string, schema json.RawMessage) (json.RawMessage, Usage, error) {
	a := Ask{System: system, Rules: rules, User: user, Schema: schema}
	if c.provider == Anthropic {
		sys, content := a.anthropic()
		return c.anthropicStructured(ctx, model, sys, content, schema)
	}
	instr, content := a.openAI()
	return c.openAIStructured(ctx, model, instr, content, schema)
}

// anthropic is the system blocks and the message content of a.
func (a Ask) anthropic() (system, content []any) {
	system = []any{}
	if a.System != "" {
		system = append(system, map[string]any{"type": "text", "text": a.System})
	}
	if a.Rules != "" {
		system = append(system, map[string]any{"type": "text", "text": a.Rules, "cache_control": map[string]any{"type": "ephemeral"}})
	}
	return system, []any{map[string]any{"type": "text", "text": a.User}}
}

// openAI is the instructions and the input content of a.
func (a Ask) openAI() (instructions string, content []any) {
	instructions = a.System
	if a.Rules != "" {
		instructions += "\n\n" + a.Rules
	}
	return instructions, []any{map[string]any{"type": "input_text", "text": a.User}}
}

func (c *Client) anthropicStructured(ctx context.Context, model string, system, content []any, schema json.RawMessage) (json.RawMessage, Usage, error) {
	// Output that broke the schema is thrown away; asking once more usually works.
	raw, u, broken, err := c.anthropicCall(ctx, model, system, content, schema)
	if broken && mayAskAgain(ctx) {
		var again Usage
		raw, again, _, err = c.anthropicCall(ctx, model, system, content, schema)
		var e *Error
		if errors.As(err, &e) {
			// The first ask was answered and that is thrown away. An answer to this
			// one, however useless, was not lost.
			e.Unsent, e.Lost = false, e.Kind == Temporary
		}
		u = Usage{u.InputTokens + again.InputTokens, u.OutputTokens + again.OutputTokens, u.CacheRead + again.CacheRead, u.CacheWrite + again.CacheWrite}
	}
	return raw, u, err
}

// anthropicCall makes one request. broken reports that the provider gave up
// matching the schema, so the same request may be sent again.
func (c *Client) anthropicCall(ctx context.Context, model string, system, content []any, schema json.RawMessage) (raw json.RawMessage, u Usage, broken bool, err error) {
	body, err := c.do(ctx, "POST", "/v1/messages", anthropicRequest(model, system, content, schema))
	if err != nil {
		return nil, Usage{}, false, err
	}
	return anthropicAnswer(body)
}

func anthropicRequest(model string, system, content []any, schema json.RawMessage) map[string]any {
	// Not a forced tool call: current models refuse those with a 400.
	return map[string]any{
		"model":         model,
		"max_tokens":    16000,
		"system":        system,
		"messages":      []any{map[string]any{"role": "user", "content": content}},
		"output_config": map[string]any{"format": map[string]any{"type": "json_schema", "schema": schema}},
	}
}

// anthropicAnswer reads one message. broken is as anthropicCall says.
func anthropicAnswer(body []byte) (raw json.RawMessage, u Usage, broken bool, err error) {
	var r struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			In    int `json:"input_tokens"`
			Out   int `json:"output_tokens"`
			Read  int `json:"cache_read_input_tokens"`
			Write int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &r) != nil {
		return nil, Usage{}, false, malformed()
	}
	// Anthropic counts what the cache read and wrote apart from the input.
	u = Usage{InputTokens: r.Usage.In + r.Usage.Read + r.Usage.Write, OutputTokens: r.Usage.Out, CacheRead: r.Usage.Read, CacheWrite: r.Usage.Write}
	switch r.StopReason {
	case "refusal":
		return nil, u, false, refused()
	case "schema_enforcement_failed":
		return nil, u, true, malformed()
	case "max_tokens":
		return nil, u, false, malformed()
	}
	var text strings.Builder
	for _, b := range r.Content {
		if b.Type == "text" {
			text.WriteString(b.Text)
		}
	}
	if !json.Valid([]byte(text.String())) {
		return nil, u, false, malformed()
	}
	return json.RawMessage(text.String()), u, false, nil
}

func (c *Client) openAIStructured(ctx context.Context, model, instructions string, content []any, schema json.RawMessage) (json.RawMessage, Usage, error) {
	limit, id := c.openAILimit(model)
	req := openAIRequest(model, instructions, content, schema, limit)
	body, err := c.do(ctx, "POST", "/v1/responses", req)
	var refusal *Error
	// Refused for its length, a request made no answer: the resend is not asked about.
	if limit == maxOpenAIOutput && errors.As(err, &refusal) && refusal.overCap {
		rememberShort(id)
		req["max_output_tokens"] = smallerOpenAIOutput
		body, err = c.do(ctx, "POST", "/v1/responses", req)
	}
	if err != nil {
		return nil, Usage{}, err
	}
	return openAIAnswer(body)
}

// openAILimit is the answer length to ask for, and the name a refusal of the
// longer one is remembered under.
func (c *Client) openAILimit(model string) (limit int, id string) {
	id = c.base + " " + model
	if takesShortOnly(id) {
		return smallerOpenAIOutput, id
	}
	return maxOpenAIOutput, id
}

func openAIRequest(model, instructions string, content []any, schema json.RawMessage, limit int) map[string]any {
	return map[string]any{
		"model":             model,
		"instructions":      instructions,
		"max_output_tokens": limit,
		"input":             []any{map[string]any{"role": "user", "content": content}},
		"text": map[string]any{"format": map[string]any{
			"type": "json_schema", "name": "answer", "schema": schema, "strict": true}},
		// Answers are kept for 30 days unless asked not to be.
		"store": false,
	}
}

func openAIAnswer(body []byte) (json.RawMessage, Usage, error) {
	var r struct {
		Status     string `json:"status"`
		Incomplete struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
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
				Write  int `json:"cache_write_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &r) != nil {
		return nil, Usage{}, malformed()
	}
	u := Usage{InputTokens: r.Usage.In, OutputTokens: r.Usage.Out, CacheRead: r.Usage.Details.Cached, CacheWrite: r.Usage.Details.Write}
	// Cut off for length, however whole what is left of it looks.
	if r.Status == "incomplete" && r.Incomplete.Reason == "max_output_tokens" {
		return nil, u, malformed()
	}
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

type askAgainKey struct{}

// WithAskAgain has ask say, before a request that may have made an answer is
// sent again, whether it may be: a caller that counts what it sends must hear of
// that one too.
func WithAskAgain(ctx context.Context, ask func() bool) context.Context {
	return context.WithValue(ctx, askAgainKey{}, ask)
}

func mayAskAgain(ctx context.Context) bool {
	ask, ok := ctx.Value(askAgainKey{}).(func() bool)
	return !ok || ask()
}

// maxOpenAIOutput bounds one answer, reasoning included.
const maxOpenAIOutput = 32000

// smallerOpenAIOutput is for models that refuse the bound above: some take 16,384 at most.
const smallerOpenAIOutput = 16000

// maxShortModels bounds what is remembered: a person types a model's name.
const maxShortModels = 64

// shortModels are those that refused maxOpenAIOutput since the start. Clients
// are made for each job, so it is kept here.
var shortModels = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

func takesShortOnly(model string) bool {
	shortModels.Lock()
	defer shortModels.Unlock()
	return shortModels.m[model]
}

func rememberShort(model string) {
	shortModels.Lock()
	defer shortModels.Unlock()
	if len(shortModels.m) >= maxShortModels {
		clear(shortModels.m)
	}
	shortModels.m[model] = true
}
