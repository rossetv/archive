package store

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/rossetv/archive/internal/alike"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

const (
	newestMax = 5
	comingMax = 50
)

// Newest returns the ready documents p may see, the latest added first, at most
// five.
func (s *Store) Newest(ctx context.Context, p authz.Principal) ([]api.DocumentRow, error) {
	if !p.Has(authz.View) {
		return nil, ErrForbidden
	}
	where, args := query.Where(p, query.Filter{Which: authz.Live, Statuses: []string{"ready"}}, "d", query.FacetNone)
	ids, err := s.queryIDs(ctx, "SELECT d.id FROM documents d WHERE "+where+" ORDER BY "+query.OrderBy("d", query.SortAdded)+
		" LIMIT ?", append(args, newestMax))
	if err != nil {
		return nil, err
	}
	return s.RowsOf(ctx, p, ids)
}

// Desk is what the Library shows first: today is the reader's day.
func (s *Store) Desk(ctx context.Context, p authz.Principal, today string) (api.DeskResponse, error) {
	out := api.DeskResponse{Coming: []api.Coming{}, Folders: []api.DeskFolder{}, People: []api.DeskPerson{}}
	if !p.Has(authz.View) {
		return out, ErrForbidden
	}
	live := query.Filter{Which: authz.Live}
	where, args := query.Where(p, live, "d", query.FacetNone)
	err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM("+query.AddedWeekSQL("d")+"), 0) FROM documents d WHERE "+
		where, args...).Scan(&out.Total, &out.AddedWeek)
	if err != nil {
		return out, err
	}
	if out.Newest, err = s.Newest(ctx, p); err != nil {
		return out, err
	}
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return out, err
	}
	if err := s.coming(ctx, p, set, today, &out); err != nil {
		return out, err
	}
	if err := s.deskFolders(ctx, p, &out); err != nil {
		return out, err
	}
	people, err := s.countFacet(ctx, p, live, set, query.FacetPerson, nil)
	if err != nil {
		return out, err
	}
	for _, v := range people {
		id, err := strconv.ParseInt(v.Value, 10, 64)
		if err != nil {
			return out, err
		}
		out.People = append(out.People, api.DeskPerson{ID: id, Name: v.Name, Count: v.Count})
	}
	return out, nil
}

// coming sets the dates from today on of every date attribute that is on and
// that p hears of.
func (s *Store) coming(ctx context.Context, p authz.Principal, set attributes.Set, today string, out *api.DeskResponse) error {
	heard := map[int64]attributes.Attribute{}
	ids := []int64{}
	for _, a := range set {
		if !a.On() || a.Kind != attributes.Date || !added(a) {
			continue
		}
		ok, err := HearsKey(ctx, s.db.R, p, a)
		if err != nil {
			return err
		}
		if ok {
			heard[a.ID], ids = a, append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	where, args := query.Where(p, query.Filter{Which: authz.Live}, "d", query.FacetNone)
	// Read from the dates, of which only those ahead are wanted.
	from := " FROM document_details x CROSS JOIN documents d ON d.id = x.document_id" +
		" WHERE x.attribute_id IN (SELECT value FROM json_each(?)) AND x.text >= ? AND " + where
	args = append([]any{string(list), today}, args...)
	if err := s.db.R.QueryRowContext(ctx, "SELECT COUNT(*)"+from, args...).Scan(&out.ComingTotal); err != nil {
		return err
	}
	var docs []int64
	err = eachRow(ctx, s.db.R, "SELECT x.document_id, x.attribute_id, x.text"+from+" ORDER BY x.text, x.document_id, x.attribute_id LIMIT ?",
		append(args, comingMax), func(scan func(...any) error) error {
			var doc, attribute int64
			var date string
			if err := scan(&doc, &attribute, &date); err != nil {
				return err
			}
			a := heard[attribute]
			docs = append(docs, doc)
			out.Coming = append(out.Coming, api.Coming{Document: api.DocumentRow{ID: doc}, Key: a.Key, Name: a.Name, Date: date})
			return nil
		})
	if err != nil {
		return err
	}
	rows, err := s.RowsOf(ctx, p, docs)
	if err != nil {
		return err
	}
	byID := map[int64]api.DocumentRow{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	out.Coming = slices.DeleteFunc(out.Coming, func(c api.Coming) bool {
		_, there := byID[c.Document.ID]
		return !there
	})
	for i, c := range out.Coming {
		out.Coming[i].Document = byID[c.Document.ID]
		out.Coming[i].Title = alike.Name(byID[c.Document.ID].Title)
	}
	return nil
}

// deskFolders sets the collections p is told of, each with its count and first
// pages.
func (s *Store) deskFolders(ctx context.Context, p authz.Principal, out *api.DeskResponse) error {
	var usual int64
	err := eachRow(ctx, s.db.R, "SELECT id, name, is_default FROM collections ORDER BY name COLLATE "+db.Natural+", id", nil,
		func(scan func(...any) error) error {
			f := api.DeskFolder{Papers: []int64{}}
			var isDefault bool
			if err := scan(&f.ID, &f.Name, &isDefault); err != nil {
				return err
			}
			if !query.SeesCollection(p, f.ID) {
				return nil
			}
			if isDefault {
				usual = f.ID
			}
			out.Folders = append(out.Folders, f)
			return nil
		})
	if err != nil {
		return err
	}
	at := map[int64]*api.DeskFolder{}
	for i := range out.Folders {
		at[out.Folders[i].ID] = &out.Folders[i]
	}
	where, args := query.Where(p, query.Filter{Which: authz.Live}, "d", query.FacetNone)
	err = eachRow(ctx, s.db.R, "SELECT d.collection_id, COUNT(*) FROM documents d WHERE "+where+" GROUP BY +d.collection_id", args,
		func(scan func(...any) error) error {
			var id int64
			var n int
			err := scan(&id, &n)
			if f := at[id]; f != nil {
				f.Count = n
			}
			return err
		})
	if err != nil {
		return err
	}
	err = eachRow(ctx, s.db.R, "SELECT x.collection_id, x.id FROM (SELECT d.collection_id, d.id, ROW_NUMBER() OVER (PARTITION BY d.collection_id ORDER BY "+
		query.OrderBy("d", query.SortNewest)+") AS n FROM documents d WHERE "+where+" AND "+hasPicture+") x WHERE x.n <= "+
		strconv.Itoa(pilePictures)+" ORDER BY x.collection_id, x.n", args, func(scan func(...any) error) error {
		var folder, id int64
		err := scan(&folder, &id)
		if f := at[folder]; f != nil {
			f.Papers = append(f.Papers, id)
		}
		return err
	})
	if err != nil {
		return err
	}
	slices.SortStableFunc(out.Folders, func(a, b api.DeskFolder) int {
		switch {
		case a.ID == usual:
			return -1
		case b.ID == usual:
			return 1
		}
		return b.Count - a.Count
	})
	return nil
}
