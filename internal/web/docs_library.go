package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

const (
	// valuesLimit caps the values a picker is offered.
	docsValuesLimit = 100
)

func (d *Docs) library(r *Registry) {
	r.Handle("GET", "/api/documents", authz.View, d.list)
	r.Handle("GET", "/api/documents/ids", authz.View, d.ids)
	r.Handle("GET", "/api/facets", authz.View, d.facets)
	r.Handle("GET", "/api/arrivals", authz.View, d.arrivals)
	r.Handle("GET", "/api/desk", authz.View, d.desk)
	r.Handle("GET", "/api/piles", authz.View, d.piles)
	r.Handle("GET", "/api/search/read", authz.View, d.searchRead)
	r.Handle("POST", "/api/search/close", authz.View, d.searchCloseTo)
}

// filter reads the query of a list, leaving out the filters of attributes that
// are off, deleted or not heard of. It answers itself when it cannot.
func (d *Docs) filter(w http.ResponseWriter, r *http.Request) (query.Filter, bool) {
	set, err := attributes.Load(r.Context(), d.DB.R)
	if err != nil {
		docsFail(w, err)
		return query.Filter{}, false
	}
	v := r.URL.Query()
	for i, a := range set {
		if asked := v.Has(a.Key) || v.Has(a.Key+".from") || v.Has(a.Key+".to"); !asked || !a.On() {
			continue
		}
		// Read as one that is off, which ParseWith passes over.
		if set[i].Enabled, err = store.HearsKey(r.Context(), d.DB.R, docsPrincipal(r), a); err != nil {
			docsFail(w, err)
			return query.Filter{}, false
		}
	}
	f, err := query.ParseWith(v, set)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return f, false
	}
	return f, true
}

func (d *Docs) list(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	f, ok := d.filter(w, r)
	if !ok {
		return
	}
	srt, err := query.ParseSort(v.Get("sort"), f.Q != "")
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := 0
	if s := v.Get("limit"); s != "" {
		if limit, err = strconv.Atoi(s); err != nil || limit < 1 {
			Error(w, http.StatusBadRequest, "bad limit")
			return
		}
	}
	f.Which = authz.Live
	out, err := d.Store.List(r.Context(), docsPrincipal(r), f, srt, v.Get("cursor"), limit)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) ids(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	f, ok := d.filter(w, r)
	if !ok {
		return
	}
	srt, err := query.ParseSort(v.Get("sort"), f.Q != "")
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := d.Store.MatchingIDs(r.Context(), docsPrincipal(r), f, srt)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) facets(w http.ResponseWriter, r *http.Request) {
	f, ok := d.filter(w, r)
	if !ok {
		return
	}
	f.Which = authz.Live
	out, err := d.Store.Facets(r.Context(), docsPrincipal(r), f)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) desk(w http.ResponseWriter, r *http.Request) {
	// The reader's day: the server's clock may be in another zone.
	today := r.URL.Query().Get("today")
	if _, err := time.Parse(time.DateOnly, today); err != nil {
		Error(w, http.StatusBadRequest, "bad today")
		return
	}
	out, err := d.Store.Desk(r.Context(), docsPrincipal(r), today)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) piles(w http.ResponseWriter, r *http.Request) {
	f, ok := d.filter(w, r)
	if !ok {
		return
	}
	var of int64
	if s := r.URL.Query().Get("of"); s != "" {
		var err error
		if of, err = strconv.ParseInt(s, 10, 64); err != nil || of <= 0 {
			Error(w, http.StatusBadRequest, "bad of")
			return
		}
	}
	out, err := d.Store.Piles(r.Context(), docsPrincipal(r), f, of)
	if err != nil {
		docsFail(w, err)
		return
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) arrivals(w http.ResponseWriter, r *http.Request) {
	p := docsPrincipal(r)
	out, err := d.Store.Arrivals(r.Context(), p)
	if err == nil {
		out.ProcessingTotal, _, err = d.Store.ArrivalCounts(r.Context(), p)
	}
	if err == nil {
		out.Newest, err = d.Store.Newest(r.Context(), p)
	}
	if err == nil {
		var waiting store.Waiting
		waiting, err = d.Store.Waiting(r.Context(), p)
		out.NeedsLookTotal, out.NeedsLookCauses = waiting.Total, waiting.Causes
	}
	held := 0
	if err == nil {
		held, err = heldCount(r.Context(), d.DB, p)
	}
	var needs []api.RuleNeed
	if err == nil {
		needs, err = rulesNeeding(r.Context(), d.DB, p)
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	out.ActivityCount = held + len(needs)
	if p.Has(authz.Edit) {
		out.ActivityCount += out.NeedsLookTotal
	}
	JSON(w, http.StatusOK, out)
}

func (d *Docs) values(r *Registry) {
	r.Handle("GET", "/api/values/{kind}", authz.View, d.valuesOf)
}

func (d *Docs) valuesOf(w http.ResponseWriter, r *http.Request) {
	kind, q, p := r.PathValue("kind"), strings.TrimSpace(r.URL.Query().Get("q")), docsPrincipal(r)
	out := api.ValuesResponse{Kind: kind, Values: []api.Value{}}
	if kind == "collection" {
		fc, err := d.Store.Facets(r.Context(), p, query.Filter{Which: authz.Live})
		if err != nil {
			docsFail(w, err)
			return
		}
		for _, c := range fc.Collection {
			id, _ := strconv.ParseInt(c.Value, 10, 64)
			if strings.Contains(db.Fold(db.Straight(c.Name)), db.Fold(db.Straight(q))) {
				out.Values = append(out.Values, api.Value{ID: id, Name: c.Name, Count: c.Count})
			}
		}
		JSON(w, http.StatusOK, out)
		return
	}
	set, err := attributes.Load(r.Context(), d.DB.R)
	if err != nil {
		docsFail(w, err)
		return
	}
	a, ok := set.ByKey(kind)
	if ok && a.On() {
		if ok, err = store.HearsKey(r.Context(), d.DB.R, p, a); err != nil {
			docsFail(w, err)
			return
		}
	}
	if !ok || !a.On() {
		Error(w, http.StatusNotFound, "not found")
		return
	}
	// One sender's accounts are picked before the list is cut, or those of a later sender would never come.
	of, limit := r.URL.Query().Get("of"), docsValuesLimit
	if of != "" {
		limit = 0
	}
	vals, err := d.Taxonomy.Values(r.Context(), p, kind, q, limit)
	if errors.Is(err, taxonomy.ErrBadKind) {
		Error(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		docsFail(w, err)
		return
	}
	for _, v := range vals {
		if (of == "" || v.Of == of) && len(out.Values) < docsValuesLimit {
			out.Values = append(out.Values, apiValue(v))
		}
	}
	JSON(w, http.StatusOK, out)
}
