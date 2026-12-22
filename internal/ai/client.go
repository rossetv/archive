// Package ai talks to Anthropic and OpenAI over plain HTTP: page OCR,
// structured classification, embeddings and model listing.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Provider names a supported AI provider.
type Provider string

// Supported providers.
const (
	Anthropic Provider = "anthropic"
	OpenAI    Provider = "openai"
)

// maxBody caps how much of a response is read.
const maxBody = 16 << 20

// transport is shared by every client, so calls reuse connections.
var transport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	TLSHandshakeTimeout:   15 * time.Second,
	ResponseHeaderTimeout: 5 * time.Minute,
	MaxIdleConns:          8,
	MaxIdleConnsPerHost:   4,
	IdleConnTimeout:       90 * time.Second,
}

// Kind says what a caller should do about a failure.
type Kind int

// Failure kinds.
const (
	// Temporary: retry later (network, timeout, rate limit, 5xx, overloaded).
	Temporary Kind = iota + 1
	// Auth: the key was refused; retrying will not help.
	Auth
	// Permanent: the request or its answer is unusable; retrying will not help.
	Permanent
)

// Error is a classified failure. Message is safe to show in the UI.
type Error struct {
	Kind       Kind
	Message    string
	RetryAfter time.Duration // set for Temporary when the provider said how long
}

func (e *Error) Error() string { return e.Message }

// KindOf returns the kind of err, treating anything unclassified as Temporary.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return Temporary
}

// Usage is the token accounting of one call.
type Usage struct {
	InputTokens  int
	OutputTokens int
	CacheRead    int
}

// Model is one entry of a provider's model list.
type Model struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Embedding   bool   `json:"embedding"`
}

// Client calls one provider with one key.
type Client struct {
	provider Provider
	key      string
	base     string
	hc       *http.Client
}

// Option customises a Client.
type Option func(*Client)

// WithBaseURL points the client at another server (tests).
func WithBaseURL(u string) Option { return func(c *Client) { c.base = u } }

// WithHTTPClient replaces the HTTP client.
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.hc = h } }

// New builds a client. The key is held only by the returned client.
func New(provider Provider, apiKey string, opts ...Option) *Client {
	c := &Client{provider: provider, key: apiKey}
	switch provider {
	case Anthropic:
		c.base = "https://api.anthropic.com"
	default:
		c.base = "https://api.openai.com"
	}
	// No overall timeout: OCR can run for minutes, so the caller's ctx bounds it.
	c.hc = &http.Client{Transport: transport}
	for _, o := range opts {
		o(c)
	}
	// Go copies custom headers such as x-api-key to a redirect target, so never follow.
	hc := *c.hc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.hc = &hc
	return c
}

func (c *Client) name() string {
	if c.provider == Anthropic {
		return "Anthropic"
	}
	return "OpenAI"
}

func (c *Client) unavailable() *Error {
	return &Error{Kind: Temporary, Message: "AI provider unavailable, will retry"}
}

// do sends one request and returns the body of a 2xx answer.
func (c *Client) do(ctx context.Context, method, path string, reqBody any) ([]byte, error) {
	var rd io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return nil, &Error{Kind: Permanent, Message: "could not build the AI request"}
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, &Error{Kind: Permanent, Message: "could not build the AI request"}
	}
	req.Header.Set("Content-Type", "application/json")
	if c.provider == Anthropic {
		req.Header.Set("x-api-key", c.key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		// The url error never carries headers, so the key cannot leak here.
		return nil, c.unavailable()
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, c.unavailable()
	}
	if len(body) > maxBody {
		return nil, &Error{Kind: Permanent, Message: "AI provider answer was too large"}
	}
	if resp.StatusCode/100 == 2 {
		return body, nil
	}
	return nil, c.statusError(resp, body)
}

func (c *Client) statusError(resp *http.Response, body []byte) *Error {
	code := resp.StatusCode
	switch {
	case code == 401 || code == 403:
		return &Error{Kind: Auth, Message: c.name() + " key was refused"}
	case code == 429 || code == 529 || code >= 500:
		e := c.unavailable()
		if code == 429 {
			e.Message = c.name() + " rate limit reached, will retry"
		}
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
			e.RetryAfter = time.Duration(s) * time.Second
		}
		return e
	case code == 413:
		return &Error{Kind: Permanent, Message: "the request was too large for the AI provider"}
	default:
		msg := fmt.Sprintf("%s rejected the request (HTTP %d)", c.name(), code)
		if why := c.reason(body); why != "" {
			msg += ": " + why
		}
		return &Error{Kind: Permanent, Message: msg}
	}
}

// maxReason caps, in runes, how much of a provider's explanation is shown.
const maxReason = 200

// reason is the provider's own explanation of a refused request, on one line
// and without the key.
func (c *Client) reason(body []byte) string {
	var r struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &r) != nil {
		return ""
	}
	why := strings.Join(strings.Fields(r.Error.Message), " ")
	if c.key != "" {
		why = strings.ReplaceAll(why, c.key, "[key]")
	}
	if rs := []rune(why); len(rs) > maxReason {
		why = string(rs[:maxReason]) + "…"
	}
	return why
}

func refused() *Error {
	return &Error{Kind: Permanent, Message: "the model refused to read this page"}
}

func malformed() *Error {
	return &Error{Kind: Permanent, Message: "the model's answer was not in the expected format"}
}

// CheckKey makes one cheap call to see whether the key works.
func (c *Client) CheckKey(ctx context.Context) error {
	_, err := c.ListModels(ctx)
	return err
}
