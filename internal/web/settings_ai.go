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
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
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
	names, err := s.Store.AIModelNames(ctx)
	if err != nil {
		return api.AISettingsResponse{}, err
	}
	step := func(c settings.AIChoice) api.AIStep {
		return api.AIStep{Provider: c.Provider, Model: c.Model, Name: names[c.Provider+"/"+c.Model]}
	}
	out := api.AISettingsResponse{
		Read:     step(cfg.OCR),
		Classify: step(cfg.Classify),
		Embed:    step(cfg.Embed),
		Reindex:  api.Reindex{Percent: 100},
		Version:  versionOf(cfg),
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
	return keyRefusal(s.newClient(p, strings.TrimSpace(*u.Value)).CheckKey(ctx), p)
}

// keyRefusal is why a key that CheckKey answered with err may not be saved, or
// nil when it may.
func keyRefusal(err error, p provider) error {
	var ae *ai.Error
	if errors.As(err, &ae) && ae.Kind == ai.Auth {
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
	req.Read.Name, req.Classify.Name, req.Embed.Name = "", "", ""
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
	// Refused before a key is touched; judged again where it is saved.
	if !keysOnly && req.Version != "" && req.Version != versionOf(cfg) {
		settingsFail(w, errStale)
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
	// Saved even when unchanged: only a save tells of a new key.
	n, restarted := s.restarting(ctx, func() {
		err = s.Store.Change(ctx, func() (map[string]any, error) {
			now, err := s.Store.AI(ctx)
			if err != nil {
				return nil, err
			}
			if !keysOnly {
				if req.Version != "" && req.Version != versionOf(now) {
					return nil, errStale
				}
				now.OCR, now.Classify, now.Embed = read, cls, emb
			}
			return map[string]any{settings.KeyAI: now}, nil
		})
	})
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "ai"})
	// Another model may answer what the last one could not.
	if !keysOnly && cls != cfg.Classify {
		if err := rulecheck.Forgive(context.WithoutCancel(ctx), s.DB); err != nil {
			slog.Error("web: forget the failed rule checks", "err", err)
		}
	}
	s.rules.look()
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
		return ae.ToAsker()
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
	if req.Key.Present {
		s.testTypedKey(ctx, w, req)
		return
	}
	c, p, err := s.client(ctx, req.Provider)
	var refusal error
	if err == nil {
		refusal, err = s.tryKey(ctx, c, p)
	}
	var ae *apiErr
	if errors.As(err, &ae) {
		settingsFail(w, err)
		return
	}
	if err == nil {
		s.proved(p.part)
	}
	// The one call proves one model, so a refusal of another of them stands.
	if err != nil || !s.modelFault(p.part) || s.modelsSet(ctx, p) < 2 {
		s.heard(r.Context(), p, err)
	}
	res := api.TestResult{OK: err == nil, Message: "The key works.", Refused: refusal != nil}
	if err != nil {
		res.Message = aiMessage(err)
	} else {
		res.Restarted = s.restartStopped(r.Context(), p)
		s.rules.look()
	}
	JSON(w, http.StatusOK, res)
}

// testTypedKey tries a key that is not saved. It changes nothing: what is heard
// of the provider with it says nothing of the saved key.
func (s *settingsAPI) testTypedKey(ctx context.Context, w http.ResponseWriter, req api.AITestRequest) {
	p, ok := providers[req.Provider]
	if !ok {
		settingsFail(w, settingsBad("unknown provider"))
		return
	}
	var key string
	if req.Key.Value != nil {
		key = strings.TrimSpace(*req.Key.Value)
	}
	if key == "" {
		settingsFail(w, settingsBad("the key is empty"))
		return
	}
	refusal, err := s.tryKey(ctx, s.newClient(p, key), p)
	res := api.TestResult{OK: err == nil, Message: "The key works."}
	switch {
	case refusal != nil:
		res.Message, res.Refused = refusal.Error(), true
	case err != nil:
		res.Message = aiMessage(err)
	}
	JSON(w, http.StatusOK, res)
}

// tryKey makes the calls that test a key. refusal says why saving it would be refused.
func (s *settingsAPI) tryKey(ctx context.Context, c *ai.Client, p provider) (refusal, err error) {
	if err = c.CheckKey(ctx); err != nil {
		return keyRefusal(err, p), err
	}
	// Listing models costs nothing, so it cannot show that an account has credit.
	return nil, s.tryConfigured(ctx, c, p)
}

// tryConfigured makes one real call with the cheapest step set to use p, if any is.
func (s *settingsAPI) tryConfigured(ctx context.Context, c *ai.Client, p provider) error {
	cfg, err := s.Store.AI(ctx)
	if err != nil {
		return err
	}
	for _, st := range []struct {
		step string
		settings.AIChoice
	}{{"embed", cfg.Embed}, {"classify", cfg.Classify}, {"read", cfg.OCR}} {
		if st.Provider == string(p.id) && st.Model != "" {
			return c.Try(ctx, st.step, st.Model)
		}
	}
	return nil
}

// modelsSet counts the different models the steps set to use p name.
func (s *settingsAPI) modelsSet(ctx context.Context, p provider) int {
	cfg, err := s.Store.AI(ctx)
	if err != nil {
		return 0
	}
	var seen []string
	for _, c := range []settings.AIChoice{cfg.OCR, cfg.Classify, cfg.Embed} {
		if c.Provider == string(p.id) && !slices.Contains(seen, c.Model) {
			seen = append(seen, c.Model)
		}
	}
	return len(seen)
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

// proved ends a run of refused documents: a call someone asked for has worked.
func (s *settingsAPI) proved(part string) {
	if s.Health != nil {
		s.Health.Proved(part)
	}
}

// heard records what the last call to a provider said of it.
func (s *settingsAPI) heard(ctx context.Context, p provider, err error) {
	if err == nil {
		if merr := secrets.MarkUsed(ctx, s.DB, p.secret); merr != nil {
			slog.Error("web: record that a key works", "err", merr)
		}
	}
	if s.Health == nil {
		return
	}
	if err == nil {
		s.Health.Set(p.part, true, "")
		return
	}
	var ae *ai.Error
	fault, summary, detail := "", aiMessage(err), aiMessage(err)
	if errors.As(err, &ae) {
		fault, summary, detail = ae.Fault, ae.Summary, ae.Message
		// Archive tries again by itself only what is waiting to be done.
		if ae.Kind == ai.Temporary && !s.waiting(ctx) {
			summary, detail = ae.ToAsker(), ae.ToAsker()
		}
	}
	s.Health.SetFailed(p.part, fault, summary, detail)
}

// waiting reports whether a document waits for a provider to answer.
func (s *settingsAPI) waiting(ctx context.Context) bool {
	var yes bool
	err := s.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE ai_blocked <> 0 AND trashed_at IS NULL AND reason = ?)`,
		store.ReasonProviderDown).Scan(&yes)
	return err == nil && yes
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
			s.heard(ctx, p, err)
		}
		JSON(w, http.StatusOK, api.TestResult{Message: aiMessage(err)})
		return
	}
	res := api.TestResult{OK: true, Message: "It works."}
	// Another model working says nothing of the one that is saved.
	s.proved(p.part)
	saved := s.saved(ctx, req.Step, choice)
	if saved || !s.modelFault(p.part) {
		s.heard(ctx, p, nil)
	}
	if saved {
		res.Restarted = s.restartStopped(r.Context(), p)
		s.rules.look()
	}
	JSON(w, http.StatusOK, res)
}

// saved reports whether choice is the one step is set to.
func (s *settingsAPI) saved(ctx context.Context, step string, choice settings.AIChoice) bool {
	cfg, err := s.Store.AI(ctx)
	return err == nil && choice == map[string]settings.AIChoice{"read": cfg.OCR, "classify": cfg.Classify, "embed": cfg.Embed}[step]
}

func (s *settingsAPI) modelFault(part string) bool {
	return s.Health != nil && slices.ContainsFunc(s.Health.Snapshot(), func(st health.Status) bool {
		return st.Part == part && st.Fault == health.FaultModel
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
		Error(w, http.StatusBadGateway, ae.ToAsker())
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
	names := settings.AIModelNames{}
	for _, m := range ms {
		purposes := []string{"read", "classify"}
		switch {
		case m.Embedding:
			purposes = []string{"embed"}
		case m.NoImages:
			purposes = []string{"classify"}
		}
		out.Models = append(out.Models, api.Model{ID: m.ID, Name: m.DisplayName, Purposes: purposes, Recommended: m.Recommended})
		names[out.Provider+"/"+m.ID] = m.DisplayName
	}
	// The list is answered all the same: only a later opening goes without the names.
	if err := s.Store.KeepAIModelNames(r.Context(), names); err != nil {
		slog.Error("web: keep the models' names", "err", err)
	}
	JSON(w, http.StatusOK, out)
}
