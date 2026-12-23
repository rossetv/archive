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
	// askAfter is how many documents Claude trashes, or moves where others read
	// them, before the person is asked.
	askAfter  = 10
	answerFor = 10 * time.Minute
	// The first protocol on which a question can be put by a server that keeps no session.
	askProtocol = "2026-07-28"
	questionID  = "confirm"
)

// guard is what the server remembers between Claude's calls. A restart forgets
// it, which only means a question may be asked again.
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
	if c.trashed == 0 && c.shared == 0 {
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

// question is the state that goes out with a question and comes back with its answer.
type question struct {
	ID     string `json:"id"`
	User   int64  `json:"user"`
	Until  int64  `json:"until"`
	Change []byte `json:"change"`
}

// consent puts words to the person about the change tool would make with args.
// It returns nil once they said yes to that very change, and otherwise the
// result to answer with.
func (t *tools) consent(ctx context.Context, tool string, args any, words string) (*sdk.CallToolResult, error) {
	req := requestFrom(ctx)
	words = "Archive: " + words
	change, err := json.Marshal([]any{tool, args, words})
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(change)
	now := t.now()
	if q, ok := t.g.open(req.Params.RequestState); ok && q.User == t.p.UserID && now.Unix() < q.Until && hmac.Equal(q.Change, digest[:]) {
		answer, answered := req.Params.InputResponses[questionID].(*sdk.ElicitResult)
		if _, used := t.g.spent[q.ID]; answered && !used {
			for id, until := range t.g.spent {
				if now.After(until) {
					delete(t.g.spent, id)
				}
			}
			t.g.spent[q.ID] = time.Unix(q.Until, 0)
			if answer.Action == "accept" {
				return nil, nil
			}
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{
				Text: "The person did not say yes, so nothing was changed. Do not try again unless they tell you to."}}}, nil
		}
	}
	state, err := t.g.seal(question{ID: rand.Text(), User: t.p.UserID, Until: now.Add(answerFor).Unix(), Change: digest[:]})
	if err != nil {
		return nil, err
	}
	return &sdk.CallToolResult{
		InputRequests: sdk.InputRequestMap{questionID: &sdk.ElicitParams{Mode: "form", Message: words,
			RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}}}},
		RequestState: state,
	}, nil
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
	line, cut := cleantext.Cut(name, 60)
	if cut {
		line += "..."
	}
	return "‘" + strings.NewReplacer("‘", "'", "’", "'").Replace(line) + "’"
}

func counted(n int) string {
	if n == 1 {
		return "1 document"
	}
	return fmt.Sprintf("%d documents", n)
}

func changing(n int) string {
	if n == 1 {
		return "1 document changes"
	}
	return fmt.Sprintf("%d documents change", n)
}
