package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/reprocess"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

// One press adds at most an attribute and an instruction; a few more are let be.
const mostSubjects = 4

func (s *settingsAPI) reprocessRoutes(r *Registry) {
	const ms = authz.ManageSettings
	r.Handle("POST", "/api/reprocess/estimate", ms, s.estimateRuns)
	r.Handle("POST", "/api/reprocess", ms, s.startRuns)
	r.Handle("GET", "/api/reprocess", ms, s.listRuns)
	r.Handle("POST", "/api/reprocess/{id}/stop", ms, s.stopRun)
	r.Handle("POST", "/api/reprocess/{id}/carry-on", ms, s.carryOnRun)
	r.Handle("POST", "/api/reprocess/{id}/retry", ms, s.retryRun)
	r.Handle("GET", "/api/reprocess/{id}/changes", ms, s.runChanges)
	r.Handle("POST", "/api/reprocess/{id}/undo", ms, s.undoRun)
}

// subjects refuses what no page sends, so that nothing of unbounded size goes to
// the AI.
func subjects(in []api.ReprocessSubject) ([]reprocess.Subject, error) {
	bad := settingsBad("invalid request")
	if len(in) == 0 || len(in) > mostSubjects {
		return nil, bad
	}
	out := make([]reprocess.Subject, len(in))
	for i, s := range in {
		forms := 0
		for _, is := range []bool{s.Key != "", s.Draft != nil, len(s.Rules) > 0} {
			if is {
				forms++
			}
		}
		if forms != 1 || len(s.Rules) > maxRules {
			return nil, bad
		}
		for _, rule := range s.Rules {
			if strings.TrimSpace(rule) == "" || utf8.RuneCountInString(rule) > maxRuleText {
				return nil, bad
			}
		}
		if d := s.Draft; d != nil {
			kinds := []attributes.Kind{attributes.One, attributes.Several, attributes.ID, attributes.Text, attributes.Date, attributes.Amount}
			if d.Name == "" || utf8.RuneCountInString(d.Name) > limits.AttributeNameRunes ||
				d.Rule == "" || utf8.RuneCountInString(d.Rule) > limits.AttributeRuleRunes || !slices.Contains(kinds, attributes.Kind(d.Kind)) {
				return nil, bad
			}
		}
		out[i] = reprocess.Subject{Key: s.Key, Way: s.Way, Draft: s.Draft, Rules: s.Rules}
	}
	return out, nil
}

func reprocessFail(w http.ResponseWriter, err error) {
	var changed *reprocess.EstimateChanged
	var moved *reprocess.RunChanged
	switch {
	case errors.As(err, &changed):
		JSON(w, http.StatusConflict, api.EstimateRefusal{Error: "estimate_changed", Estimate: changed.Estimate})
	case errors.As(err, &moved):
		JSON(w, http.StatusConflict, moved.Run)
	case errors.Is(err, reprocess.ErrForbidden), errors.Is(err, store.ErrForbidden):
		Error(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, reprocess.ErrNotFound), errors.Is(err, store.ErrNotFound):
		Error(w, http.StatusNotFound, "not found")
	case errors.Is(err, reprocess.ErrNoKey):
		Error(w, http.StatusConflict, "no_key")
	case errors.Is(err, reprocess.ErrAlreadyRunning):
		Error(w, http.StatusConflict, "already_running")
	case errors.Is(err, reprocess.ErrNotStored):
		Error(w, http.StatusConflict, "not_stored")
	case errors.Is(err, reprocess.ErrNothing):
		Error(w, http.StatusConflict, "nothing")
	case errors.Is(err, reprocess.ErrRunning):
		Error(w, http.StatusConflict, "running")
	case errors.Is(err, reprocess.ErrUndone):
		Error(w, http.StatusConflict, "undone")
	case errors.Is(err, store.ErrInvalid):
		Error(w, http.StatusConflict, strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "))
	default:
		settingsFail(w, err)
	}
}

func (s *settingsAPI) estimateRuns(w http.ResponseWriter, r *http.Request) {
	var req api.EstimateRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	subs, err := subjects(req.Subjects)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out, err := s.Reprocess.Estimate(r.Context(), p, subs)
	if err != nil {
		reprocessFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) startRuns(w http.ResponseWriter, r *http.Request) {
	var req api.ReprocessRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	subs, err := subjects(req.Subjects)
	if err != nil {
		settingsFail(w, err)
		return
	}
	runs, err := s.Reprocess.Start(r.Context(), p, subs, req.Agreed)
	if err != nil {
		reprocessFail(w, err)
		return
	}
	for _, run := range runs {
		s.auditRun(r, "started", run, agreedFigure(r.Context(), s, run.ID))
	}
	JSON(w, http.StatusOK, api.RunsResponse{Runs: runs})
}

// agreedFigure is what a run was agreed to take, as the security log says it.
func agreedFigure(ctx context.Context, s *settingsAPI, id int64) string {
	run, err := reprocess.Get(context.WithoutCancel(ctx), s.DB.R, id)
	switch {
	case err != nil || run.Rate == "free":
		return ""
	case run.Priced:
		return fmt.Sprintf("about $%.2f", float64(run.Estimate)/1e6)
	}
	return fmt.Sprintf("about %d tokens", run.Tokens)
}

// auditRun logs what was done to a run. An instruction run's name is the
// instruction, which the log never holds.
func (s *settingsAPI) auditRun(r *http.Request, action string, run api.Run, figure string) {
	name := run.Name
	if run.Key == "" {
		name = "instructions"
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "reprocess", "action": action, "name": name, "figure": figure})
}

func (s *settingsAPI) listRuns(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	runs, err := s.Reprocess.List(r.Context(), p)
	if err != nil {
		reprocessFail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.RunsResponse{Runs: runs})
}

func (s *settingsAPI) stopRun(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	id, err := settingsID(r, "id")
	if err != nil {
		reprocessFail(w, err)
		return
	}
	run, err := s.Reprocess.Stop(r.Context(), p, id)
	if err != nil {
		reprocessFail(w, err)
		return
	}
	s.auditRun(r, "stopped", run, run.Cost)
	JSON(w, http.StatusOK, run)
}

func (s *settingsAPI) carryOnRun(w http.ResponseWriter, r *http.Request) {
	s.resumeRun(w, r, "carried_on", func(ctx context.Context, p authz.Principal, id int64, rest string) (api.Run, error) {
		return s.Reprocess.CarryOn(ctx, p, id, rest)
	})
}

func (s *settingsAPI) retryRun(w http.ResponseWriter, r *http.Request) {
	s.resumeRun(w, r, "retried", func(ctx context.Context, p authz.Principal, id int64, rest string) (api.Run, error) {
		return s.Reprocess.Retry(ctx, p, id, rest)
	})
}

func (s *settingsAPI) resumeRun(w http.ResponseWriter, r *http.Request, action string,
	do func(context.Context, authz.Principal, int64, string) (api.Run, error)) {
	var req api.RestRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	id, err := settingsID(r, "id")
	if err != nil {
		reprocessFail(w, err)
		return
	}
	run, err := do(r.Context(), p, id, req.Rest)
	if err != nil {
		reprocessFail(w, err)
		return
	}
	s.auditRun(r, action, run, req.Rest)
	JSON(w, http.StatusOK, run)
}

func (s *settingsAPI) runChanges(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	id, err := settingsID(r, "id")
	if err != nil {
		reprocessFail(w, err)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	out, err := s.Reprocess.Changes(r.Context(), p, id, after, limit)
	if err != nil {
		reprocessFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) undoRun(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	id, err := settingsID(r, "id")
	if err != nil {
		reprocessFail(w, err)
		return
	}
	run, err := reprocess.Get(r.Context(), s.DB.R, id)
	if err != nil {
		reprocessFail(w, err)
		return
	}
	out, err := s.Reprocess.Undo(r.Context(), p, id)
	if err != nil {
		reprocessFail(w, err)
		return
	}
	s.auditRun(r, "undone", api.Run{Key: run.Key, Name: run.Name}, "")
	JSON(w, http.StatusOK, out)
}

// wakeRuns tells the reprocessing loop that a rule may have changed.
func (s *settingsAPI) wakeRuns() {
	if s.Reprocess != nil && s.Reprocess.Wake != nil {
		s.Reprocess.Wake()
	}
}
