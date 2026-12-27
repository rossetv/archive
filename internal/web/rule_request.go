package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/suggest"
)

const (
	// A request with three questions and answers is far smaller.
	maxRequestBody = 32 << 10
	maxAsked       = 3
	maxQuestion    = 300
)

// ruleRequests asks the AI what would do what a household wants, and holds the
// requests now running, limited as the checks of rules are.
type ruleRequests struct {
	*settingsAPI
	advice  *ruleAdvice
	mu      sync.Mutex
	flights map[string]*requestFlight
}

// requestFlight is one request being asked; its answer is read once done is
// closed.
type requestFlight struct {
	done chan struct{}
	out  api.Suggestion
	err  error
}

func (s *ruleRequests) request(w http.ResponseWriter, r *http.Request) {
	var req api.RuleRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request")
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	long := req.Text == "" || utf8.RuneCountInString(req.Text) > maxRuleText || len(req.Asked) > maxAsked
	for _, a := range req.Asked {
		long = long || a.Question == "" || a.Answer == "" ||
			utf8.RuneCountInString(a.Question) > maxQuestion || utf8.RuneCountInString(a.Answer) > maxRuleText
	}
	if long {
		settingsFail(w, settingsBad("invalid request"))
		return
	}
	words, err := json.Marshal(req)
	if err != nil {
		settingsFail(w, err)
		return
	}

	s.mu.Lock()
	f, running := s.flights[string(words)]
	if !running {
		if len(s.flights) >= maxRuleChecks {
			s.mu.Unlock()
			ruleCheckBusy(w)
			return
		}
		f = &requestFlight{done: make(chan struct{}), err: errors.New("web: the request did not finish")}
		s.flights[string(words)] = f
	}
	s.mu.Unlock()
	if running {
		select {
		case <-f.done:
		case <-r.Context().Done():
			return
		}
	} else {
		s.fly(r.Context(), string(words), f, req)
	}

	switch {
	case errors.Is(f.err, rulecheck.ErrNotReady):
		JSON(w, http.StatusConflict, api.RuleAdviceRefusal{Error: "No AI is set up, so nothing could be suggested.", NotReady: true})
	case errors.Is(f.err, context.Canceled):
		ruleCheckBusy(w)
	case f.err != nil:
		settingsFail(w, f.err)
	default:
		JSON(w, http.StatusOK, f.out)
	}
}

// fly asks the AI. It goes on if its asker leaves, and ends with the program.
func (s *ruleRequests) fly(ctx context.Context, words string, f *requestFlight, req api.RuleRequest) {
	defer func() {
		s.mu.Lock()
		delete(s.flights, words)
		s.mu.Unlock()
		close(f.done)
	}()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ruleCheckTimeout)
	defer cancel()
	if s.Stopping != nil {
		defer context.AfterFunc(s.Stopping, cancel)()
	}
	failed := func(fault string) {
		f.out, f.err = api.Suggestion{Answers: []string{}, Failed: true, Fault: fault}, nil
	}
	c, choice, err := s.filingAI(ctx)
	switch {
	case unusableKey(err):
		failed("key")
		return
	case err != nil:
		f.err = err
		return
	case c == nil:
		f.err = rulecheck.ErrNotReady
		return
	}
	set, err := attributes.Load(ctx, s.DB.R)
	if err != nil {
		f.err = err
		return
	}
	rules, err := plainRules(ctx, s.DB.R, rulecheck.Filing)
	if err != nil {
		f.err = err
		return
	}
	out, _, err := suggest.Suggest(ctx, c, choice.Model, suggest.Request{Text: req.Text, Asked: req.Asked, Attributes: set, Instructions: rules})
	s.advice.note(ctx, providers[choice.Provider], err)
	if err != nil {
		slog.Warn("web: suggest a rule", "err", err)
		fault := checkFault(err)
		if fault == "" {
			fault = "unreachable"
		}
		failed(fault)
		return
	}
	f.out, f.err = out, nil
}
