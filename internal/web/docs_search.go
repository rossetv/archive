package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/understand"
)

const (
	searchPeek  = 3  // documents shown with what was understood
	searchClose = 10 // documents close in meaning
	// What may be sent to be heard by meaning: fewer letters say too little,
	// and figures and signs do not count, so a number or a date never goes.
	searchAskLetters = 3
	searchAskLongest = 200
)

// DocsMeaning hears text for search by meaning.
type DocsMeaning interface {
	// Model is the model search by meaning uses; ok is false while it is not set up.
	Model(ctx context.Context) (model string, ok bool, err error)
	// Vector is text as model hears it, asked for by user.
	Vector(ctx context.Context, user int64, model, text string) ([]float32, error)
}

// meaningModel is the model to search by meaning with; ok is false where there
// is none, or none whose closeness has been measured.
func (d *Docs) meaningModel(ctx context.Context) (string, bool, error) {
	if d.Meaning == nil {
		return "", false, nil
	}
	model, ok, err := d.Meaning.Model(ctx)
	if err != nil || !ok {
		return "", false, err
	}
	_, ok = search.Floor(model)
	return model, ok, nil
}

func (d *Docs) searchRead(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), docsPrincipal(r)
	hand, ok := d.filter(w, r)
	if !ok {
		return
	}
	typed := hand.Q
	hand.Q, hand.Which = "", authz.Live
	order := query.Sort(r.URL.Query().Get("sort"))
	if _, err := query.ParseSort(string(order), true); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	_, meaning, err := d.meaningModel(ctx)
	if err != nil {
		docsFail(w, err)
		return
	}
	got, err := understand.Read(ctx, searchArchive{d, p, hand, map[string]api.IDsResponse{}}, typed, time.Now(), meaning)
	if err != nil {
		docsFail(w, err)
		return
	}
	for i := range got.Choices {
		if got.Choices[i].Filters == nil {
			got.Choices[i].Filters = []understand.Name{}
		}
	}
	out := api.SearchReadResponse{Reading: got, Documents: []api.DocumentRow{}, Meaning: meaning}
	if len(got.Choices) > 0 && got.Choices[0].Kind != understand.Meaning {
		first := got.Choices[0]
		// Best match needs words: a reading of filters alone is in the usual order.
		if order == query.SortBest && first.Words == "" {
			order = ""
		}
		list, err := d.Store.List(ctx, p, searchFilter(hand, first.Words, first.Filters), order, "", searchPeek)
		if err != nil {
			docsFail(w, err)
			return
		}
		out.Documents = list.Documents
	}
	JSON(w, http.StatusOK, out)
}

// searchFilter is the filters set by hand with words looked for and the filters
// of a reading, which names no kind set by hand to anything else.
func searchFilter(hand query.Filter, words string, filters []understand.Name) query.Filter {
	f := hand
	f.Q = words
	for _, n := range filters {
		id, _ := strconv.ParseInt(n.Value, 10, 64)
		switch n.Key {
		case "sender":
			f.Senders = []int64{id}
		case "type":
			f.Types = []int64{id}
		case "person":
			f.People = []int64{id}
		case "collection":
			f.Collections = []int64{id}
		case "year":
			year, _ := strconv.Atoi(n.Value)
			f.Years = []int{year}
		}
	}
	return f
}

// searchArchive is what understand reads, of the documents p may see.
type searchArchive struct {
	d    *Docs
	p    authz.Principal
	hand query.Filter
	// The same words are often looked for twice in one reading.
	found map[string]api.IDsResponse
}

func (a searchArchive) ByHand(key string) []string {
	var ids []int64
	switch key {
	case "sender":
		ids = a.hand.Senders
	case "type":
		ids = a.hand.Types
	case "person":
		ids = a.hand.People
	case "collection":
		ids = a.hand.Collections
	case "year":
		for _, y := range a.hand.Years {
			ids = append(ids, int64(y))
		}
		// "No date" is a choice among the years.
		if a.hand.NoDate {
			ids = append(ids, 0)
		}
	}
	var out []string
	for _, id := range ids {
		out = append(out, strconv.FormatInt(id, 10))
	}
	return out
}

func (a searchArchive) Names(ctx context.Context) ([]understand.Name, error) {
	set, err := attributes.Load(ctx, a.d.DB.R)
	if err != nil {
		return nil, err
	}
	var out []understand.Name
	for _, kind := range []string{"sender", "type", "person"} {
		attr, ok := set.ByKey(kind)
		if !ok || !attr.On() {
			continue
		}
		if ok, err = store.HearsKey(ctx, a.d.DB.R, a.p, attr); err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		values, err := a.d.Taxonomy.Values(ctx, a.p, kind, "", 0)
		if err != nil {
			return nil, err
		}
		for _, v := range values {
			out = append(out, understand.Name{Key: kind, Value: strconv.FormatInt(v.ID, 10), Name: v.Name})
		}
	}
	rows, err := a.d.DB.R.QueryContext(ctx, `SELECT id, name FROM collections ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if query.SeesCollection(a.p, id) {
			out = append(out, understand.Name{Key: "collection", Value: strconv.FormatInt(id, 10), Name: name})
		}
	}
	return out, rows.Err()
}

func (a searchArchive) Find(ctx context.Context, words string, filters []understand.Name) ([]int64, int, error) {
	key := fmt.Sprintf("%q %v", words, filters)
	out, ok := a.found[key]
	if !ok {
		var err error
		// A plain sort: ranking by best match would cost much for nothing here.
		if out, err = a.d.Store.MatchingIDs(ctx, a.p, searchFilter(a.hand, words, filters), query.SortNewest); err != nil {
			return nil, 0, err
		}
		a.found[key] = out
	}
	return out.IDs, out.Total, nil
}

func (a searchArchive) Nearest(ctx context.Context, word string) (string, bool, error) {
	return search.NearestWord(ctx, a.d.DB.R, a.p, word)
}

func (a searchArchive) Says(ctx context.Context, word string) (bool, error) {
	return search.HoldsWord(ctx, a.d.DB.R, a.p, word)
}

func (a searchArchive) Types(ctx context.Context, words string, filters []understand.Name) ([]understand.Name, error) {
	// Beside a type set by hand no other can be offered.
	if len(a.hand.Types) > 0 {
		return nil, nil
	}
	types, err := a.d.Store.Types(ctx, a.p, searchFilter(a.hand, words, filters))
	if err != nil {
		return nil, err
	}
	var out []understand.Name
	for _, t := range types {
		out = append(out, understand.Name{Key: "type", Value: t.Value, Name: t.Name})
	}
	return out, nil
}

func (d *Docs) searchCloseTo(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), docsPrincipal(r)
	f, ok := d.filter(w, r)
	if !ok {
		return
	}
	f.Which = authz.Live
	var req api.SearchCloseRequest
	if !docsDecode(w, r, &req) {
		return
	}
	out := api.SearchCloseResponse{State: "ok", Documents: []api.DocumentRow{}}
	model, ok, err := d.meaningModel(ctx)
	if err != nil {
		docsFail(w, err)
		return
	}
	if !ok {
		out.State = "off"
		JSON(w, http.StatusOK, out)
		return
	}
	var near []search.Near
	if text := strings.TrimSpace(req.Text); askable(text) {
		vec, err := d.Meaning.Vector(ctx, p.UserID, model, text)
		if err != nil {
			// Not logged: a provider's refusal may repeat what was typed.
			out.State = "silent"
			JSON(w, http.StatusOK, out)
			return
		}
		if near, err = search.Close(ctx, d.DB.R, p, f, model, vec, searchClose); err != nil {
			docsFail(w, err)
			return
		}
	}
	ids := make([]int64, len(near))
	for i, n := range near {
		ids[i] = n.DocID
	}
	rows, err := d.Store.RowsOf(ctx, p, ids)
	if err != nil {
		docsFail(w, err)
		return
	}
	for i := range rows {
		n := near[slices.Index(ids, rows[i].ID)]
		if n.Quote != "" {
			rows[i].Match = &api.Match{Text: n.Quote, Ranges: [][2]int{}, Page: n.Page, Quote: true}
			continue
		}
		line, ok, err := search.HelpfulLine(ctx, d.DB.R, rows[i].ID)
		if err != nil {
			docsFail(w, err)
			return
		}
		if ok {
			rows[i].Match = &api.Match{Text: line.Text, Ranges: line.Ranges, Page: line.Page}
		}
	}
	out.Documents = append(out.Documents, rows...)
	if f.Q == "" {
		facets, err := d.Store.FacetsAmong(ctx, p, f, ids)
		if err != nil {
			docsFail(w, err)
			return
		}
		out.Facets = &facets
	}
	JSON(w, http.StatusOK, out)
}

// askable reports whether text may be sent to be heard by meaning.
func askable(text string) bool {
	letters := 0
	for _, c := range text {
		if unicode.IsLetter(c) {
			letters++
		}
	}
	return letters >= searchAskLetters && utf8.RuneCountInString(text) <= searchAskLongest
}
