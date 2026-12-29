package ai

// Batches are the providers' half-price route: many requests sent at once and
// answered within a day.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/health"
)

// Item is one ask of a batch. Its ID matches ^[a-zA-Z0-9_-]{1,64}$, is the only
// one of its kind in the batch and begins with the batch's token and a hyphen.
type Item struct {
	ID  string
	Ask Ask
}

// Sent names a batch at the provider, and the files it has there.
type Sent struct {
	ID    string
	Files []string
}

// Match is a batch FindBatch took for the one looked for.
type Match struct {
	Sent Sent
	// Proved says the batch is known to be the one. When it is not, it may be
	// another's: it must not be cancelled or deleted, and nothing may be sent
	// in its place until a later FindBatch settles it.
	Proved bool
}

// Look is how a batch stands.
type Look struct {
	Ended bool
	// TooMany says the batch was refused because too much waits already: fewer
	// may be sent once those before them are done.
	TooMany bool
	// Failed is why the whole batch was refused, if it was.
	Failed error
	Sent   Sent
}

// Answer is what became of one item. An item the provider's answers leave out,
// as after a cancel, was not billed.
type Answer struct {
	ID    string
	Raw   json.RawMessage
	Usage Usage
	// Err is an *Error. A Temporary one may be sent again.
	Err error
	// Sent says the item reached the model. A cancelled or expired one, or one
	// refused for its model, did not, and is not billed.
	Sent bool
}

const (
	// batchLife is how long OpenAI keeps the files of a batch if Archive does
	// not delete them itself.
	batchLife = 3 * 24 * 60 * 60

	// Either clock may be hours out, and a time zone set wrong puts it up to a
	// day out.
	madeWithin = 24 * time.Hour

	// A provider may take a while to list a batch it has made.
	listedWithin = 5 * time.Minute
)

var batchID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// batchLimits are the most requests and bytes each provider takes in one batch.
var batchLimits = map[Provider]struct{ items, bytes int }{
	Anthropic: {100_000, 256 << 20},
	OpenAI:    {50_000, 200 << 20},
}

// SendBatch sends items as one batch. token names it, so that FindBatch can look
// for it: after an error of Kind Temporary that is neither Unsent nor TooMany,
// the batch may have been made, and must be looked for before anything is sent
// again.
func (c *Client) SendBatch(ctx context.Context, model, token string, items []Item) (Sent, error) {
	if !batchID.MatchString(token) || len(items) == 0 || len(items) > batchLimits[c.provider].items {
		return Sent{}, unbuilt()
	}
	seen := map[string]bool{}
	for _, it := range items {
		if !batchID.MatchString(it.ID) || !strings.HasPrefix(it.ID, token+"-") || seen[it.ID] {
			return Sent{}, unbuilt()
		}
		seen[it.ID] = true
	}
	if c.provider == Anthropic {
		return c.sendAnthropic(ctx, model, items)
	}
	return c.sendOpenAI(ctx, model, token, items)
}

func tooLarge() *Error {
	return &Error{Kind: Permanent, Message: "the batch was too large for the AI provider", Unsent: true}
}

// unsure is a 2xx answer that does not say what was made.
func (c *Client) unsure() *Error {
	return temporary(c.name() + " didn’t say whether it took the batch.")
}

func (c *Client) sendAnthropic(ctx context.Context, model string, items []Item) (Sent, error) {
	requests := make([]any, len(items))
	for i, it := range items {
		system, content := it.Ask.anthropic()
		requests[i] = map[string]any{"custom_id": it.ID, "params": anthropicRequest(model, system, content, it.Ask.Schema)}
	}
	b, err := json.Marshal(map[string]any{"requests": requests})
	if err != nil {
		return Sent{}, unbuilt()
	}
	if len(b) > batchLimits[Anthropic].bytes {
		return Sent{}, tooLarge()
	}
	body, err := c.call(ctx, "POST", "/v1/messages/batches", "application/json", bytes.NewReader(b))
	if err != nil {
		return Sent{}, c.refusedCreate(err)
	}
	var r struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &r) != nil || r.ID == "" {
		return Sent{}, c.unsure()
	}
	return Sent{ID: r.ID}, nil
}

func (c *Client) sendOpenAI(ctx context.Context, model, token string, items []Item) (Sent, error) {
	limit, _ := c.openAILimit(model)
	_, known := Price(OpenAI, model)
	var lines bytes.Buffer
	enc := json.NewEncoder(&lines)
	for _, it := range items {
		instructions, content := it.Ask.openAI()
		req := openAIRequest(model, instructions, content, it.Ask.Schema, limit)
		if known {
			// With no breakpoint given, nothing is cached and no write is billed.
			req["prompt_cache_options"] = map[string]any{"mode": "explicit"}
		}
		if enc.Encode(map[string]any{"custom_id": it.ID, "method": "POST", "url": "/v1/responses", "body": req}) != nil {
			return Sent{}, unbuilt()
		}
	}
	if lines.Len() > batchLimits[OpenAI].bytes {
		return Sent{}, tooLarge()
	}
	file, err := c.upload(ctx, token+".jsonl", lines.Bytes())
	if err != nil {
		return Sent{}, c.refusedCreate(err)
	}
	body, err := c.do(ctx, "POST", "/v1/batches", map[string]any{
		"input_file_id": file, "endpoint": "/v1/responses", "completion_window": "24h",
		// The model and the limit are needed to read a refusal of the length.
		"metadata":             map[string]string{"token": token, "model": model, "limit": strconv.Itoa(limit)},
		"output_expires_after": map[string]any{"anchor": "created_at", "seconds": batchLife},
	})
	if err != nil {
		err = c.refusedCreate(err)
		var e *Error
		// A batch that may have been made still needs its file.
		if errors.As(err, &e) && (e.Kind != Temporary || e.Unsent || e.TooMany) {
			_ = c.deleteFile(ctx, file)
		}
		return Sent{}, err
	}
	var r openAIBatch
	if json.Unmarshal(body, &r) != nil || r.ID == "" {
		return Sent{}, c.unsure()
	}
	return Sent{ID: r.ID, Files: []string{file}}, nil
}

// upload stores a batch's requests at OpenAI and returns the file's id.
func (c *Client) upload(ctx context.Context, name string, data []byte) (string, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	err := errors.Join(
		w.WriteField("purpose", "batch"),
		w.WriteField("expires_after[anchor]", "created_at"),
		w.WriteField("expires_after[seconds]", strconv.Itoa(batchLife)))
	part, ferr := w.CreateFormFile("file", name)
	if err != nil || ferr != nil {
		return "", unbuilt()
	}
	if _, err := part.Write(data); err != nil || w.Close() != nil {
		return "", unbuilt()
	}
	body, err := c.call(ctx, "POST", "/v1/files", w.FormDataContentType(), &b)
	if err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &r) != nil || r.ID == "" {
		return "", c.unsure()
	}
	return r.ID, nil
}

type openAIBatch struct {
	ID       string            `json:"id"`
	Status   string            `json:"status"`
	Created  int64             `json:"created_at"`
	Input    string            `json:"input_file_id"`
	Output   string            `json:"output_file_id"`
	Error    string            `json:"error_file_id"`
	Metadata map[string]string `json:"metadata"`
	Errors   struct {
		Data []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"data"`
	} `json:"errors"`
}

func (b openAIBatch) ended() bool {
	return b.Status == "completed" || b.Status == "failed" || b.Status == "expired" || b.Status == "cancelled"
}

// sent is b with every file known of it.
func (b openAIBatch) sent(known ...string) Sent {
	s := Sent{ID: b.ID}
	for _, f := range append(slices.Clone(known), b.Input, b.Output, b.Error) {
		if f != "" && !slices.Contains(s.Files, f) {
			s.Files = append(s.Files, f)
		}
	}
	return s
}

type anthropicBatch struct {
	ID      string         `json:"id"`
	Status  string         `json:"processing_status"`
	Created time.Time      `json:"created_at"`
	Results string         `json:"results_url"`
	Counts  map[string]int `json:"request_counts"`
}

func batchPath(p Provider, id string) string {
	if p == Anthropic {
		return "/v1/messages/batches/" + url.PathEscape(id)
	}
	return "/v1/batches/" + url.PathEscape(id)
}

// gone words the refusal of a batch or file that is not there, which otherwise
// reads as a refusal of the model.
func (c *Client) gone(err error) error {
	var e *Error
	if errors.As(err, &e) && e.status == http.StatusNotFound {
		msg := c.name() + " no longer has this batch."
		return &Error{Kind: Permanent, Message: msg, Summary: msg, Gone: true}
	}
	return err
}

func isGone(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Gone
}

// get reads one answer of the batch routes into v.
func (c *Client) get(ctx context.Context, path string, v any) error {
	body, err := c.do(ctx, "GET", path, nil)
	if err != nil {
		return c.gone(err)
	}
	if json.Unmarshal(body, v) != nil {
		return temporary(c.name() + " sent an answer Archive couldn’t read.")
	}
	return nil
}

// FindBatch looks for the batch of n items that was sent under token at or
// shortly after after, when the reply to SendBatch was lost. False with no
// error means there is none, and it may be sent. At OpenAI a file left without
// its batch is then deleted. A batch sent a short while ago may not be listed
// yet: not finding it is then a Temporary error.
func (c *Client) FindBatch(ctx context.Context, token string, after time.Time, n int) (Match, bool, error) {
	if c.provider == Anthropic {
		return c.findAnthropic(ctx, token, after, n)
	}
	return c.findOpenAI(ctx, token, after)
}

// tooSoon is the error of not finding a batch sent at after while it may still
// turn up.
func (c *Client) tooSoon(after time.Time) error {
	if time.Since(after) < listedWithin {
		return temporary(c.name() + " doesn’t list the batch yet.")
	}
	return nil
}

// findAnthropic has only the count and the time to go by until a batch has
// ended and its results name the ids.
func (c *Client) findAnthropic(ctx context.Context, token string, after time.Time, n int) (Match, bool, error) {
	var candidate Match
	from, to := after.Add(-madeWithin), after.Add(madeWithin)
	for cursor := ""; ; {
		var page struct {
			Data []anthropicBatch `json:"data"`
			More bool             `json:"has_more"`
			Last string           `json:"last_id"`
		}
		path := "/v1/messages/batches?limit=100"
		if cursor != "" {
			path += "&after_id=" + url.QueryEscape(cursor)
		}
		if err := c.get(ctx, path, &page); err != nil {
			return Match{}, false, err
		}
		for _, b := range page.Data {
			total := 0
			for _, k := range b.Counts {
				total += k
			}
			if b.Created.Before(from) || b.Created.After(to) || total != n {
				continue
			}
			if b.Status != "ended" {
				candidate = Match{Sent: Sent{ID: b.ID}}
				continue
			}
			// Results that have gone can prove nothing and hold nothing to keep.
			if b.Results == "" {
				continue
			}
			ours, err := c.beginsWith(ctx, b.ID, token+"-")
			if err != nil {
				return Match{}, false, err
			}
			if ours {
				return Match{Sent: Sent{ID: b.ID}, Proved: true}, true, nil
			}
		}
		// The newest come first.
		if !page.More || page.Last == "" || len(page.Data) == 0 || page.Data[len(page.Data)-1].Created.Before(from) {
			if candidate.Sent.ID == "" {
				return Match{}, false, c.tooSoon(after)
			}
			return candidate, true, nil
		}
		cursor = page.Last
	}
}

var errEnough = errors.New("enough")

// beginsWith reports whether an ended Anthropic batch's ids begin with prefix,
// by the first of its results.
func (c *Client) beginsWith(ctx context.Context, id, prefix string) (bool, error) {
	ours := false
	err := c.lines(ctx, batchPath(Anthropic, id)+"/results", func(line []byte) error {
		var r anthropicResult
		if json.Unmarshal(line, &r) != nil || r.ID == "" {
			return c.cutShort()
		}
		ours = strings.HasPrefix(r.ID, prefix)
		return errEnough
	})
	if errors.Is(err, errEnough) {
		err = nil
	}
	return ours, err
}

func (c *Client) findOpenAI(ctx context.Context, token string, after time.Time) (Match, bool, error) {
	from := after.Add(-madeWithin).Unix()
	for cursor := ""; ; {
		var page struct {
			Data []openAIBatch `json:"data"`
			More bool          `json:"has_more"`
			Last string        `json:"last_id"`
		}
		path := "/v1/batches?limit=100"
		if cursor != "" {
			path += "&after=" + url.QueryEscape(cursor)
		}
		if err := c.get(ctx, path, &page); err != nil {
			return Match{}, false, err
		}
		for _, b := range page.Data {
			if b.Metadata["token"] == token {
				return Match{Sent: b.sent(), Proved: true}, true, nil
			}
		}
		// The order of the list is not promised, so it is only left early where
		// this page shows the newest coming first.
		newestFirst := slices.IsSortedFunc(page.Data, func(a, b openAIBatch) int { return int(b.Created - a.Created) })
		if !page.More || page.Last == "" || len(page.Data) == 0 || newestFirst && page.Data[len(page.Data)-1].Created < from {
			break
		}
		cursor = page.Last
	}
	if err := c.tooSoon(after); err != nil {
		return Match{}, false, err
	}
	return Match{}, false, c.deleteNamed(ctx, token+".jsonl")
}

// deleteNamed deletes the batch files of that name.
func (c *Client) deleteNamed(ctx context.Context, name string) error {
	var ids []string
	for cursor := ""; ; {
		var page struct {
			Data []struct {
				ID   string `json:"id"`
				Name string `json:"filename"`
			} `json:"data"`
			More bool   `json:"has_more"`
			Last string `json:"last_id"`
		}
		path := "/v1/files?purpose=batch&limit=10000"
		if cursor != "" {
			path += "&after=" + url.QueryEscape(cursor)
		}
		if err := c.get(ctx, path, &page); err != nil {
			return err
		}
		for _, f := range page.Data {
			if f.Name == name {
				ids = append(ids, f.ID)
			}
		}
		if !page.More || page.Last == "" {
			break
		}
		cursor = page.Last
	}
	for _, id := range ids {
		if err := c.deleteFile(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// LookBatch asks how a batch stands. Its Sent holds the files known by now.
func (c *Client) LookBatch(ctx context.Context, s Sent) (Look, error) {
	if c.provider == Anthropic {
		var b anthropicBatch
		if err := c.get(ctx, batchPath(Anthropic, s.ID), &b); err != nil {
			return Look{}, err
		}
		return Look{Ended: b.Status == "ended", Sent: s}, nil
	}
	var b openAIBatch
	if err := c.get(ctx, batchPath(OpenAI, s.ID), &b); err != nil {
		return Look{}, err
	}
	l := Look{Ended: b.ended(), Sent: b.sent(s.Files...)}
	if b.Status == "failed" {
		e := c.batchFailure(b)
		l.TooMany, l.Failed = e.TooMany, e
	}
	return l, nil
}

// refusedBatch is the one place a refusal of a whole batch is read; e is how the
// same refusal reads for a single request. The providers document few of these,
// so one that is not known keeps the provider's code and words, and is never
// taken to be about the model.
func (c *Client) refusedBatch(e *Error) *Error {
	why := strings.ToLower(e.why)
	switch {
	// First, or a spend cap's 429 reads as too much waiting.
	case e.Kind == Billing:
		return e
	case strings.Contains(strings.ToLower(e.Code), "token_limit") || strings.Contains(why, "enqueued token") ||
		c.provider == Anthropic && e.status == http.StatusTooManyRequests:
		t := temporary(c.name() + " has too much waiting; Archive sends less once that is done.")
		t.TooMany, t.Code = true, e.Code
		t.Pause, t.RetryAfter = e.Pause, e.RetryAfter
		return t
	case e.Kind != Permanent:
		return e
	case e.Code == "model_not_found" || c.provider == Anthropic && e.status == http.StatusNotFound:
		e.NoModel, e.Fault, e.Summary = true, health.FaultModel, c.modelRefused()
	default:
		e.NoModel, e.Fault, e.Summary = false, "", c.name()+" refused the batch."
		if e.Code != "" {
			e.Summary = c.name() + " refused the batch (" + e.Code + ")."
		}
	}
	e.BadRequest, e.Message = false, e.Summary
	if e.why != "" {
		e.Message += " " + c.name() + " said: " + e.why
	}
	return e
}

// batchFailure reads why OpenAI ended a batch as failed.
func (c *Client) batchFailure(b openAIBatch) *Error {
	var first *Error
	for _, d := range b.Errors.Data {
		var p providerError
		p.Error.Type, p.Error.Code, p.Error.Message = d.Code, d.Code, d.Message
		body, _ := json.Marshal(p)
		e := c.refusedBatch(c.statusError(http.StatusBadRequest, nil, body))
		if e.TooMany {
			return e
		}
		if first == nil {
			first = e
		}
	}
	if first == nil {
		first = c.refusedBatch(&Error{Kind: Permanent})
	}
	return first
}

// refusedCreate words a create's refusal as one of a batch.
func (c *Client) refusedCreate(err error) error {
	var e *Error
	if errors.As(err, &e) && e.status != 0 {
		return c.refusedBatch(e)
	}
	return err
}

// BatchAnswers reads the answers of an ended batch, in whatever order the
// provider holds them, and stops at the first error of each.
func (c *Client) BatchAnswers(ctx context.Context, s Sent, each func(Answer) error) error {
	if c.provider == Anthropic {
		return c.lines(ctx, batchPath(Anthropic, s.ID)+"/results", func(line []byte) error {
			var r anthropicResult
			if json.Unmarshal(line, &r) != nil || r.ID == "" {
				return c.cutShort()
			}
			return each(c.anthropicItem(r))
		})
	}
	var b openAIBatch
	if err := c.get(ctx, batchPath(OpenAI, s.ID), &b); err != nil {
		return err
	}
	if !b.ended() {
		return c.stillGoing()
	}
	for _, file := range []string{b.Output, b.Error} {
		if file == "" {
			continue
		}
		err := c.lines(ctx, "/v1/files/"+url.PathEscape(file)+"/content", func(line []byte) error {
			var r openAIResult
			if json.Unmarshal(line, &r) != nil || r.ID == "" {
				return c.cutShort()
			}
			return each(c.openAIItem(b, r))
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) cutShort() *Error {
	return temporary(c.name() + "’s answers arrived incomplete.")
}

func (c *Client) stillGoing() *Error { return temporary(c.name() + " is still working on the batch.") }

// lines reads a JSONL answer of any size a line at a time.
func (c *Client) lines(ctx context.Context, path string, each func([]byte) error) error {
	resp, err := c.open(ctx, "GET", path, "application/json", nil)
	if err != nil {
		return c.gone(err)
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(nil, maxBody)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		if err := each(sc.Bytes()); err != nil {
			return err
		}
	}
	switch err := sc.Err(); {
	case errors.Is(err, bufio.ErrTooLong):
		return &Error{Kind: Permanent, Message: "AI provider answer was too large"}
	case errors.Is(err, io.ErrUnexpectedEOF):
		return c.cutShort()
	case err != nil:
		return c.unreachable(err)
	}
	return nil
}

type anthropicResult struct {
	ID     string `json:"custom_id"`
	Result struct {
		Type    string          `json:"type"`
		Message json.RawMessage `json:"message"`
		Error   json.RawMessage `json:"error"`
	} `json:"result"`
}

// anthropicStatus is the status a single call answers each type of error with.
var anthropicStatus = map[string]int{
	"invalid_request_error": 400, "authentication_error": 401, "billing_error": 402, "permission_error": 403,
	"not_found_error": 404, "request_too_large": 413, "rate_limit_error": 429, "overloaded_error": 529,
}

// unread is an item the batch ended without sending to the model.
func unread(id, why string) Answer {
	return Answer{ID: id, Err: temporary(why)}
}

const (
	cancelledItem = "the batch was cancelled before this document was read"
	expiredItem   = "the batch ran out of time before this document was read"
)

func (c *Client) anthropicItem(r anthropicResult) Answer {
	switch r.Result.Type {
	case "succeeded":
		raw, u, broken, err := anthropicAnswer(r.Result.Message)
		if broken {
			// A single call asks again at once; a batch cannot.
			err = temporary("the model's answer was not in the expected format")
		}
		return Answer{ID: r.ID, Raw: raw, Usage: u, Err: err, Sent: true}
	case "canceled":
		return unread(r.ID, cancelledItem)
	case "expired":
		return unread(r.ID, expiredItem)
	}
	var p providerError
	_ = json.Unmarshal(r.Result.Error, &p)
	status, ok := anthropicStatus[p.Error.Type]
	if !ok {
		status = http.StatusInternalServerError
	}
	e := c.statusError(status, nil, r.Result.Error)
	return Answer{ID: r.ID, Err: e, Sent: !e.NoModel}
}

type openAIResult struct {
	ID       string `json:"custom_id"`
	Response *struct {
		Status int             `json:"status_code"`
		Body   json.RawMessage `json:"body"`
	} `json:"response"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func (c *Client) openAIItem(b openAIBatch, r openAIResult) Answer {
	if r.Error != nil {
		switch r.Error.Code {
		case "batch_expired":
			return unread(r.ID, expiredItem)
		case "batch_cancelled":
			return unread(r.ID, cancelledItem)
		}
	}
	if r.Response == nil {
		return Answer{ID: r.ID, Err: busy(c.name() + " is having trouble"), Sent: true}
	}
	if r.Response.Status == http.StatusOK {
		raw, u, err := openAIAnswer(r.Response.Body)
		return Answer{ID: r.ID, Raw: raw, Usage: u, Err: err, Sent: true}
	}
	e := c.statusError(r.Response.Status, nil, r.Response.Body)
	if e.overCap && b.Metadata["limit"] == strconv.Itoa(maxOpenAIOutput) {
		rememberShort(c.base + " " + b.Metadata["model"])
		e = temporary("the model takes a shorter answer; Archive asks again for one.")
	}
	return Answer{ID: r.ID, Err: e, Sent: !e.NoModel}
}

// CancelBatch stops a batch. One that has ended already is no error.
func (c *Client) CancelBatch(ctx context.Context, s Sent) error {
	if _, err := c.do(ctx, "POST", batchPath(c.provider, s.ID)+"/cancel", nil); err != nil {
		if l, lerr := c.LookBatch(ctx, s); lerr == nil && l.Ended {
			return nil
		}
		return c.gone(err)
	}
	return nil
}

// DeleteBatch removes what the provider holds of a batch: an Anthropic batch, or
// an OpenAI batch's files. A batch still going must be cancelled and have ended
// first. What is gone already is no error.
func (c *Client) DeleteBatch(ctx context.Context, s Sent) error {
	if c.provider == Anthropic {
		_, err := c.do(ctx, "DELETE", batchPath(Anthropic, s.ID), nil)
		if err = c.gone(err); isGone(err) {
			return nil
		}
		return err
	}
	var b openAIBatch
	switch err := c.get(ctx, batchPath(OpenAI, s.ID), &b); {
	case isGone(err):
	case err != nil:
		return err
	case !b.ended():
		return c.stillGoing()
	}
	var first error
	for _, f := range b.sent(s.Files...).Files {
		if err := c.deleteFile(ctx, f); first == nil {
			first = err
		}
	}
	return first
}

func (c *Client) deleteFile(ctx context.Context, id string) error {
	_, err := c.do(ctx, "DELETE", "/v1/files/"+url.PathEscape(id), nil)
	if err = c.gone(err); isGone(err) {
		return nil
	}
	return err
}
