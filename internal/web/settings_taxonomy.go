package web

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

// taxonomyValues lists the kind's values, or fails with the reason.
func (s *settingsAPI) taxonomyValues(r *http.Request) ([]taxonomy.Value, error) {
	p, _ := PrincipalFrom(r.Context())
	return s.Taxonomy.List(r.Context(), p, r.PathValue("kind"))
}

func (s *settingsAPI) listTaxonomy(w http.ResponseWriter, r *http.Request) {
	vs, err := s.taxonomyValues(r)
	if err != nil {
		settingsFail(w, err)
		return
	}
	out := api.TaxonomyResponse{Kind: r.PathValue("kind"), Values: []api.Value{}}
	for _, v := range vs {
		out.Values = append(out.Values, api.Value{ID: v.ID, Name: v.Name, Count: v.Count})
	}
	JSON(w, http.StatusOK, out)
}

func (s *settingsAPI) impact(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !p.Has(authz.View) {
		settingsFail(w, sightRefusal(p, errPartialSight))
		return
	}
	id, err := settingsID(r, "id")
	var im taxonomy.Impact
	if err == nil {
		im, err = s.Taxonomy.Impact(r.Context(), p, r.PathValue("kind"), id)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	if im.Samples == nil {
		im.Samples = []string{}
	}
	JSON(w, http.StatusOK, api.ImpactResponse{ID: im.ID, Name: im.Name, Documents: im.Documents, InTrash: im.InTrash, Samples: im.Samples})
}

// valueName is the name the value with this id has in vs, or "".
func valueName(vs []taxonomy.Value, id int64) string {
	for _, v := range vs {
		if v.ID == id {
			return v.Name
		}
	}
	return ""
}

// valueByID finds one value of the kind in the settings list.
func (s *settingsAPI) valueByID(r *http.Request, id int64) (api.Value, error) {
	vs, err := s.taxonomyValues(r)
	if err != nil {
		return api.Value{}, err
	}
	for _, v := range vs {
		if v.ID == id {
			return api.Value{ID: v.ID, Name: v.Name, Count: v.Count}, nil
		}
	}
	return api.Value{}, store.ErrNotFound
}

func (s *settingsAPI) rename(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	id, err := settingsID(r, "id")
	var req api.RenameRequest
	if err == nil && !settingsDecode(w, r, &req) {
		return
	}
	var vs []taxonomy.Value
	if err == nil {
		vs, err = s.taxonomyValues(r)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	old := valueName(vs, id)
	for _, v := range vs {
		if v.ID != id && db.Clash(v.Name, old, name) {
			settingsFail(w, settingsConflict("that name exists; merge the two instead"))
			return
		}
	}
	newID, _, err := s.Taxonomy.Rename(r.Context(), p, r.PathValue("kind"), id, name)
	var v api.Value
	if err == nil {
		v, err = s.valueByID(r, newID)
	}
	if errors.Is(err, taxonomy.ErrNameUnusable) {
		err = settingsBad(taxonomy.NameUnusableText)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "taxonomy", "kind": r.PathValue("kind"), "action": "rename", "id": id, "from": old, "name": v.Name})
	JSON(w, http.StatusOK, v)
}

func (s *settingsAPI) merge(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !seesEverything(p) {
		settingsFail(w, sightRefusal(p, errPartialSight))
		return
	}
	id, err := settingsID(r, "id")
	var req api.MergeRequest
	if err == nil && !settingsDecode(w, r, &req) {
		return
	}
	if err == nil && (req.IntoID <= 0 || req.IntoID == id) {
		err = settingsBad("choose a different value to merge into")
	}
	var vs []taxonomy.Value
	if err == nil {
		vs, err = s.taxonomyValues(r)
	}
	if err == nil {
		err = s.Taxonomy.Merge(r.Context(), p, r.PathValue("kind"), id, req.IntoID)
	}
	var v api.Value
	if err == nil {
		v, err = s.valueByID(r, req.IntoID)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "taxonomy", "kind": r.PathValue("kind"), "action": "merge", "id": id, "name": valueName(vs, id), "into": v.Name})
	JSON(w, http.StatusOK, v)
}

func (s *settingsAPI) deleteValue(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if !seesEverything(p) {
		settingsFail(w, sightRefusal(p, errPartialSight))
		return
	}
	id, err := settingsID(r, "id")
	var vs []taxonomy.Value
	if err == nil {
		vs, err = s.taxonomyValues(r)
	}
	if err == nil {
		err = s.Taxonomy.Delete(r.Context(), p, r.PathValue("kind"), id)
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	s.audit(r, seclog.SettingChanged, map[string]any{"setting": "taxonomy", "kind": r.PathValue("kind"), "action": "delete", "id": id, "name": valueName(vs, id)})
	w.WriteHeader(http.StatusNoContent)
}

// errValuesGone refuses a change to several values when one of them is missing.
var errValuesGone = settingsConflict("some of these have gone since the page was opened, so nothing was changed. Reload the page and select again")

// severalIDs checks who asks to change several values, and returns the ids, each once.
func severalIDs(r *http.Request, ids []int64) (authz.Principal, []int64, error) {
	p, _ := PrincipalFrom(r.Context())
	if !seesEverything(p) {
		return p, nil, sightRefusal(p, errPartialSight)
	}
	if len(ids) == 0 {
		return p, nil, settingsBad("choose at least one")
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return p, slices.Compact(ids), nil
}

func (s *settingsAPI) impactAll(w http.ResponseWriter, r *http.Request) {
	var req api.ValuesRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, ids, err := severalIDs(r, req.IDs)
	var im taxonomy.Impact
	if err == nil {
		im, err = s.Taxonomy.ImpactAll(r.Context(), p, r.PathValue("kind"), ids)
	}
	if err != nil {
		severalFail(w, err)
		return
	}
	JSON(w, http.StatusOK, api.ImpactResponse{Documents: im.Documents, InTrash: im.InTrash, Samples: im.Samples})
}

func (s *settingsAPI) mergeAll(w http.ResponseWriter, r *http.Request) {
	var req api.MergeValuesRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, ids, err := severalIDs(r, req.IDs)
	if err == nil && (req.IntoID <= 0 || slices.Contains(ids, req.IntoID)) {
		err = settingsBad("choose a different value to merge into")
	}
	var names []string
	if err == nil {
		names, err = s.Taxonomy.MergeAll(r.Context(), p, r.PathValue("kind"), ids, req.IntoID)
	}
	if err != nil {
		severalFail(w, err)
		return
	}
	into, err := s.valueByID(r, req.IntoID)
	for i, name := range names {
		s.audit(r, seclog.SettingChanged, map[string]any{"setting": "taxonomy", "kind": r.PathValue("kind"), "action": "merge", "id": ids[i], "name": name, "into": into.Name})
	}
	if err != nil {
		settingsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, into)
}

func (s *settingsAPI) deleteAll(w http.ResponseWriter, r *http.Request) {
	var req api.ValuesRequest
	if !settingsDecode(w, r, &req) {
		return
	}
	p, ids, err := severalIDs(r, req.IDs)
	var names []string
	if err == nil {
		names, err = s.Taxonomy.DeleteAll(r.Context(), p, r.PathValue("kind"), ids)
	}
	if err != nil {
		severalFail(w, err)
		return
	}
	for i, name := range names {
		s.audit(r, seclog.SettingChanged, map[string]any{"setting": "taxonomy", "kind": r.PathValue("kind"), "action": "delete", "id": ids[i], "name": name})
	}
	w.WriteHeader(http.StatusNoContent)
}

func severalFail(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		err = errValuesGone
	}
	settingsFail(w, err)
}
