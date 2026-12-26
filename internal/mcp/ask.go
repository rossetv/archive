package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/cleantext"
)

const (
	// askAfter is how many documents Claude trashes, moves where others read
	// them, or takes details from, each counted apart, before the person is asked.
	askAfter  = 10
	answerFor = 10 * time.Minute
	// The first protocol on which a question can be put by a server that keeps no session.
	askProtocol = "2026-07-28"
	questionID  = "confirm"
)

// guard is what the server remembers between Claude's calls. A restart forgets
// it: open questions are asked again, and the counts towards one start from
// nothing, so an app that cannot ask gets askAfter shared moves more.
type guard struct {
	// mu is held from a change's checks until it is made, so that two calls at
	// once cannot both pass them.
	mu    sync.Mutex
	key   []byte
	spent map[string]time.Time // answered questions, until they expire
	since map[int64]tally      // by user
}

// countedFor is how long a move counts towards the next question. The stretch
// starts with the first one counted, so nothing Claude does puts it off.
const countedFor = 24 * time.Hour

// tally counts what Claude did since the person last said yes, within countedFor of from.
type tally struct {
	trashed, shared int
	lost            []int64 // documents, each once however often it is edited
	from            time.Time
}

// counted forgets everyone's stretch that has run out and returns the user's.
func (g *guard) counted(user int64, now time.Time) tally {
	for id, c := range g.since {
		if now.Sub(c.from) >= countedFor {
			delete(g.since, id)
		}
	}
	if c, ok := g.since[user]; ok {
		return c
	}
	return tally{from: now}
}

func (g *guard) count(user int64, c tally) {
	if c.trashed == 0 && c.shared == 0 && len(c.lost) == 0 {
		delete(g.since, user)
		return
	}
	g.since[user] = c
}

func newGuard() *guard {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return &guard{key: key, spent: map[string]time.Time{}, since: map[int64]tally{}}
}

type requestKey struct{}

func requestFrom(ctx context.Context) *sdk.CallToolRequest {
	r, _ := ctx.Value(requestKey{}).(*sdk.CallToolRequest)
	return r
}

func canAsk(ctx context.Context) bool {
	req := requestFrom(ctx)
	if req == nil || req.ProtocolVersion() < askProtocol {
		return false
	}
	c := req.ClientCapabilities()
	return c != nil && c.Elicitation != nil && (c.Elicitation.Form != nil || c.Elicitation.URL == nil)
}

// asked reports whether the call brings back a question put to the person.
func asked(ctx context.Context) bool {
	req := requestFrom(ctx)
	return req != nil && req.Params.RequestState != ""
}

// question is the state that goes out with a question and comes back with its answer.
type question struct {
	ID     string `json:"id"`
	User   int64  `json:"user"`
	Until  int64  `json:"until"`
	Change []byte `json:"change"`
}

// refusal answers a call that carries the person's no, whatever has changed
// since they were asked; it is nil for any other call.
func (g *guard) refusal(req *sdk.CallToolRequest, now time.Time) *sdk.CallToolResult {
	given, answered := req.Params.InputResponses[questionID]
	if !answered {
		return nil
	}
	if answer, ok := given.(*sdk.ElicitResult); ok && answer != nil && answer.Action == "accept" {
		return nil
	}
	if q, ok := g.open(req.Params.RequestState); ok {
		g.mu.Lock()
		g.spend(q, now)
		g.mu.Unlock()
	}
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{
		Text: "The person did not say yes, so nothing was changed. Do not try again unless they tell you to."}}}
}

// digest is what a yes is given to: the call, and the names and documents it
// comes down to. A count that other calls move is no part of it.
func digest(tool string, args, what any) ([]byte, error) {
	change, err := json.Marshal([]any{tool, args, what})
	sum := sha256.Sum256(change)
	return sum[:], err
}

// saidYes reports whether the call carries the person's yes to this very
// change, and uses it up.
func (t *tools) saidYes(ctx context.Context, change []byte) bool {
	req := requestFrom(ctx)
	if req == nil {
		return false
	}
	answer, _ := req.Params.InputResponses[questionID].(*sdk.ElicitResult)
	now := t.now()
	q, ok := t.g.open(req.Params.RequestState)
	if !ok || answer == nil || answer.Action != "accept" || q.User != t.p.UserID || now.Unix() >= q.Until || !hmac.Equal(q.Change, change) {
		return false
	}
	if _, used := t.g.spent[q.ID]; used {
		return false
	}
	t.g.spend(q, now)
	return true
}

// spend marks a question as answered and forgets those that have expired.
func (g *guard) spend(q question, now time.Time) {
	for id, until := range g.spent {
		if now.After(until) {
			delete(g.spent, id)
		}
	}
	g.spent[q.ID] = time.Unix(q.Until, 0)
}

// ask is the result that puts words to the person about the change.
func (t *tools) ask(change []byte, words string) (*sdk.CallToolResult, error) {
	state, err := t.g.seal(question{ID: rand.Text(), User: t.p.UserID, Until: t.now().Add(answerFor).Unix(), Change: change})
	if err != nil {
		return nil, err
	}
	return &sdk.CallToolResult{
		InputRequests: sdk.InputRequestMap{questionID: &sdk.ElicitParams{Mode: "form", Message: "Archive: " + words,
			RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}}}},
		RequestState: state,
	}, nil
}

// consent returns nil once the person said yes to the change tool would make
// with args, which comes down to what, and otherwise the result that asks them.
func (t *tools) consent(ctx context.Context, tool string, args, what any, words string) (*sdk.CallToolResult, error) {
	change, err := digest(tool, args, what)
	if err != nil || t.saidYes(ctx, change) {
		return nil, err
	}
	return t.ask(change, words)
}

func (g *guard) mac(body []byte) []byte {
	h := hmac.New(sha256.New, g.key)
	h.Write(body)
	return h.Sum(nil)
}

func (g *guard) seal(q question) (string, error) {
	body, err := json.Marshal(q)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString(body) + "." + enc.EncodeToString(g.mac(body)), nil
}

func (g *guard) open(state string) (question, bool) {
	var q question
	a, b, _ := strings.Cut(state, ".")
	body, err1 := base64.RawURLEncoding.DecodeString(a)
	sum, err2 := base64.RawURLEncoding.DecodeString(b)
	if err1 != nil || err2 != nil || !hmac.Equal(sum, g.mac(body)) {
		return q, false
	}
	return q, json.Unmarshal(body, &q) == nil
}

func (t *tools) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// shown is a name as a question quotes it: one short line that cannot close its
// own quotes and go on in Archive's voice.
func shown(name string) string {
	line, cut := cleantext.Cut(cleantext.Blanks(name), 60)
	if cut {
		line += "..."
	}
	return "‘" + cleantext.PlainQuotes(line) + "’"
}

// few names the first of many.
func few(names []string) string {
	const most = 3
	if n := len(names); n > most {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), n-most)
	}
	return every(names)
}

func every(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

func counted(n int) string {
	if n == 1 {
		return "1 document"
	}
	return fmt.Sprintf("%d documents", n)
}

// noneSeen is said of a count of none: the change may still touch documents the
// person cannot see.
const noneSeen = "no document you can see changes"

func changing(n int) string {
	switch n {
	case 0:
		return noneSeen
	case 1:
		return "1 document changes"
	}
	return fmt.Sprintf("%d documents change", n)
}
