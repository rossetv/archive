package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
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

// refusedKey stops a key the provider refuses from replacing a saved one. A
// provider that cannot be asked does not stop it.
func (s *settingsAPI) refusedKey(ctx context.Context, u api.SecretUpdate, p provider) error {
	if !u.Present || u.Value == nil {
		return nil
	}
	st, err := s.Secrets.Status(ctx, p.secret)
	if err != nil || !st.Set {
		return err
	}
	var ae *ai.Error
	if err := s.newClient(p, strings.TrimSpace(*u.Value)).CheckKey(ctx); errors.As(err, &ae) && ae.Kind == ai.Auth {
		return settingsBad(ae.Message + ". The saved key is unchanged.")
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
	if err := s.Store.Put(ctx, settings.KeyAI, cfg); err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "ai"})
	out, err := s.aiResponse(ctx)
	if err != nil {
		settingsFail(w, err)
		return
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
	c, p, err := s.client(r.Context(), req.Provider)
	if err == nil {
		err = c.CheckKey(r.Context())
	}
	var ae *apiErr
	if errors.As(err, &ae) {
		settingsFail(w, err)
		return
	}
	res := api.TestResult{OK: err == nil, Message: "The key works."}
	if err != nil {
		res.Message = aiMessage(err)
	}
	// Listing models proves nothing about credit, so only a real call ends that warning.
	if s.Health != nil && p.part != "" && (!res.OK || !s.outOfCredit(p.part)) {
		s.Health.Set(p.part, res.OK, res.Message)
	}
	// So that topping up an account needs no change to save.
	if res.OK && s.Restart != nil {
		s.Restart(r.Context())
	}
	JSON(w, http.StatusOK, res)
}

func (s *settingsAPI) outOfCredit(part string) bool {
	return slices.ContainsFunc(s.Health.Warnings(), func(st health.Status) bool {
		return st.Part == part && st.Fault == health.FaultBilling
	})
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
		if m.Embedding {
			purposes = []string{"embed"}
		}
		out.Models = append(out.Models, api.Model{ID: m.ID, Name: m.DisplayName, Purposes: purposes})
	}
	JSON(w, http.StatusOK, out)
}
