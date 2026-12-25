package store

// An account is a value of an attribute of the kind ID. Who it is from, which
// IDs it has and how often it occurs depend on who asks, so that neither a
// sender nor an ID of a document the reader may not see ever shows.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"math"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/idmatch"
)

// Account is an ID that comes back, as one reader may know it.
type Account struct {
	ID     int64
	Of     string   // the sender its documents share, "" when none is known
	Own    string   // the name typed over the sender's
	IDs    []string // the first stands for it
	Count  int      // live documents the reader may see
	Hidden bool     // also on a document the reader may not see
}

// Name is who the account is with, "" where only an ID can be shown.
func (a Account) Name() string { return cmp.Or(a.Own, a.Of) }

// Written is the account with one of its IDs, as "Acme Energy · 1234 5678".
func (a Account) Written(id string) string {
	switch {
	case a.Name() == "":
		return id
	case id == "":
		return a.Name()
	}
	return a.Name() + " · " + id
}

// Accounts lists the accounts of the attribute, the most used first: all of
// them for somebody who views every collection, else those on a document p can
// see, in the Trash too for who may see that.
func (s *Store) Accounts(ctx context.Context, p authz.Principal, a attributes.Attribute) ([]Account, error) {
	if !p.Has(authz.View) {
		return nil, ErrForbidden
	}
	if a.Kind != attributes.ID {
		return nil, invalid("%s has no accounts", a.Name)
	}
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	byID, err := s.accounts(ctx, p, set, a, nil)
	if err != nil {
		return nil, err
	}
	return slices.SortedFunc(maps.Values(byID), func(x, y Account) int {
		return cmp.Or(cmp.Compare(y.Count, x.Count), cmp.Compare(x.ID, y.ID))
	}), nil
}

// use is how often something occurs on the documents a reader sees: the live
// ones count, and the oldest one breaks a tie.
type use struct {
	live  int
	first int64
}

func (u use) add(live int, first int64) use {
	if u.first != 0 {
		first = min(u.first, first)
	}
	return use{u.live + live, first}
}

// before orders the most used first and what no document has last.
func (u use) before(v use) int {
	age := func(x use) int64 { return cmp.Or(x.first, math.MaxInt64) }
	return cmp.Or(cmp.Compare(v.live, u.live), cmp.Compare(age(u), age(v)))
}

type accountUses struct {
	seen, hidden bool
	count        int
	senders      map[string]use
	ids          map[string]use    // by idmatch.Norm
	printed      map[string]string // as a document has it
}

// accounts is Accounts by id, of all of them or of only those given, in three
// queries whatever their number.
func (s *Store) accounts(ctx context.Context, p authz.Principal, set attributes.Set, a attributes.Attribute, only []int64) (map[int64]Account, error) {
	limit, id := "", []any{a.ID}
	if only != nil {
		list, err := json.Marshal(only)
		if err != nil {
			return nil, err
		}
		limit, id = " IN (SELECT value FROM json_each(?))", append(id, string(list))
	}
	and := func(column string) string {
		if only == nil {
			return ""
		}
		return " AND " + column + limit
	}

	live, liveArgs := authz.Visible(p, "d", authz.Live)
	trash, trashArgs := authz.Visible(p, "d", authz.InTrash)
	reach := "(" + live + " OR " + trash + ")"
	seen, seenArgs := live, liveArgs
	if canSeeTrash(p) {
		seen, seenArgs = reach, slices.Concat(liveArgs, trashArgs)
	}
	uses := map[int64]*accountUses{}
	err := s.each(ctx, `SELECT j.value_id, j.printed, s.name, `+seen+`, `+live+`, `+reach+`, COUNT(*), MIN(d.id)
		FROM document_values j JOIN documents d ON d.id = j.document_id LEFT JOIN senders s ON s.id = d.sender_id
		WHERE j.attribute_id = ?`+and("j.value_id")+` GROUP BY 1, 2, 3, 4, 5, 6`,
		slices.Concat(seenArgs, liveArgs, liveArgs, trashArgs, id), func(scan func(...any) error) error {
			var value, first int64
			var printed string
			var sender sql.NullString
			var isSeen, isLive, inReach bool
			var n int
			if err := scan(&value, &printed, &sender, &isSeen, &isLive, &inReach, &n, &first); err != nil {
				return err
			}
			u := uses[value]
			if u == nil {
				u = &accountUses{senders: map[string]use{}, ids: map[string]use{}, printed: map[string]string{}}
				uses[value] = u
			}
			u.hidden = u.hidden || !inReach
			if !isSeen {
				return nil
			}
			u.seen = true
			if !isLive {
				n = 0
			}
			u.count += n
			if sender.Valid {
				u.senders[sender.String] = u.senders[sender.String].add(n, first)
			}
			if printed != "" {
				norm := idmatch.Norm(printed)
				u.ids[norm], u.printed[norm] = u.ids[norm].add(n, first), printed
			}
			return nil
		})
	if err != nil {
		return nil, err
	}

	everything := p.AllCollections && p.Has(authz.View)
	out := map[int64]Account{}
	names := map[int64]string{}
	err = s.each(ctx, "SELECT id, name, own_name FROM attribute_values WHERE attribute_id = ?"+and("id"), id, func(scan func(...any) error) error {
		var x Account
		var name string
		if err := scan(&x.ID, &name, &x.Own); err != nil {
			return err
		}
		u := uses[x.ID]
		if !everything && (u == nil || !u.seen) {
			return nil
		}
		if u != nil {
			x.Count, x.Hidden = u.count, u.hidden
			if set.On("sender") && len(u.senders) > 0 {
				x.Of = slices.MinFunc(slices.Sorted(maps.Keys(u.senders)), func(i, j string) int { return u.senders[i].before(u.senders[j]) })
			}
		}
		out[x.ID], names[x.ID] = x, idmatch.Norm(name)
		return nil
	})
	if err != nil {
		return nil, err
	}

	shown := map[int64]map[string]string{}
	err = s.each(ctx, "SELECT value_id, norm, shown FROM attribute_ids WHERE attribute_id = ?"+and("value_id"), id, func(scan func(...any) error) error {
		var value int64
		var norm, as string
		if err := scan(&value, &norm, &as); err != nil {
			return err
		}
		if shown[value] == nil {
			shown[value] = map[string]string{}
		}
		shown[value][norm] = as
		return nil
	})
	if err != nil {
		return nil, err
	}
	for value, x := range out {
		u := uses[value]
		if u == nil {
			u = &accountUses{}
		}
		// Somebody who does not view everything is told only of the IDs their
		// documents have.
		norms := maps.Clone(u.printed)
		if everything {
			if norms == nil {
				norms = map[string]string{}
			}
			maps.Copy(norms, shown[value])
		}
		order := slices.SortedFunc(maps.Keys(norms), func(i, j string) int {
			return cmp.Or(u.ids[i].before(u.ids[j]), cmp.Compare(b2i(j == names[value]), b2i(i == names[value])), cmp.Compare(i, j))
		})
		for _, norm := range order {
			x.IDs = append(x.IDs, cmp.Or(shown[value][norm], u.printed[norm]))
		}
		out[value] = x
	}
	return out, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// each runs a query and hands every row to read.
func (s *Store) each(ctx context.Context, q string, args []any, read func(scan func(...any) error) error) error {
	rows, err := s.db.R.QueryContext(ctx, q, args...)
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

// Place is one page that prints an ID of a document, in the words it has there.
type Place struct {
	Key     string
	Page    int
	Printed string
}

// Places says for each ID on the document that is on where the text first
// prints it. One that no page prints has no place.
func (s *Store) Places(ctx context.Context, p authz.Principal, id int64) ([]Place, error) {
	if _, err := s.find(ctx, p, id); err != nil {
		return nil, err
	}
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	given := map[int64]string{}
	err = s.each(ctx, "SELECT attribute_id, printed FROM document_values WHERE document_id = ? AND printed <> ''", []any{id},
		func(scan func(...any) error) error {
			var attribute int64
			var printed string
			err := scan(&attribute, &printed)
			given[attribute] = printed
			return err
		})
	if err != nil {
		return nil, err
	}
	var wanted []attributes.Attribute
	for _, a := range set {
		if a.On() && a.Kind == attributes.ID && given[a.ID] != "" {
			wanted = append(wanted, a)
		}
	}
	out := []Place{}
	if len(wanted) == 0 {
		return out, nil
	}
	var pages []api.TextResponse
	err = s.each(ctx, "SELECT page, text FROM pages WHERE document_id = ? ORDER BY page", []any{id}, func(scan func(...any) error) error {
		var t api.TextResponse
		err := scan(&t.Page, &t.Text)
		pages = append(pages, t)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, a := range wanted {
		for _, page := range pages {
			printed := given[a.ID]
			if !idmatch.Printed(page.Text, printed) {
				continue
			}
			// Find knows the page's spelling, though only of a long ID.
			if found := idmatch.Find(page.Text, []string{printed}); len(found) > 0 {
				printed = found[0]
			}
			out = append(out, Place{Key: a.Key, Page: page.Page, Printed: printed})
			break
		}
	}
	return out, nil
}
