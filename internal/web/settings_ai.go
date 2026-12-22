package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

// provider says where a provider's key lives and how its health is named.
type provider struct {
	id           ai.Provider
	secret, host string
	part         string
}

var providers = map[string]provider{
	"anthropic": {ai.Anthropic, secrets.AnthropicKey, secrets.AnthropicHost, health.AIAnthropic},
	"openai":    {ai.OpenAI, secrets.OpenAIKey, secrets.OpenAIHost, health.AIOpenAI},
}

func (s *settingsAPI) secretStatus(ctx context.Context, p provider) (api.SecretStatus, error) {
	return s.statusOf(ctx, p.secret, p.part)
}

func (s *settingsAPI) statusOf(ctx context.Context, name, part string) (api.SecretStatus, error) {
	st, err := s.Secrets.Status(ctx, name)
	if err != nil {
		return api.SecretStatus{}, err
	}
	out := api.SecretStatus{Set: st.Set, NeedsReentry: st.NeedsReentry, LastStatus: s.healthDetail(part)}
	if st.Set {
		t := st.SetAt.UTC().Format(time.RFC3339)
		out.SetAt = &t
	}
	return out, nil
}

func (s *settingsAPI) aiResponse(ctx context.Context) (api.AISettingsResponse, error) {
	cfg, err := s.Store.AI(ctx)
	if err != nil {
		return api.AISettingsResponse{}, err
	}
	out := api.AISettingsResponse{
		Read:     api.AIStep{Provider: cfg.OCR.Provider, Model: cfg.OCR.Model},
		Classify: api.AIStep{Provider: cfg.Classify.Provider, Model: cfg.Classify.Model},
		Embed:    api.AIStep{Provider: cfg.Embed.Provider, Model: cfg.Embed.Model},
		Reindex:  api.Reindex{Percent: 100},
	}
	if out.AnthropicKey, err = s.secretStatus(ctx, providers["anthropic"]); err != nil {
		return out, err
	}
	if out.OpenAIKey, err = s.secretStatus(ctx, providers["openai"]); err != nil {
		return out, err
	}
	if s.Reindex != nil {
		out.Reindex.Running, out.Reindex.Percent = s.Reindex(ctx)
	}
	return out, nil
}

func (s *settingsAPI) getAI(w http.ResponseWriter, r *http.Request) {
	out, err := s.aiResponse(r.Context())
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func checkStep(st api.AIStep) (settings.AIChoice, error) {
	if _, ok := providers[st.Provider]; !ok {
		return settings.AIChoice{}, settingsBad("unknown provider")
	}
	m := strings.TrimSpace(st.Model)
	if m == "" || len(m) > 200 {
		return settings.AIChoice{}, settingsBad("choose a model")
	}
	return settings.AIChoice{Provider: st.Provider, Model: m}, nil
}

// refusedKey stops a key the provider refuses from being saved. A provider that
// cannot be asked does not stop it.
func (s *settingsAPI) refusedKey(ctx context.Context, u api.SecretUpdate, p provider) error {
	if !u.Present || u.Value == nil {
		return nil
	}
	var ae *ai.Error
	if err := s.newClient(p, strings.TrimSpace(*u.Value)).CheckKey(ctx); errors.As(err, &ae) && ae.Kind == ai.Auth {
		why := ae.Message
		if ae.Fault == health.FaultKey {
			why = p.id.Name() + " refused the key; check that all of it was copied."
		}
		return settingsBad(why + " Any saved key is unchanged.")
	}
	return nil
}

// applyKey stores, removes or leaves a provider key as the request says.
func (s *settingsAPI) applyKey(ctx context.Context, u api.SecretUpdate, p provider) error {
	switch {
	case !u.Present:
		return nil
	case u.Value == nil:
		return s.Secrets.Remove(ctx, p.secret)
	case strings.TrimSpace(*u.Value) == "":
		return settingsBad("the key is empty")
	}
	return s.Secrets.Set(ctx, p.secret, p.host, strings.TrimSpace(*u.Value))
}

func (s *settingsAPI) putAI(w http.ResponseWriter, r *http.Request) {
	var req api.AISettingsRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	ctx := r.Context()
	// A request with no step choices only changes keys, so a fresh install can save a key first.
	keysOnly := req.Read == (api.AIStep{}) && req.Classify == (api.AIStep{}) && req.Embed == (api.AIStep{})
	var read, cls, emb settings.AIChoice
	if !keysOnly {
		var err1, err2, err3 error
		read, err1 = checkStep(req.Read)
		cls, err2 = checkStep(req.Classify)
		// Meaning search is optional: no embed choice turns it off.
		if req.Embed != (api.AIStep{}) {
			emb, err3 = checkStep(req.Embed)
		}
		if err := errors.Join(err1, err2, err3); err != nil {
			settingsFail(w, settingsBad("choose a provider and model for reading and classifying"))
			return
		}
	}
	for _, k := range []struct {
		u api.SecretUpdate
		p provider
	}{{req.AnthropicKey, providers["anthropic"]}, {req.OpenAIKey, providers["openai"]}} {
		if k.u.Present && k.u.Value != nil && strings.TrimSpace(*k.u.Value) == "" {
			settingsFail(w, settingsBad("the key is empty"))
			return
		}
		if err := s.refusedKey(ctx, k.u, k.p); err != nil {
			settingsFail(w, err)
			return
		}
	}
	cfg, err := s.Store.AI(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	// Keys go in first: saving the config starts a re-embed that needs them.
	for _, k := range []struct {
		u api.SecretUpdate
		p provider
	}{{req.AnthropicKey, providers["anthropic"]}, {req.OpenAIKey, providers["openai"]}} {
		if err := s.applyKey(ctx, k.u, k.p); err != nil {
			settingsFail(w, err)
			return
		}
		// What was last heard of the provider was about the old key.
		if k.u.Present && s.Health != nil {
			s.Health.Forget(k.p.part)
		}
	}
	if !keysOnly {
		cfg.OCR, cfg.Classify, cfg.Embed = read, cls, emb
	}
	// Saved even when unchanged: only a save tells of a new key.
	n, restarted := s.restarting(ctx, func() { err = s.Store.Put(ctx, settings.KeyAI, cfg) })
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "ai"})
	out, err := s.aiResponse(ctx)
	if err != nil {
		settingsFail(w, err)
		return
	}
	if n > 0 {
		out.Restarted = restarted
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) client(ctx context.Context, name string) (*ai.Client, provider, error) {
	p, ok := providers[name]
	if !ok {
		return nil, p, settingsBad("unknown provider")
	}
	key, err := s.Secrets.Use(ctx, p.secret, p.host)
	if err != nil {
		return nil, p, err
	}
	return s.newClient(p, key), p, nil
}

func (s *settingsAPI) newClient(p provider, key string) *ai.Client {
	if s.NewAI != nil {
		return s.NewAI(p.id, key)
	}
	return ai.New(p.id, key)
}

// aiMessage is what a person may read about a failed provider call.
func aiMessage(err error) string {
	var ae *ai.Error
	switch {
	case errors.As(err, &ae):
		return ae.Message
	case errors.Is(err, secrets.ErrNeedsReentry):
		return "There is no working key saved. Enter it again."
	}
	return "The key could not be checked."
}

func (s *settingsAPI) testAI(w http.ResponseWriter, r *http.Request) {
	var req api.AITestRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), tryTimeout)
	defer cancel()
	c, p, err := s.client(ctx, req.Provider)
	if err == nil {
		err = c.CheckKey(ctx)
	}
	// Listing models costs nothing, so it cannot show that an empty account has credit again.
	if err == nil && s.outOfCredit(ctx, p) {
		err = s.tryConfigured(ctx, c, p)
	}
	var ae *apiErr
	if errors.As(err, &ae) {
		settingsFail(w, err)
		return
	}
	s.heard(p.part, err)
	res := api.TestResult{OK: err == nil, Message: "The key works."}
	if err != nil {
		res.Message = aiMessage(err)
	} else {
		res.Restarted = s.restartStopped(r.Context(), p)
	}
	JSON(w, http.StatusOK, res)
}

// tryConfigured makes a real call with the first step set to use p, if any is.
func (s *settingsAPI) tryConfigured(ctx context.Context, c *ai.Client, p provider) error {
	cfg, err := s.Store.AI(ctx)
	if err != nil {
		return err
	}
	for _, st := range []struct {
		step string
		settings.AIChoice
	}{{"classify", cfg.Classify}, {"read", cfg.OCR}, {"embed", cfg.Embed}} {
		if st.Provider == string(p.id) && st.Model != "" {
			return c.Try(ctx, st.step, st.Model)
		}
	}
	return nil
}

// restartStopped starts again what stopped for p, so that putting a key or an
// account right needs no change to save.
func (s *settingsAPI) restartStopped(ctx context.Context, p provider) *api.Restarted {
	if s.Restart == nil {
		return nil
	}
	_, restarted := s.restarting(ctx, func() { s.Restart(ctx, p.id) })
	return restarted
}

// restarting runs apply and says how many documents the AI had stopped it
// started again: n of them, and the answer for the asker, which gives no number
// when some are ones they may not see. Those in the Trash wait, so are not counted.
func (s *settingsAPI) restarting(ctx context.Context, apply func()) (n int, out *api.Restarted) {
	var stopped string
	err := s.DB.R.QueryRowContext(ctx, `SELECT json_group_array(id) FROM documents WHERE ai_blocked <> 0 AND trashed_at IS NULL`).Scan(&stopped)
	apply()
	if err == nil {
		id, _ := IdentityFrom(ctx)
		vis, args := authz.Visible(id.Principal, "d", authz.Live)
		if !id.Principal.Has(authz.View) {
			vis, args = "0", nil
		}
		var seen int
		err = s.DB.R.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE `+vis+`) FROM documents d
			WHERE d.ai_blocked = 0 AND d.id IN (SELECT value FROM json_each(?))`, append(args, stopped)...).Scan(&n, &seen) //nolint:gosec // vis comes from authz.Visible and binds its values
		if err == nil {
			out = &api.Restarted{}
			if seen == n {
				out.Documents = &n
			}
		}
	}
	if err != nil {
		slog.Error("web: count the documents started again", "err", err)
	}
	return n, out
}

// outOfCredit reports whether the last heard of p, or a document waiting since
// before a restart, is that its account has no credit.
func (s *settingsAPI) outOfCredit(ctx context.Context, p provider) bool {
	if s.Health != nil && slices.ContainsFunc(s.Health.Snapshot(), func(st health.Status) bool {
		return st.Part == p.part && st.Fault == health.FaultBilling
	}) {
		return true
	}
	var waiting bool
	err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE ai_blocked <> 0 AND trashed_at IS NULL
		AND reason LIKE ? || ' is out of credit%')`, p.id.Name()).Scan(&waiting)
	return err == nil && waiting
}

// heard records what the last call to a provider said of it.
func (s *settingsAPI) heard(part string, err error) {
	if s.Health == nil {
		return
	}
	if err == nil {
		s.Health.Set(part, true, "")
		return
	}
	var ae *ai.Error
	fault, summary := "", aiMessage(err)
	if errors.As(err, &ae) {
		fault, summary = ae.Fault, ae.Summary
	}
	s.Health.SetFailed(part, fault, summary, aiMessage(err))
}

// tryTimeout bounds a try: a person is waiting for the answer.
const tryTimeout = time.Minute

func (s *settingsAPI) tryAI(w http.ResponseWriter, r *http.Request) {
	var req api.AITryRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	if req.Step != "read" && req.Step != "classify" && req.Step != "embed" {
		settingsFail(w, settingsBad("unknown step"))
		return
	}
	choice, err := checkStep(api.AIStep{Provider: req.Provider, Model: req.Model})
	if err != nil {
		settingsFail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), tryTimeout)
	defer cancel()
	c, p, err := s.client(ctx, choice.Provider)
	if err == nil {
		err = c.Try(ctx, req.Step, choice.Model)
	}
	var ae *apiErr
	if errors.As(err, &ae) {
		settingsFail(w, err)
		return
	}
	if err != nil {
		// A model refused to the key, or a busy provider, says nothing about the key.
		var failure *ai.Error
		if errors.As(err, &failure) && (failure.Fault == health.FaultBilling || failure.Fault == health.FaultKey) {
			s.heard(p.part, err)
		}
		JSON(w, http.StatusOK, api.TestResult{Message: aiMessage(err)})
		return
	}
	s.heard(p.part, nil)
	JSON(w, http.StatusOK, api.TestResult{OK: true, Message: "It works.", Restarted: s.restartStopped(r.Context(), p)})
}

func (s *settingsAPI) models(w http.ResponseWriter, r *http.Request) {
	c, _, err := s.client(r.Context(), r.URL.Query().Get("provider"))
	var ms []ai.Model
	if err == nil {
		ms, err = c.ListModels(r.Context())
	}
	var ae *ai.Error
	if errors.As(err, &ae) {
		Error(w, http.StatusBadGateway, ae.Message)
		return
	}
	if errors.Is(err, secrets.ErrNeedsReentry) {
		Error(w, http.StatusConflict, aiMessage(err))
		return
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.ModelsResponse{Provider: r.URL.Query().Get("provider"), Models: []api.Model{}}
	for _, m := range ms {
		purposes := []string{"read", "classify"}
		switch {
		case m.Embedding:
			purposes = []string{"embed"}
		case m.NoImages:
			purposes = []string{"classify"}
		}
		out.Models = append(out.Models, api.Model{ID: m.ID, Name: m.DisplayName, Purposes: purposes, Recommended: m.Recommended})
	}
	JSON(w, http.StatusOK, out)
}
