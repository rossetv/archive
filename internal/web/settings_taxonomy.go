package web

import (
	"errors"
	"net/http"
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
	vs, err := s.Taxonomy.List(r.Context(), p, r.PathValue("kind"))
	if !p.Has(authz.View) {
		for i := range vs {
			vs[i].Count = 0
		}
	}
	return vs, err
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
		err = settingsBad(err.Error())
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
