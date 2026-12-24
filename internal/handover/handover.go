// Package handover sends a file to a one-time drop link of another app, and only
// to an app the owner listed.
package handover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	maxAnswer  = 8 << 10
	maxHeaders = 64 << 10
	maxName    = 255 // bytes, before percent-encoding
	maxEnding  = 32  // a longer one is no file ending worth keeping
)

// Target is an app files may be copied to.
type Target struct {
	Prefix string // what its links start with: https://<host>/drop#
	Inside string // where the file goes: http://<inside>/drop
	// JPEGSide, when set, has a HEIC photo sent as a JPEG with no longer side,
	// and of at most JPEGBytes when that is set too.
	JPEGSide, JPEGBytes int
}

// Host is the app's public host.
func (t Target) Host() string {
	return strings.TrimSuffix(strings.TrimPrefix(t.Prefix, "https://"), "/drop#")
}

// Parse reads a comma-separated list of https://<host>/drop#=http://<inside>/drop
// entries, each with an optional ;jpeg=<side> or ;jpeg=<side>x<bytes>.
func Parse(setting string) ([]Target, error) {
	var targets []Target
	seen := map[string]bool{}
	for entry := range strings.SplitSeq(setting, ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		bad := func(why string) ([]Target, error) {
			return nil, fmt.Errorf("the entry %q %s", entry, why)
		}
		address, option, hasOption := strings.Cut(entry, ";")
		public, inside, ok := strings.Cut(address, "#=")
		if !ok || !dropAddress(public, "https") || !dropAddress(inside, "http") {
			return bad("is not https://<host>/drop#=http://<inside>/drop")
		}
		t := Target{Prefix: public + "#", Inside: inside}
		if hasOption {
			value, ok := strings.CutPrefix(option, "jpeg=")
			side, size, hasSize := strings.Cut(value, "x")
			var err, sizeErr error
			t.JPEGSide, err = strconv.Atoi(side)
			if hasSize {
				t.JPEGBytes, sizeErr = strconv.Atoi(size)
			}
			if !ok || err != nil || sizeErr != nil || t.JPEGSide <= 0 || hasSize && t.JPEGBytes <= 0 {
				return bad("may end only in ;jpeg=<max side> or ;jpeg=<max side>x<max bytes>")
			}
		}
		if seen[t.Prefix] {
			return bad("names an app listed before")
		}
		seen[t.Prefix] = true
		targets = append(targets, t)
	}
	return targets, nil
}

// dropAddress reports whether s is scheme://<host>/drop and nothing more.
func dropAddress(s, scheme string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Host != "" && s == scheme+"://"+u.Host+"/drop"
}

// ErrNotSent means the app was not reached or not ready, so none of the file left.
var ErrNotSent = errors.New("the app was not reached or not ready")

// NotReady is ErrNotSent from an app that answered with a 5xx before any of the
// file left.
type NotReady struct {
	Reason string // the words that came back, empty when there were none
	Wait   int    // seconds the answer asked to wait, 0 when it did not say
}

func (*NotReady) Error() string { return ErrNotSent.Error() }
func (*NotReady) Unwrap() error { return ErrNotSent }

// Unclear means the file went out and it is not known whether the app took it.
type Unclear struct {
	Reason string // the words that came back, empty when there were none
	Wait   int    // seconds the answer asked to wait, 0 when it did not say
}

func (*Unclear) Error() string { return "the app may have taken the file" }

// Refused is an app's answer that it did not take the file.
type Refused struct {
	Status int
	Reason string // the app's own words, empty when it gave none
	Wait   int    // seconds until the link can be tried again, 0 when it did not say
}

func (*Refused) Error() string { return "the app did not take the file" }

// File is one file on its way.
type File struct {
	Name    string
	Since   time.Time // when the file came here; zero when not known
	Size    int64
	Content io.Reader
}

// Client copies files to the listed apps.
type Client struct {
	targets   []Target
	transport *http.Transport // used without an http.Client, which would add redirects

	mu    sync.Mutex
	turns map[int64]*turn // the users with a copy running
}

// turn is one user's copies: the one running and those waiting for it.
type turn struct {
	running chan struct{} // holds one; those waiting get it in the order they came
	copies  int
}

const (
	maxWaiting = 8 // copies of one user behind the running one
	queueWait  = 90 * time.Second
)

// ErrBusy means the user has a copy running and this one got no turn.
var ErrBusy = errors.New("another copy is running")

// New returns a client for targets.
func New(targets []Target) *Client {
	return &Client{targets: targets, turns: map[int64]*turn{}, transport: &http.Transport{
		Proxy:                  nil, // the file goes nowhere else
		DisableKeepAlives:      true,
		DisableCompression:     true,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: maxHeaders,
	}}
}

// Targets returns the listed apps.
func (c *Client) Targets() []Target { return c.targets }

// Claim waits for the one copy a user may have running, and holds it until
// release is called. The error is ErrBusy or ctx's.
func (c *Client) Claim(ctx context.Context, user int64) (release func(), err error) {
	c.mu.Lock()
	t := c.turns[user]
	if t == nil {
		t = &turn{running: make(chan struct{}, 1)}
		c.turns[user] = t
	}
	if t.copies > maxWaiting {
		c.mu.Unlock()
		return nil, ErrBusy
	}
	t.copies++
	c.mu.Unlock()
	leave := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if t.copies--; t.copies == 0 {
			delete(c.turns, user)
		}
	}
	timer := time.NewTimer(queueWait)
	defer timer.Stop()
	select {
	case t.running <- struct{}{}:
		return func() { <-t.running; leave() }, nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = ErrBusy
	}
	leave()
	return nil, err
}

var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)

// Link is a drop link of a listed app. It holds the link's secret code.
type Link struct {
	Target
	token string
}

// Match reads a link. It compares it as it was given: a parsed one could name
// another place than its text shows.
func (c *Client) Match(link string) (Link, bool) {
	for _, t := range c.targets {
		if token, ok := strings.CutPrefix(link, t.Prefix); ok && tokenRe.MatchString(token) {
			return Link{t, token}, true
		}
	}
	return Link{}, false
}

// Send posts f to link, once, and returns the app's answer when it has taken it.
// Any error is ErrNotSent or a *NotReady that wraps it, an *Unclear or a
// *Refused, and neither it nor the answer holds the link's code.
func (c *Client) Send(ctx context.Context, link Link, f File) (answer string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, link.Inside, nil)
	if err != nil {
		return "", ErrNotSent
	}
	var sent atomic.Bool
	req.Host = link.Host()
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Upload-Token", link.token)
	req.Header.Set("X-Drop-Name", url.PathEscape(cutName(f.Name)))
	if !f.Since.IsZero() {
		req.Header.Set("X-Drop-Since", f.Since.UTC().Format(time.RFC3339))
	}
	req.Body = io.NopCloser(&content{f.Content, &sent})
	req.ContentLength = f.Size
	// The app can refuse the link before the file goes out; a refusal in the
	// middle of the file could be lost with the connection.
	req.Header.Set("Expect", "100-continue")
	// Without it the whole file follows an early refusal that does not say
	// "Connection: close".
	req.Close = true
	res, err := c.transport.RoundTrip(req)
	if err != nil {
		// The transport's error may repeat what the app wrote, so it is dropped.
		if sent.Load() {
			return "", &Unclear{}
		}
		return "", ErrNotSent
	}
	defer func() { _ = res.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	var fields map[string]json.RawMessage
	if err != nil || len(data) > maxAnswer || json.Unmarshal(data, &fields) != nil {
		fields = nil
	}
	_, failed := fields["error"]
	ok := res.StatusCode == http.StatusOK || res.StatusCode == http.StatusCreated
	if ok && len(fields) > 0 && !failed && sent.Load() {
		return strings.ReplaceAll(string(data), link.token, "[code]"), nil
	}
	var reason string
	_ = json.Unmarshal(fields["error"], &reason) // no reason is one of the answers
	wait, err := strconv.Atoi(res.Header.Get("Retry-After"))
	if err != nil || wait < 0 {
		wait = 0
	}
	reason = strings.ReplaceAll(reason, link.token, "[code]")
	// A 5xx, whatever its words, may come from a proxy in front of an app that has the file.
	if res.StatusCode/100 == 2 || res.StatusCode >= 500 {
		if sent.Load() {
			return "", &Unclear{Reason: reason, Wait: wait}
		}
		if res.StatusCode >= 500 {
			return "", &NotReady{Reason: reason, Wait: wait}
		}
		return "", ErrNotSent
	}
	return "", &Refused{Status: res.StatusCode, Reason: reason, Wait: wait}
}

// content is a file on its way out. It notes when the first of it is asked for,
// since from then on the app may have it.
type content struct {
	r    io.Reader
	sent *atomic.Bool
}

func (c *content) Read(p []byte) (int, error) {
	c.sent.Store(true)
	return c.r.Read(p)
}

// cutName shortens name to maxName bytes between two characters, keeping its
// ending.
func cutName(name string) string {
	name = strings.ToValidUTF8(name, "_")
	if len(name) <= maxName {
		return name
	}
	ending := path.Ext(name)
	if len(ending) > maxEnding {
		ending = ""
	}
	n := maxName - len(ending)
	for !utf8.RuneStart(name[n]) {
		n--
	}
	return name[:n] + ending
}
