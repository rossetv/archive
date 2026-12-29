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
	"net/http/httptrace"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/health"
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

// OutOfCredit and KeyRefusals are what follows the provider's name in the
// message for an unpaid account or a refused key.
const OutOfCredit = " is out of credit" //nolint:gosec // words of a message, not a credential

// SpendCapped follows the provider's name where a cap or a limit on spending is
// reached, in place of OutOfCredit.
const SpendCapped = " has reached a spend limit"

// KeyRefusals ends with the wordings that stored documents may still carry.
var KeyRefusals = []string{" refused the key", " refused this key", " key was refused", " refused access"}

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
	// Billing: the account is out of credit; retrying will not help.
	Billing
)

// Error is a classified failure. Message is safe to show in the UI.
type Error struct {
	Kind Kind
	// Message is Summary, then what the provider said of it.
	Message string
	// Summary is one sentence: what is wrong and what to do. Fault names the
	// kind of fix, as health.Status does.
	Summary    string
	Fault      string
	RetryAfter time.Duration // how long the provider asked to wait; 0 when it did not say
	// Pause says the provider asked to be waited for (429 or 529), which tells it
	// from a fault on the way there.
	Pause bool
	// NoModel says the model itself was refused, so no request to it can work.
	NoModel bool
	// Unsent says no connection was made, so nothing reached the provider.
	Unsent bool
	// Lost says the provider may have done the work, and be billing for it, and
	// its answer did not arrive.
	Lost bool
	// BadRequest marks a 400 that blamed neither the model nor the answer's
	// length, so what was sent may be what the provider would not take.
	BadRequest bool
	// Code is the provider's own code or type for a refusal, where it gave one.
	Code string
	// TooMany says a batch was refused because too much waits already.
	TooMany bool
	why     string
	// Gone says the batch or file asked for is no longer at the provider.
	Gone   bool
	status int
	asked  string
	// overCap says the request was refused for the answer length it allowed.
	overCap bool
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
	// InputTokens is the whole input, what was read from or written to the
	// cache included.
	InputTokens  int
	OutputTokens int
	CacheRead    int
	CacheWrite   int
}

// Model is one entry of a provider's model list.
type Model struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Embedding   bool   `json:"embedding"`
	Recommended bool   `json:"recommended"`
	// NoImages marks a model that cannot read a scanned page.
	NoImages bool `json:"no_images"`
}

// Client calls one provider with one key.
type Client struct {
	provider Provider
	key      string
	base     string
	hc       *http.Client
}

// SameAs reports whether both clients call the same provider with the same key.
func (c *Client) SameAs(o *Client) bool { return c.provider == o.provider && c.key == o.key }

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

// Name is the provider's name as people read it. Every refusal that is about
// the key or the account begins with it.
func (p Provider) Name() string {
	if p == Anthropic {
		return "Anthropic"
	}
	return "OpenAI"
}

func (c *Client) name() string { return c.provider.Name() }

// temporary is a failure that trying again later may get past.
func temporary(summary string) *Error {
	return &Error{Kind: Temporary, Message: summary, Summary: summary}
}

// busy is a temporary failure of the provider's own: documents are tried again
// by themselves, but a person who asked has to ask again.
func busy(what string) *Error {
	e := temporary(what + "; Archive tries again by itself.")
	e.asked = what + "; try again in a few minutes."
	return e
}

// ToAsker is the message for someone whose own request just failed.
func (e *Error) ToAsker() string {
	if e.asked != "" {
		return e.asked
	}
	return e.Message
}

func (c *Client) unreachable(err error) *Error {
	if errors.Is(err, context.DeadlineExceeded) {
		return temporary(c.name() + " didn’t answer in time; try again in a few minutes.")
	}
	return temporary("Archive can’t reach " + c.name() + "; check this server’s internet connection.")
}

// do sends one request and returns the body of a 2xx answer.
func (c *Client) do(ctx context.Context, method, path string, reqBody any) ([]byte, error) {
	var rd io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return nil, unbuilt()
		}
		rd = bytes.NewReader(b)
	}
	return c.call(ctx, method, path, "application/json", rd)
}

func unbuilt() *Error {
	return &Error{Kind: Permanent, Message: "could not build the AI request", Unsent: true}
}

// call is do for a body that is already bytes, of any type.
func (c *Client) call(ctx context.Context, method, path, contentType string, rd io.Reader) ([]byte, error) {
	resp, err := c.open(ctx, method, path, contentType, rd)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := c.read(resp)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			e.Lost = e.Kind == Temporary // the answer broke off; one too large did arrive
		}
		return nil, err
	}
	return body, nil
}

func (c *Client) read(resp *http.Response) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, c.unreachable(err)
	}
	if len(body) > maxBody {
		return nil, &Error{Kind: Permanent, Message: "AI provider answer was too large"}
	}
	return body, nil
}

// open sends one request and returns a 2xx answer with its body unread.
func (c *Client) open(ctx context.Context, method, path, contentType string, rd io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, unbuilt()
	}
	req.Header.Set("Content-Type", contentType)
	if c.provider == Anthropic {
		req.Header.Set("x-api-key", c.key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	connected := false
	req = req.WithContext(httptrace.WithClientTrace(req.Context(),
		&httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected = true }}))
	resp, err := c.hc.Do(req)
	if err != nil {
		// The url error never carries headers, so the key cannot leak here.
		e := c.unreachable(err)
		e.Unsent, e.Lost = !connected, connected
		return nil, e
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := c.read(resp)
	if err != nil {
		return nil, err
	}
	e := c.statusError(resp.StatusCode, resp.Header, body)
	e.status = resp.StatusCode
	return nil, e
}

// statusError reads a refused request. h is nil for an item of a batch.
func (c *Client) statusError(code int, h http.Header, body []byte) *Error {
	why := c.reason(body)
	// What a provider says about a key is not passed on.
	if code == 401 {
		why = ""
	}
	var r providerError
	_ = json.Unmarshal(body, &r)
	named, _ := r.Error.Code.(string)
	if named == "" {
		named = r.Error.Type
	}
	named = maskedKey.ReplaceAllString(named, "[key]")
	said := func(kind Kind, fault, summary string) *Error {
		msg := summary
		if why != "" {
			msg += " " + c.name() + " said: " + why
		}
		return &Error{Kind: kind, Fault: fault, Summary: summary, Message: msg, Code: named, why: why}
	}
	if summary := c.unpaid(code, h, r); summary != "" {
		return said(Billing, health.FaultBilling, summary)
	}
	switch {
	case code == 401:
		return said(Auth, health.FaultKey, c.name()+" refused the key; replace it in Settings, AI.")
	case code == 403:
		return said(Auth, health.FaultModel, c.name()+" refused this key access; allow it at "+c.name()+", or choose another model in Settings, AI.")
	case code == 429 || code == 529 || code >= 500:
		e := busy(c.name() + " is having trouble")
		if code == 429 {
			e = busy(c.name() + " is limiting requests")
		}
		e.Pause = code == 429 || code == 529
		e.RetryAfter = retryAfter(h)
		e.Code, e.why = named, why
		return e
	case code == 413:
		return &Error{Kind: Permanent, Message: "the request was too large for the AI provider"}
	}
	if why == "" {
		why = fmt.Sprintf("HTTP %d", code)
	}
	// Neither maker says by type or code whether a 400 was about the model or
	// about what it was sent, so only a model that is not there is blamed.
	if code == 404 || r.Error.Code == "model_not_found" {
		e := said(Permanent, health.FaultModel, c.modelRefused())
		e.NoModel = true
		return e
	}
	e := said(Permanent, "", c.name()+" refused this document.")
	e.overCap = code == 400 && (r.Error.Param == "max_output_tokens" || strings.Contains(r.Error.Message, "max_output_tokens"))
	e.BadRequest = code == 400 && !e.overCap
	return e
}

func (c *Client) modelRefused() string {
	return c.name() + " refused the request for this model; choose another model in Settings, AI."
}

// providerError is the error object both providers answer a refused request with.
type providerError struct {
	Error struct {
		Type    string `json:"type"`
		Code    any    `json:"code"`
		Param   string `json:"param"`
		Message string `json:"message"`
		Details struct {
			ErrorCode string `json:"error_code"`
		} `json:"details"`
	} `json:"error"`
}

// unpaid words a refusal that only paying, or a change to a limit on spending,
// gets past, and is "" for any other. OpenAI answers these as it does a rate
// limit, Anthropic as a rate limit or a bad request.
func (c *Client) unpaid(code int, h http.Header, r providerError) string {
	const then = ", then press Test in Settings, AI."
	var (
		name     = c.name()
		tierCap  = name + SpendCapped + ", your tier’s monthly cap; ask " + name + " for a higher tier or wait until next month" + then
		ownLimit = name + SpendCapped + " you set; raise or remove it at " + name + then
		credit   = name + OutOfCredit + "; add credit at " + name + then
	)
	switch r.Error.Code {
	case "billing_hard_limit_reached", "organization_spend_limit_exceeded",
		"project_spend_limit_exceeded", "api_key_spend_limit_exceeded":
		return ownLimit
	case "organization_usage_limit_exceeded":
		return name + SpendCapped + " it gave your account; ask " + name + " to raise it or wait until next month" + then
	case "credit_balance_exhausted", "billing_not_active":
		return credit
	}
	if r.Error.Details.ErrorCode == "enforced_spend_limit_reached" {
		return tierCap
	}
	// Some of Anthropic's caps are told apart only by their words. A wait it
	// names is a rate limit, whatever the words.
	if c.provider == Anthropic && (code == 400 || code == 429) && h.Get("Retry-After") == "" {
		said := r.Error.Message
		switch {
		case strings.HasPrefix(said, "You have reached your API usage limits"):
			return tierCap
		case strings.HasPrefix(said, "You have reached your specified API usage limits"),
			strings.HasPrefix(said, "You have reached your specified workspace API usage limits"):
			return ownLimit
		}
	}
	if code == 402 || r.Error.Type == "billing_error" || r.Error.Type == "insufficient_quota" ||
		code == 400 && strings.Contains(r.Error.Message, "credit balance is too low") {
		return credit
	}
	return ""
}

// retryAfter is how long the provider asked to wait, or 0. OpenAI's reset
// headers are not read: it says they are not for timing a retry.
func retryAfter(h http.Header) time.Duration {
	for _, header := range []struct {
		name string
		unit time.Duration
	}{{"Retry-After-Ms", time.Millisecond}, {"Retry-After", time.Second}} {
		// The bound keeps the product within a Duration.
		if n, err := strconv.ParseFloat(h.Get(header.name), 64); err == nil && n >= 0 && n < 1e9 {
			return time.Duration(n * float64(header.unit))
		}
	}
	if at, err := http.ParseTime(h.Get("Retry-After")); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

// maskedKey matches a key, or the part of one a provider echoes back.
var maskedKey = regexp.MustCompile(`\bsk-[\w*-]+`)

// maxReason caps, in runes, how much of a provider's explanation is shown.
const maxReason = 200

// reason is the provider's own explanation of a refused request, on one line
// and without the key.
func (c *Client) reason(body []byte) string {
	var r providerError
	if json.Unmarshal(body, &r) != nil {
		return ""
	}
	why := strings.Join(strings.Fields(r.Error.Message), " ")
	if c.key != "" {
		why = strings.ReplaceAll(why, c.key, "[key]")
	}
	why = maskedKey.ReplaceAllString(why, "[key]")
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
