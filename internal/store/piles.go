package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/rossetv/archive/internal/alike"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

const (
	// pilePictures is how many first pages show of a pile or a folder.
	pilePictures = 3
	// oneOffsMax is how many papers lie spread out beside the piles.
	oneOffsMax = 8
)

// hasPicture is true of a document (alias d) whose first page can be shown.
const hasPicture = `(d.status <> 'processing' AND NOT (d.status = 'needs_look' AND d.reason IN
	('Password protected', 'Could not be read as a PDF', 'This kind of image is not supported')))`

// looseClause restricts a query to the documents that are loose under f, or
// leaves out those that are not, whichever takes the shorter list to say.
func (s *Store) looseClause(ctx context.Context, p authz.Principal, f query.Filter) ([]query.Clause, error) {
	piled, args := query.PiledIn(p, f)
	visible, visibleArgs := authz.Visible(p, "d", f.Which)
	var in, out []int64
	err := eachRow(ctx, s.db.R, "SELECT d.id, d.id IN ("+piled+") FROM documents d WHERE "+visible, append(args, visibleArgs...),
		func(scan func(...any) error) error {
			var id int64
			var inPile bool
			err := scan(&id, &inPile)
			if inPile {
				in = append(in, id)
			} else {
				out = append(out, id)
			}
			return err
		})
	if err != nil {
		return nil, err
	}
	if len(out) < len(in) {
		return idClause("IN", out)
	}
	return idClause("NOT IN", in)
}

// heap is the papers of one pile.
type heap struct {
	pile          query.Pile
	members       []int64
	matched       int
	listed        bool
	papers        []int64
	title, latest string
}

// piled is the piles over the documents p may see that match within, by the id
// of each document in one.
func piled(ctx context.Context, q db.Queryer, p authz.Principal, within query.Filter) (map[int64]*heap, error) {
	where, args := query.Where(p, within, "d", query.FacetNone)
	heaps := map[query.Pile]*heap{}
	err := eachRow(ctx, q, "SELECT d.id, d.sender_id, d.type_id, "+alike.Function+"(d.title) FROM documents d WHERE "+
		where+" AND "+query.PileMember("d"), args, func(scan func(...any) error) error {
		var id int64
		var of query.Pile
		if err := scan(&id, &of.Sender, &of.Type, &of.Stem); err != nil {
			return err
		}
		h := heaps[of]
		if h == nil {
			h = &heap{pile: of, papers: []int64{}}
			heaps[of] = h
		}
		h.members = append(h.members, id)
		return nil
	})
	out := map[int64]*heap{}
	for _, h := range heaps {
		if len(h.members) >= query.PileMin {
			for _, id := range h.members {
				out[id] = h
			}
		}
	}
	return out, err
}

func eachRow(ctx context.Context, q db.Queryer, text string, args []any, read func(scan func(...any) error) error) error {
	rows, err := q.QueryContext(ctx, text, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := read(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Piles answers the piles and one-offs among the live documents p may see that
// match f, or, with of, the pile that document is in. All of it is read at one
// moment.
func (s *Store) Piles(ctx context.Context, p authz.Principal, f query.Filter, of int64) (api.PilesResponse, error) {
	out := api.PilesResponse{Piles: []api.Pile{}, OneOffs: []api.DocumentRow{}}
	if !p.Has(authz.View) {
		return out, ErrForbidden
	}
	within := query.Filter{Which: authz.Live}
	if of > 0 {
		r, err := s.find(ctx, p, of)
		if err != nil {
			return out, err
		}
		if r.trashedAt.Valid || r.Sender == nil || r.Type == nil {
			return out, nil
		}
		within.Senders, within.Types = []int64{r.Sender.ID}, []int64{r.Type.ID}
		f = within
	}
	f.Which = authz.Live
	f.Statuses = dbStatuses(f.Statuses)
	// Which papers are loose is known below, without grouping them a second time.
	looseOnly := f.Loose
	f.Loose = false

	tx, err := s.db.R.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return out, err
	}
	in := map[int64]*heap{}
	if set.On("sender") && set.On("type") {
		if in, err = piled(ctx, tx, p, within); err != nil {
			return out, err
		}
	}

	type match struct {
		id          int64
		title, date string
		picture     bool
	}
	var found []match
	var order []*heap
	where, args := query.Where(p, f, "d", query.FacetNone, searchClause(p, f)...)
	err = eachRow(ctx, tx, "SELECT d.id, d.title, COALESCE(d.doc_date, ''), "+hasPicture+" FROM documents d WHERE "+where+
		" ORDER BY "+query.OrderBy("d", query.SortNewest), args, func(scan func(...any) error) error {
		var m match
		if err := scan(&m.id, &m.title, &m.date, &m.picture); err != nil {
			return err
		}
		if h := in[m.id]; h != nil {
			h.matched++
		}
		found = append(found, m)
		return nil
	})
	if err != nil {
		return out, err
	}
	// A pile of which one paper matches is no pile here: that paper is loose.
	var loose []int64
	for _, m := range found {
		h := in[m.id]
		if h == nil || (h.matched == 1 && of == 0) {
			loose = append(loose, m.id)
			continue
		}
		if looseOnly {
			continue
		}
		if !h.listed {
			h.listed = true
			h.title, h.latest = m.title, m.date
			order = append(order, h)
		}
		if m.picture && len(h.papers) < pilePictures {
			h.papers = append(h.papers, m.id)
		}
	}
	out.Loose = len(loose)
	if of > 0 {
		order = slices.DeleteFunc(order, func(h *heap) bool { return h != in[of] })
		loose, out.Loose = nil, 0
	}
	if err := addPiles(ctx, tx, &out, order); err != nil {
		return out, err
	}

	fan := loose[:min(len(loose), oneOffsMax)]
	if len(fan) == 0 {
		return out, nil
	}
	among, err := idClause("IN", fan)
	if err != nil {
		return out, err
	}
	where, args = query.Where(p, query.Filter{Which: authz.Live}, "d", query.FacetNone, among...)
	rows, err := scanRows(ctx, tx, p, "SELECT "+rowSelect+rowFrom+" WHERE "+where+
		" ORDER BY "+query.OrderBy("d", query.SortNewest), args, false)
	if err != nil {
		return out, err
	}
	// Given back first: what follows reads from the pool.
	if err := tx.Commit(); err != nil {
		return out, err
	}
	if err := s.dress(ctx, p, rows); err != nil {
		return out, err
	}
	if err := s.addMatches(ctx, f.Q, rows); err != nil {
		return out, err
	}
	out.OneOffs = apiRows(rows)
	return out, nil
}

// addPiles puts the heaps into out, naming their senders and types.
func addPiles(ctx context.Context, q db.Queryer, out *api.PilesResponse, heaps []*heap) error {
	names := func(table string, ids []int64) (map[int64]string, error) {
		list, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		found := map[int64]string{}
		return found, eachRow(ctx, q, "SELECT id, name FROM "+table+" WHERE id IN (SELECT value FROM json_each(?))",
			[]any{string(list)}, func(scan func(...any) error) error {
				var id int64
				var name string
				err := scan(&id, &name)
				found[id] = name
				return err
			})
	}
	var senderIDs, typeIDs []int64
	for _, h := range heaps {
		senderIDs, typeIDs = append(senderIDs, h.pile.Sender), append(typeIDs, h.pile.Type)
	}
	senders, err := names("senders", senderIDs)
	if err != nil {
		return err
	}
	types, err := names("types", typeIDs)
	if err != nil {
		return err
	}
	for _, h := range heaps {
		out.Piles = append(out.Piles, api.Pile{
			Key: h.pile.Key(), Name: alike.Name(h.title),
			Sender: api.Ref{ID: h.pile.Sender, Name: senders[h.pile.Sender]},
			Type:   api.Ref{ID: h.pile.Type, Name: types[h.pile.Type]},
			Count:  h.matched, Latest: h.latest, Papers: h.papers,
		})
	}
	return nil
}
