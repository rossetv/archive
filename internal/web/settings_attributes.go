package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

// attributeRoutes registers the attribute settings. advice is shared with the
// rule checks, so that one limit holds for every check with the AI.
func (s *settingsAPI) attributeRoutes(r *Registry, advice *ruleAdvice) {
	const ms = authz.ManageSettings
	r.Handle("GET", "/api/attributes", ms, advice.listAttributes)
	r.Handle("POST", "/api/attributes", ms, s.addAttribute)
	r.Handle("POST", "/api/attributes/check", ms, advice.checkAttribute)
	r.Handle("POST", "/api/attributes/keep", ms, advice.keepAttribute)
	r.Handle("POST", "/api/attributes/put-back", ms, s.putBackAttribute)
	r.Handle("PUT", "/api/attributes/setup", ms, s.setupAttributes)
	r.Handle("PATCH", "/api/attributes/{key}", ms, s.editAttribute)
	r.Handle("DELETE", "/api/attributes/{key}", ms, s.deleteAttribute)
	r.Handle("GET", "/api/attributes/{key}/impact", ms, s.attributeImpact)
	r.Handle("GET", "/api/attributes/{key}/merge-impact", ms, s.attributeMergeImpact)
	r.Handle("POST", "/api/attributes/{key}/merge", ms, s.mergeAttribute)
	r.Handle("GET", "/api/attributes/{key}/fill", ms, s.waitingToFill)
	r.Handle("POST", "/api/attributes/{key}/fill", ms, s.fillAttribute)
}

// apiAttribute is a as a reader who may manage settings hears of it. One made by
// the household has no line of its own, so the start of its rule stands for it.
func apiAttribute(a attributes.Attribute) api.Attribute {
	line := a.Line
	if line == "" {
		line = cleantext.Line(a.Rule, 80)
	}
	return api.Attribute{Key: a.Key, Builtin: a.Builtin, Name: a.Name, Kind: string(a.Kind), Line: line,
		Ask: a.Ask, Everywhere: a.Everywhere, Collections: append([]int64{}, a.Collections...), OnRows: a.OnRows}
}

// settingsAttribute is a as p is shown it in Settings, with no word of which
// are the collections p cannot see.
func settingsAttribute(p authz.Principal, a attrchange.Attribute) api.SettingsAttribute {
	out := api.SettingsAttribute{Attribute: apiAttribute(a.Attribute), Rule: a.Rule, On: a.Enabled, Documents: a.Documents}
	out.Collections = slices.DeleteFunc(out.Collections, func(id int64) bool { return !query.SeesCollection(p, id) })
	out.OtherCollections = len(a.Collections) - len(out.Collections)
	if a.Advice != nil {
		body := adviceBody(*a.Advice)
		out.Advice = &body
	}
	if f := a.Filling; f != nil {
		out.Filling = &api.AttributeFilling{Done: f.Done, Total: f.Total, Resting: f.Resting}
	}
	return out
}

func apiImpact(i attrchange.Impact) api.AttributeImpact {
	return api.AttributeImpact{Documents: i.Documents, InTrash: i.InTrash, Samples: append([]string{}, i.Samples...), Values: i.Values, NamesAccounts: i.NamesAccounts}
}

// impactRefusal is the answer that shows what a delete would take, with nothing done.
func impactRefusal(w http.ResponseWriter, p authz.Principal, e *attrchange.ImpactError) {
	n := e.Impact.Documents + e.Impact.InTrash
	have := plural(n, "document has", "documents have")
	why := fmt.Sprintf("%s values in %s", have, e.Name)
	switch {
	// Whoever may not see the Trash cannot be told that it holds nothing.
	case !attrchange.SeesTrash(p) && n > 0:
		why = fmt.Sprintf("%s values in %s, and there may be more in the Trash", have, e.Name)
	case !attrchange.SeesTrash(p):
		why = "Documents in the Trash may have values in " + e.Name + "; confirm to delete it"
	case n == 0:
		why = "No document has a value in " + e.Name + " yet; confirm to delete it"
	}
	JSON(w, http.StatusConflict, api.UndoRefusal{Error: why, Impact: apiImpact(e.Impact)})
}

func attributesFail(w http.ResponseWriter, r *http.Request, err error) {
	var impact *attrchange.ImpactError
	var refusal *attrchange.Refusal
	switch {
	case errors.As(err, &impact):
		p, _ := PrincipalFrom(r.Context())
		impactRefusal(w, p, impact)
	case errors.As(err, &refusal):
		Error(w, http.StatusBadRequest, refusal.Text())
	default:
		settingsFail(w, err)
	}
}

func (s *settingsAPI) auditAttribute(r *http.Request, action string, detail map[string]any) {
	detail["setting"], detail["action"] = "attribute", action
	s.audit(r, seclog.SettingChanged, detail)
}

func (s *ruleAdvice) listAttributes(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	o, err := s.Attributes.Overview(r.Context(), p)
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	out := api.AttributesResponse{Attributes: []api.SettingsAttribute{}, On: o.On, Most: o.Most, Filed: o.Filed, PutBack: []api.ReadyAttribute{}}
	for _, a := range o.Attributes {
		shown := settingsAttribute(p, a)
		if shown.Advice != nil {
			s.holdBack(shown.Advice, s.attributeJob(attributeDraft(a.Attribute)).key)
		}
		out.Attributes = append(out.Attributes, shown)
	}
	ready := attributes.Ready()
	for _, a := range o.PutBack {
		name := a.Name
		if i := slices.IndexFunc(ready, func(r attributes.Attribute) bool { return r.Builtin == a.Builtin }); i >= 0 {
			name = ready[i].Name
		}
		out.PutBack = append(out.PutBack, api.ReadyAttribute{Builtin: a.Builtin, Name: name})
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) addAttribute(w http.ResponseWriter, r *http.Request) {
	var req api.NewAttributeRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	a, err := s.Attributes.Add(r.Context(), p, attrchange.New{Name: req.Name, Kind: attributes.Kind(req.Kind), Rule: req.Rule, Fill: req.Fill})
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	s.auditAttribute(r, "add", map[string]any{"name": a.Name, "key": a.Key, "fill": req.Fill})
	JSON(w, http.StatusOK, settingsAttribute(p, a))
}

func (s *settingsAPI) editAttribute(w http.ResponseWriter, r *http.Request) {
	var req api.AttributePatchRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	// A collection p may not see goes on as one that does not exist, to be answered alike.
	if req.Collections != nil {
		for i, id := range *req.Collections {
			if !query.SeesCollection(p, id) {
				(*req.Collections)[i] = 0
			}
		}
	}
	a, err := s.Attributes.Edit(r.Context(), p, r.PathValue("key"), attrchange.Patch{Name: req.Name, Rule: req.Rule, On: req.On,
		Ask: req.Ask, Everywhere: req.Everywhere, Collections: req.Collections, OnRows: req.OnRows, RuleWas: req.RuleWas})
	// Gone meanwhile is changed meanwhile: reading the page again says so.
	if errors.Is(err, attrchange.ErrRuleChanged) || errors.Is(err, store.ErrNotFound) && req.RuleWas != nil {
		err = errStale
	}
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	s.auditAttribute(r, "edit", map[string]any{"name": a.Name, "key": a.Key})
	JSON(w, http.StatusOK, settingsAttribute(p, a))
}

func (s *settingsAPI) deleteAttribute(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	key := r.PathValue("key")
	a, err := s.Attributes.Get(r.Context(), p, key)
	if err == nil {
		err = s.Attributes.Delete(r.Context(), p, key, r.URL.Query().Get("confirm") == "1")
	}
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	s.auditAttribute(r, "delete", map[string]any{"name": a.Name, "key": key})
	w.WriteHeader(http.StatusNoContent)
}

func (s *settingsAPI) attributeImpact(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	i, err := s.Attributes.Impact(r.Context(), p, r.PathValue("key"))
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	JSON(w, http.StatusOK, apiImpact(i))
}

func (s *settingsAPI) attributeMergeImpact(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	i, err := s.Attributes.MergeImpact(r.Context(), p, r.PathValue("key"), r.URL.Query().Get("into"))
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	JSON(w, http.StatusOK, api.AttributeMergeImpact{Documents: i.Documents, Both: i.Both, NamesAccounts: i.NamesAccounts})
}

func (s *settingsAPI) mergeAttribute(w http.ResponseWriter, r *http.Request) {
	var req api.AttributeMergeRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	key := r.PathValue("key")
	from, err := s.Attributes.Get(r.Context(), p, key)
	if err == nil {
		_, err = s.Attributes.Merge(r.Context(), p, key, req.Into)
	}
	var into attrchange.Attribute
	if err == nil {
		into, err = s.Attributes.Get(r.Context(), p, req.Into)
	}
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	s.auditAttribute(r, "merge", map[string]any{"name": from.Name, "key": key, "into": into.Name})
	JSON(w, http.StatusOK, settingsAttribute(p, into))
}

func (s *settingsAPI) waitingToFill(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	n, err := s.Attributes.Waiting(r.Context(), p, r.PathValue("key"))
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	JSON(w, http.StatusOK, api.FillResponse{Documents: n})
}

func (s *settingsAPI) fillAttribute(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	key := r.PathValue("key")
	a, err := s.Attributes.Get(r.Context(), p, key)
	var n int
	if err == nil {
		n, err = s.Attributes.Fill(r.Context(), p, key)
	}
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	s.auditAttribute(r, "fill", map[string]any{"name": a.Name, "key": key, "documents": n})
	JSON(w, http.StatusOK, api.FillResponse{Documents: n})
}

func (s *settingsAPI) putBackAttribute(w http.ResponseWriter, r *http.Request) {
	var req api.PutBackRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	a, err := s.Attributes.PutBack(r.Context(), p, req.Builtin)
	if err != nil {
		attributesFail(w, r, err)
		return
	}
	s.auditAttribute(r, "put_back", map[string]any{"name": a.Name, "key": a.Key})
	JSON(w, http.StatusOK, settingsAttribute(p, a))
}

func (s *settingsAPI) setupAttributes(w http.ResponseWriter, r *http.Request) {
	var req api.AttributeSetupRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if err := s.Attributes.Setup(r.Context(), p, req.On); err != nil {
		attributesFail(w, r, err)
		return
	}
	s.auditAttribute(r, "setup", map[string]any{"on": strings.Join(req.On, ", ")})
	w.WriteHeader(http.StatusNoContent)
}

// draft reads the request of a check, refusing what could not be saved.
func (s *ruleAdvice) draft(w http.ResponseWriter, r *http.Request) (rulecheck.Draft, bool) {
	var req api.AttributeRuleRequest
	if !settingsDecode(w, r, &req) {
		return rulecheck.Draft{}, false
	}
	d := rulecheck.Draft{Key: req.Key, Name: strings.TrimSpace(req.Name), Kind: attributes.Kind(req.Kind), Rule: strings.TrimSpace(req.Rule)}
	switch d.Kind {
	case attributes.One, attributes.Several, attributes.ID, attributes.Text, attributes.Date, attributes.Amount:
	default:
		settingsFail(w, settingsBad("unknown kind"))
		return d, false
	}
	switch {
	case d.Name == "" || utf8.RuneCountInString(d.Name) > limits.AttributeNameRunes:
		settingsFail(w, settingsBad(fmt.Sprintf("Give it a name of at most %d characters.", limits.AttributeNameRunes)))
	case d.Rule == "" || utf8.RuneCountInString(d.Rule) > limits.AttributeRuleRunes:
		settingsFail(w, settingsBad(fmt.Sprintf("Write a rule of at most %d characters.", limits.AttributeRuleRunes)))
	default:
		return d, true
	}
	return d, false
}

func (s *ruleAdvice) checkAttribute(w http.ResponseWriter, r *http.Request) {
	draft, ok := s.draft(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	stored, err := rulecheck.ForAttribute(ctx, s.DB, draft)
	if err != nil {
		settingsFail(w, err)
		return
	}
	// A verdict already held needs no free slot.
	if stored.Verdict != "" && !stored.Due && !stored.Failed {
		JSON(w, http.StatusOK, adviceBody(stored))
		return
	}
	if f, ok := s.run(ctx, w, s.attributeJob(draft)); ok {
		s.answer(ctx, w, rulecheck.Attribute, f, stored)
	}
}

// attributeJob checks the rule of an attribute.
func (s *ruleAdvice) attributeJob(draft rulecheck.Draft) ruleJob {
	words := strings.Join([]string{draft.Name, string(draft.Kind), draft.Rule}, "\x00")
	return ruleJob{key: ruleKey{rulecheck.Attribute, words}, all: words,
		check: func(ctx context.Context, c *ai.Client, model string) (rulecheck.Advice, error) {
			return rulecheck.CheckAttribute(ctx, s.DB, c, model, draft)
		},
	}
}

func (s *ruleAdvice) keepAttribute(w http.ResponseWriter, r *http.Request) {
	draft, ok := s.draft(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := rulecheck.KeepAttribute(ctx, s.DB, draft); err != nil {
		settingsFail(w, err)
		return
	}
	stored, err := rulecheck.ForAttribute(ctx, s.DB, draft)
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, adviceBody(stored))
}
