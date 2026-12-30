package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/query"
)

// letterLines is the most lines a letter carries.
const letterLines = 3

// newestFirst orders documents by arrival, as the documents_added index does.
const newestFirst = " ORDER BY COALESCE(d.created_at, 0) DESC, d.id DESC LIMIT 1"

// LastLetter returns the newest live, read, emailed document p may see, and
// whether a newer one p may see is still being processed. Without View both are
// empty.
func (s *Store) LastLetter(ctx context.Context, p authz.Principal) (api.LetterResponse, error) {
	var out api.LetterResponse
	if !p.Has(authz.View) {
		return out, nil
	}
	vis, visArgs := authz.Visible(p, "d", authz.Live)
	var (
		l                  api.Letter
		created            int64
		sender             sql.NullInt64
		senderName         sql.NullString
		owner, email, note string
	)
	err := s.db.R.QueryRowContext(ctx, `SELECT d.id, d.title, COALESCE(d.created_at, 0), d.collection_id, c.name,
		d.sender_id, s.name, o.id, o.name, o.email, d.note`+rowFrom+`
		WHERE d.source = 'email' AND d.status <> 'processing' AND d.held = 0 AND `+vis+newestFirst, visArgs...).Scan(
		&l.ID, &l.Title, &created, &l.Collection.ID, &l.Collection.Name, &sender, &senderName, &l.By.ID, &owner, &email, &note)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return api.LetterResponse{}, err
	}

	newer, args := "", visArgs
	if found {
		newer = " AND (COALESCE(d.created_at, 0), d.id) > (?, ?)"
		args = append(slices.Clone(visArgs), created, l.ID)
	}
	if err := s.db.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM documents d
		WHERE d.source = 'email' AND (d.status = 'processing' OR d.held = 1) AND `+vis+newer+`)`, args...).Scan(&out.Reading); err != nil {
		return api.LetterResponse{}, err
	}
	if !found {
		return out, nil
	}

	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return api.LetterResponse{}, err
	}
	l.When = stamp(created)
	if l.By.Name = owner; owner == "" {
		l.By.Name = email
	}
	if !query.SeesCollection(p, l.Collection.ID) {
		l.Collection = api.Ref{Name: otherCollection}
	}
	if set.On("sender") {
		l.Sender = ref(sender, senderName)
	}
	if l.Lines, err = s.lines(ctx, p, set, l.ID, note); err != nil {
		return api.LetterResponse{}, err
	}
	out.Letter = &l
	return out, nil
}

func (s *Store) lines(ctx context.Context, p authz.Principal, set attributes.Set, doc int64, note string) ([]api.AttributeValue, error) {
	var want []attributes.Attribute
	for _, key := range []string{"account", "amount", "due"} {
		if a, ok := set.ByKey(key); ok && a.On() {
			want = append(want, a)
		}
	}
	values, err := s.values(ctx, p, set, want, []int64{doc})
	if err != nil {
		return nil, err
	}
	out := []api.AttributeValue{}
	for _, a := range want {
		if v, ok := values[doc][a.ID]; ok {
			out = append(out, v)
		}
	}
	if a, ok := set.ByKey("note"); ok && a.On() && note != "" && len(out) < letterLines {
		out = append(out, api.AttributeValue{Key: a.Key, Kind: string(a.Kind), Text: note})
	}
	return out, nil
}

// Examples returns, for each attribute that is on, the value of the newest
// live, read document p may see that has one. Without View there are none.
func (s *Store) Examples(ctx context.Context, p authz.Principal) (api.ExamplesResponse, error) {
	out := api.ExamplesResponse{Examples: map[string]api.AttributeValue{}}
	if !p.Has(authz.View) {
		return out, nil
	}
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return api.ExamplesResponse{}, err
	}
	found := map[int64]int64{} // document by attribute
	var want []attributes.Attribute
	var docs []int64
	for _, a := range set {
		if !a.On() {
			continue
		}
		doc, err := s.newestWith(ctx, p, a)
		if err != nil {
			return api.ExamplesResponse{}, err
		}
		if doc == 0 {
			continue
		}
		found[a.ID] = doc
		// The five that documents always had are read from the document itself.
		if added(a) {
			want, docs = append(want, a), append(docs, doc)
		}
	}
	values, err := s.values(ctx, p, set, want, docs)
	if err != nil {
		return api.ExamplesResponse{}, err
	}
	for _, a := range set {
		doc, ok := found[a.ID]
		if !ok {
			continue
		}
		v := values[doc][a.ID]
		if !added(a) {
			if v, err = s.ownValue(ctx, a, doc); err != nil {
				return api.ExamplesResponse{}, err
			}
		}
		out.Examples[a.Key] = v
	}
	return out, nil
}

// newestWith is the newest live, read document p may see that holds a value for
// a, or 0.
func (s *Store) newestWith(ctx context.Context, p authz.Principal, a attributes.Attribute) (int64, error) {
	var has string
	var args []any
	switch a.Builtin {
	case "sender":
		has = "d.sender_id IS NOT NULL"
	case "type":
		has = "d.type_id IS NOT NULL"
	case "note":
		has = "d.note <> ''"
	case "person", "tag":
		has = "EXISTS (SELECT 1 FROM " + a.Source().Links + " j WHERE j.document_id = d.id)"
	default:
		table := "document_details"
		if a.Source().Links != "" {
			table = "document_values"
		}
		has = "EXISTS (SELECT 1 FROM " + table + " j WHERE j.document_id = d.id AND j.attribute_id = ?)"
		args = append(args, a.ID)
	}
	vis, visArgs := authz.Visible(p, "d", authz.Live)
	var doc int64
	err := s.db.R.QueryRowContext(ctx, "SELECT d.id FROM documents d WHERE d.status <> 'processing' AND d.held = 0 AND "+has+" AND "+vis+newestFirst,
		append(args, visArgs...)...).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return doc, err
}

// ownValue reads one of the five from the document.
func (s *Store) ownValue(ctx context.Context, a attributes.Attribute, doc int64) (api.AttributeValue, error) {
	v := api.AttributeValue{Key: a.Key, Kind: string(a.Kind)}
	if a.Builtin == "note" {
		err := s.db.R.QueryRowContext(ctx, "SELECT note FROM documents WHERE id = ?", doc).Scan(&v.Text)
		return v, err
	}
	src := a.Source()
	//nolint:gosec // the source is named by the attribute's own code
	err := s.each(ctx, "SELECT v.id, v.name FROM "+src.Links+" j JOIN "+src.Values+" v ON v.id = j.value_id WHERE j.document_id = ? ORDER BY v.name COLLATE "+db.Natural+", v.id",
		[]any{doc}, func(scan func(...any) error) error {
			var r api.Ref
			if err := scan(&r.ID, &r.Name); err != nil {
				return err
			}
			v.Refs = append(v.Refs, r)
			return nil
		})
	return v, err
}
