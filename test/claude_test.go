package test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// claude is a Claude connector signed in as one person through Archive's own
// OAuth: it holds the bearer token and calls the tools at /mcp.
type claude struct {
	r      *rig
	bearer string
	id     int
}

const (
	callback = "https://claude.ai/api/mcp/auth_callback"
	verifier = "a-code-verifier-that-is-long-enough-to-pass-the-length-check-0123456789"
)

// connectClaude walks the connector's sign-in: register, the person allows it
// in their browser, the code is exchanged for a token.
func (r *rig) connectClaude(web *client) *claude {
	r.t.Helper()
	anon := r.browser()
	reg := anon.send("POST", "/oauth/register", map[string]any{"client_name": "Claude", "redirect_uris": []string{callback}}).want(r.t, 201)
	var rc struct {
		ClientID string `json:"client_id"`
	}
	reg.into(r.t, &rc)

	sum := sha256.Sum256([]byte(verifier))
	form := url.Values{"client_id": {rc.ClientID}, "redirect_uri": {callback}, "response_type": {"code"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"state": {"xyz"}, "decision": {"allow"}, "resource": {publicURL + "/mcp"}}
	// The person's browser first opens the consent page, whose form carries the token the post must send back.
	page := web.do("GET", "/oauth/authorize?"+form.Encode(), nil, nil).want(r.t, 200)
	m := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindSubmatch(page.Body)
	if m == nil {
		r.t.Fatalf("consent page has no csrf token: %s", page.Body)
	}
	form.Set("csrf", string(m[1]))
	auth := web.do("POST", "/oauth/authorize", form, nil).want(r.t, 302)
	loc, err := url.Parse(auth.Header.Get("Location"))
	must(r.t, err)
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("state") != "xyz" {
		r.t.Fatalf("authorize redirected to %s", loc)
	}
	tok := anon.do("POST", "/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {rc.ClientID},
		"code": {code}, "redirect_uri": {callback}, "code_verifier": {verifier}, "resource": {publicURL + "/mcp"}}, nil).want(r.t, 200)
	var tk struct {
		Access string `json:"access_token"`
	}
	tok.into(r.t, &tk)
	if tk.Access == "" {
		r.t.Fatalf("no access token: %s", tok.Body)
	}
	return &claude{r: r, bearer: tk.Access}
}

// toolResult is what a tool call answered.
type toolResult struct {
	IsError bool
	Text    string
	Data    json.RawMessage
}

func (cl *claude) rpc(method string, params any) (json.RawMessage, *resp) {
	cl.r.t.Helper()
	cl.id++
	body := map[string]any{"jsonrpc": "2.0", "id": cl.id, "method": method}
	if params != nil {
		body["params"] = params
	}
	c := cl.r.browser()
	res := c.do("POST", "/mcp", body, map[string]string{"Authorization": "Bearer " + cl.bearer,
		"Accept": "application/json, text/event-stream"})
	if res.Code != 200 {
		return nil, res
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	res.into(cl.r.t, &env)
	if env.Error != nil {
		cl.r.t.Fatalf("rpc %s: %s", method, env.Error.Message)
	}
	return env.Result, res
}

// call runs a tool and returns its answer.
func (cl *claude) call(tool string, args any) toolResult {
	cl.r.t.Helper()
	raw, res := cl.rpc("tools/call", map[string]any{"name": tool, "arguments": args})
	if raw == nil {
		cl.r.t.Fatalf("tool %s: status %d: %s", tool, res.Code, res.Body)
	}
	var out struct {
		IsError           bool            `json:"isError"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		Content           []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	must(cl.r.t, json.Unmarshal(raw, &out))
	tr := toolResult{IsError: out.IsError, Data: out.StructuredContent}
	if len(out.Content) > 0 {
		tr.Text = out.Content[0].Text
	}
	if tr.Data == nil && !out.IsError {
		tr.Data = json.RawMessage(tr.Text)
	}
	return tr
}

// ok runs a tool that must succeed and decodes its answer into v.
func (cl *claude) ok(tool string, args, v any) {
	cl.r.t.Helper()
	tr := cl.call(tool, args)
	if tr.IsError {
		cl.r.t.Fatalf("tool %s failed: %s", tool, tr.Text)
	}
	if v != nil {
		must(cl.r.t, json.Unmarshal(tr.Data, v))
	}
}

// tools lists the tool names the connector offers.
func (cl *claude) tools() []string {
	cl.r.t.Helper()
	raw, _ := cl.rpc("tools/list", nil)
	var out struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	must(cl.r.t, json.Unmarshal(raw, &out))
	var names []string
	for _, t := range out.Tools {
		names = append(names, t.Name)
	}
	return names
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
