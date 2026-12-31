package mcp

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/store"
)

// moves is what one call would do to documents that a person may want to stop:
// put them in the Trash, bring them where other people read, or take details
// away. Each is the ids of the documents, in order.
type moves struct {
	trash []int64
	// moved go to another collection or out of the Trash; shared are those of
	// them that arrive where others read.
	moved, shared []int64
	// changed have details changed; lost are those of them that have a value
	// cleared or replaced.
	changed, lost []int64
	// how reads "move", "put" or "bring back", and after follows the documents;
	// into is the one collection moved into, where there is one.
	how, after, into string
	// lose is what a question says before and after the documents of changed.
	lose [2]string
	// was is what the call replaces, so that a yes is not to what came there since.
	was []any
	// undoes is the whole question where the call undoes a change that was not
	// Claude's own for this person.
	undoes string
}

// mayMove asks about or refuses moves past askAfter, and the undoing of what
// someone else did. When the result is nil and there is no error the call may go
// on, and calls done once the change is made.
func (t *tools) mayMove(ctx context.Context, tool string, args any, m moves) (res *sdk.CallToolResult, done func(), err error) {
	if err := t.movesCapped(ctx, m); err != nil {
		return nil, nil, err
	}
	var named []string
	for _, ids := range [][]int64{m.trash, m.shared, m.changed} {
		them, list, err := t.naming(ctx, ids)
		if err != nil {
			return nil, nil, err
		}
		named = append(named, them, list)
	}
	change, err := digest(tool, args, []any{m.trash, m.moved, m.shared, m.changed, m.lost, m.how, m.into, m.lose, m.was, m.undoes, named})
	if err != nil {
		return nil, nil, err
	}
	was := t.g.counted(t.p.UserID, t.now())
	now := tally{was.trashed + len(m.trash), was.shared + len(m.shared),
		slices.Compact(slices.Sorted(slices.Values(slices.Concat(was.lost, m.lost)))), was.from}
	done = func() { t.g.count(t.p.UserID, now) }
	if t.saidYes(ctx, change) {
		if len(m.trash) > 0 {
			now.trashed = 0
		}
		if len(m.shared) > 0 {
			now.shared = 0
		}
		if len(m.lost) > 0 {
			now.lost = nil
		}
		return nil, done, nil
	}
	overShared := len(m.shared) > 0 && now.shared > askAfter
	// A call that brings a question back without a yes to it is asked about again, whatever the count is by now.
	unsettled := asked(ctx) && len(m.trash)+len(m.shared)+len(m.lost) > 0
	if m.undoes == "" && !unsettled && !overShared && (len(m.trash) == 0 || now.trashed <= askAfter) && (len(m.lost) == 0 || len(now.lost) <= askAfter) {
		return nil, done, nil
	}
	if !canAsk(ctx) {
		switch {
		case m.undoes != "":
			return nil, nil, badInput(notYours)
		case overShared:
			return nil, nil, badInput(fmt.Sprintf("Claude may move or restore at most %d documents a day into collections other people read without the person's yes, "+
				"and this app cannot ask them. Nothing was changed: the person can do this in Archive now, or Claude can tomorrow.", askAfter))
		}
		return nil, done, nil
	}
	words := m.undoes
	if words == "" {
		if words, err = t.wants(ctx, m, was); err != nil {
			return nil, nil, err
		}
	}
	res, err = t.ask(change, words)
	return res, done, err
}

const notYours = "Claude did not make this change for this person, so undoing it needs their yes, and this app cannot ask them. Nothing was changed: the person can undo it in Archive."

// wants is the question about m, for someone whose count so far is was.
func (t *tools) wants(ctx context.Context, m moves, was tally) (string, error) {
	var words []string
	say := func(ids []int64, do [2]string, before string, n int, after string) error {
		if len(ids) == 0 {
			return nil
		}
		them, list, err := t.naming(ctx, ids)
		if err != nil {
			return err
		}
		if list != "" {
			list = ": " + list
		}
		s := "Claude wants to " + do[0] + them + do[1] + list + "."
		if n > 0 {
			s += fmt.Sprintf(" In the last day it has already "+before+" without asking.", n)
		}
		words = append(words, s+" "+after)
		return nil
	}
	where := "collections that other people read"
	if m.into != "" {
		where = shown(m.into) + ", which other people read"
	}
	err := errors.Join(
		say(m.trash, [2]string{"move ", " to the Trash"}, "moved %d there", was.trashed, "What stays in the Trash for 30 days is deleted for good; until then you can undo this in Activity."),
		say(m.shared, [2]string{m.how + " ", m.after + " into " + where}, "put %d where others read", was.shared, "What they read cannot be taken back."),
		say(m.changed, m.lose, "cleared or replaced details of %d", len(was.lost), "You can undo this in Activity."))
	return strings.Join(words, " "), err
}

// naming is how a question speaks of documents: by title where there is one,
// else by their number, with the first few titles apart.
func (t *tools) naming(ctx context.Context, ids []int64) (them, list string, err error) {
	titles := make([]string, len(ids))
	for i, id := range ids[:min(len(ids), 3)] {
		if titles[i], err = t.titled(ctx, id); err != nil {
			return "", "", err
		}
	}
	if len(ids) == 1 {
		return titles[0], "", nil
	}
	return counted(len(ids)), few(titles), nil
}

// titled is a document's title as a question gives it.
func (t *tools) titled(ctx context.Context, id int64) (string, error) {
	var now string
	var was sql.NullString
	var byClaude sql.NullBool
	// The first of Claude's changes, or of undos by whoever, since the last title a person gave.
	err := t.DB.R.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(d.title, ''), d.filename), COALESCE(NULLIF(e.was, ''), IIF(e.at IS NULL, NULL, d.filename)), e.claude
		FROM documents d LEFT JOIN (
			SELECT h.at, h.id, json_extract(h.old, '$') AS was, 1 AS claude FROM history h
			WHERE h.document_id = ?1 AND h.field = 'title' AND h.via_claude = 1 AND h.at >= ?2
				AND h.id > COALESCE((SELECT MAX(p.id) FROM history p WHERE p.document_id = ?1 AND p.field = 'title'
					AND p.via_claude = 0 AND p.user_id IS NOT NULL AND p.undone_at IS NULL), 0)
			UNION ALL
			SELECT h.undone_at, h.id, json_extract(h.new, '$'), 0 FROM history h
			WHERE h.document_id = ?1 AND h.field = 'title' AND h.undone_at >= ?2
				AND NOT EXISTS (SELECT 1 FROM history p WHERE p.document_id = ?1 AND p.field = 'title'
					AND p.via_claude = 0 AND p.user_id IS NOT NULL AND p.undone_at IS NULL AND p.at > h.undone_at)
		) e
		WHERE d.id = ?1 ORDER BY e.at, e.id LIMIT 1`, id, t.now().Add(-countedFor).Unix()).Scan(&now, &was, &byClaude)
	return earlier(shown(now), was, byClaude.Bool), err
}

// called is the name of a value as a question gives it, where name is how it
// would be written otherwise. An id of no value has no earlier name.
func (t *tools) called(ctx context.Context, a attributes.Attribute, id int64, name string) (string, error) {
	kind := a.Key
	var now string
	var was sql.NullString
	// An account is named for whoever asks, so of its history only the name
	// somebody typed over it is read: an ID there may be one they cannot see.
	before := "c.old_name"
	if a.Kind == attributes.ID {
		before = "COALESCE(json_extract(c.extra, '$.own'), '')"
	}
	// An undo takes its new name away. Ids are reused, and a person's rename is theirs: nothing before either counts.
	err := t.DB.R.QueryRowContext(ctx, "SELECT v.name, (SELECT IIF(c.action = 'rename', "+before+", c.new_name) FROM value_changes c "+ //nolint:gosec // table names come from a fixed map
		`WHERE c.kind = ?1 AND c.old_id = v.id AND c.via_claude = 1 AND c.at >= ?2
				AND (c.action = 'rename' OR c.action = 'undo' AND EXISTS (SELECT 1 FROM value_changes r WHERE r.kind = ?1 AND r.old_id = v.id
					AND r.action = 'rename' AND r.id < c.id AND r.undone_at IS NOT NULL AND r.old_name = c.old_name AND r.new_name = c.new_name))
				AND c.id > COALESCE((SELECT MAX(p.id) FROM value_changes p WHERE p.kind = ?1 AND p.old_id = v.id AND p.undone_at IS NULL
					AND (p.action IN ('merge', 'delete') OR p.action = 'rename' AND p.via_claude = 0)), 0)
			ORDER BY c.id LIMIT 1) FROM `+a.Source().Values+" v WHERE v.id = ?3", kind, t.now().Add(-countedFor).Unix(), id).Scan(&now, &was)
	if errors.Is(err, sql.ErrNoRows) {
		return shown(name), nil
	}
	if err != nil {
		return "", err
	}
	switch {
	case a.Kind == attributes.ID && was.Valid:
		was.String, err = t.accountWas(ctx, a, id, was.String)
	case was.Valid && shown(was.String) == shown(now):
		was.Valid = false
	}
	return earlier(shown(name), was, true), err
}

// accountWas is how this person would have read an account while own was typed
// over it. One of its IDs, or nothing, stands for no typed name.
func (t *tools) accountWas(ctx context.Context, a attributes.Attribute, id int64, own string) (string, error) {
	var isID bool
	if err := t.DB.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM attribute_ids WHERE value_id = ? AND norm = ?)",
		id, idmatch.Norm(own)).Scan(&isID); err != nil {
		return "", err
	}
	x, _, err := t.account(ctx, a, id)
	if isID {
		own = ""
	}
	x.Own = own
	return written(x), err
}

// earlier adds to a quoted name the one it had before, saying who changed it
// only where that is known.
func earlier(now string, was sql.NullString, byClaude bool) string {
	if !was.Valid || shown(was.String) == now {
		return now
	}
	until := " until the last day)"
	if byClaude {
		until = " until Claude renamed it in the last day)"
	}
	return now + " (called " + shown(was.String) + until
}

// placed is a document and where it is.
type placed struct {
	id, collection int64
	waiting        bool // for the rules, so not yet shared through its collection
}

// seen returns those of ids that the person sees in that place and that meet
// also, a condition on the documents d.
func (t *tools) seen(ctx context.Context, which authz.Which, ids []int64, also string, args ...any) ([]placed, error) {
	if !t.p.Has(authz.View) {
		return nil, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	vis, scope := authz.Visible(t.p, "d", which)
	//nolint:gosec // vis is built by authz.Visible and also is fixed text; both bind their values
	rows, err := t.DB.R.QueryContext(ctx, "SELECT d.id, COALESCE(d.collection_id, 0), d.awaiting_rules FROM documents d WHERE d.id IN (SELECT value FROM json_each(?)) AND "+vis+" AND "+also+" ORDER BY d.id",
		slices.Concat([]any{string(list)}, scope, args)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only
	var out []placed
	for rows.Next() {
		var d placed
		if err := rows.Scan(&d.id, &d.collection, &d.waiting); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func idsOf(docs []placed) []int64 {
	var out []int64
	for _, d := range docs {
		out = append(out, d.id)
	}
	return out
}

// trashing is the moves of a call that puts ids in the Trash. Without the right
// to, there are none: the store then refuses the call.
func (t *tools) trashing(ctx context.Context, ids []int64) (m moves, err error) {
	if !t.p.Has(authz.Trash) {
		return m, nil
	}
	docs, err := t.seen(ctx, authz.Live, ids, "1")
	m.trash = idsOf(docs)
	return m, err
}

// refiling is the moves of a call that puts ids in the collection to.
func (t *tools) refiling(ctx context.Context, ids []int64, to int64) (m moves, err error) {
	m.how = "move"
	if !t.p.Has(authz.Edit) || t.checkCollection(ctx, to) != nil {
		return m, nil
	}
	// Choosing the collection a waiting document is in shares it there.
	docs, err := t.seen(ctx, authz.Live, ids, "(d.collection_id <> ? OR d.awaiting_rules = 1)", to)
	if err != nil {
		return m, err
	}
	m.moved = idsOf(docs)
	for _, d := range docs {
		m.was = append(m.was, d.collection)
	}
	shared, err := t.Store.ReadByOthers(ctx, t.p, to)
	if err != nil || !shared {
		return m, err
	}
	m.shared = m.moved
	m.into, err = t.collectionName(ctx, to)
	return m, err
}

func (t *tools) collectionName(ctx context.Context, id int64) (name string, err error) {
	err = t.DB.R.QueryRowContext(ctx, "SELECT name FROM collections WHERE id = ?", id).Scan(&name)
	return name, err
}

// restoring is the moves of a call that takes ids out of the Trash.
func (t *tools) restoring(ctx context.Context, ids []int64) (m moves, err error) {
	m.how, m.after = "put", " back"
	if !t.p.Has(authz.Restore) {
		return m, nil
	}
	docs, err := t.seen(ctx, authz.InTrash, ids, "1")
	if err != nil {
		return m, err
	}
	m.moved = idsOf(docs)
	read := map[int64]bool{}
	for _, d := range docs {
		if d.waiting {
			continue
		}
		yes, known := read[d.collection]
		if !known {
			if yes, err = t.Store.ReadByOthers(ctx, t.p, d.collection); err != nil {
				return m, err
			}
			read[d.collection] = yes
		}
		if yes {
			m.shared = append(m.shared, d.id)
		}
	}
	return m, nil
}

// valueID is the id of the value ref picks: 0 for none, and -1, the id of no
// value, for a name not on the list yet.
func (t *tools) valueID(ctx context.Context, a attributes.Attribute, ref api.SetRef) (int64, error) {
	name := strings.TrimSpace(ref.Name)
	if ref.ID != 0 || name == "" {
		return ref.ID, nil
	}
	id, err := db.Named(ctx, t.DB.R, a.Source().Values, name, 0)
	if errors.Is(err, sql.ErrNoRows) {
		return -1, nil
	}
	return id, err
}

// picked is valueID with the value's name. It refuses, as the store would, a
// value the person may not choose, so that no question names it.
func (t *tools) picked(ctx context.Context, a attributes.Attribute, ref api.SetRef) (id int64, name string, err error) {
	if ref.ID == 0 {
		id, err = t.valueID(ctx, a, ref)
		return id, strings.TrimSpace(ref.Name), err
	}
	ok := t.p.AllCollections
	if !ok {
		if ok, err = t.Taxonomy.OnSeen(ctx, t.p, a.Key, ref.ID); err != nil {
			return 0, "", err
		}
	}
	if ok {
		name = t.valueName(ctx, a, ref.ID)
	}
	if name == "" {
		return 0, "", fmt.Errorf("%w: unknown value", store.ErrInvalid)
	}
	return ref.ID, name, nil
}

// becomes says what a detail is changed to.
func becomes(detail, value string) string {
	if value == "" {
		return detail + " cleared"
	}
	return detail + " to " + shown(value)
}

// editing is the moves of an edit of one document.
func (t *tools) editing(ctx context.Context, set attributes.Set, in editIn) (m moves, err error) {
	if !t.p.Has(authz.Edit) {
		return m, nil
	}
	d, err := t.Store.Get(ctx, t.p, in.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && d.InTrash {
		return m, nil // the store's to refuse
	}
	if err != nil {
		return m, err
	}
	if in.Collection != nil {
		if m, err = t.refiling(ctx, []int64{in.ID}, *in.Collection); err != nil {
			return m, err
		}
	}
	var details []string
	if len(m.moved) > len(m.shared) {
		to, err := t.collectionName(ctx, *in.Collection)
		if err != nil {
			return m, err
		}
		details = append(details, becomes("collection", to))
	}
	changes := func(what string, was any, differs, loses bool) {
		if differs {
			details = append(details, what)
			m.was = append(m.was, was)
		}
		if differs && loses {
			m.lost = []int64{in.ID}
		}
	}
	for _, f := range []struct {
		name string
		to   *string
		was  string
	}{{"title", in.Title, d.Title}, {"note", in.Note, d.Note}, {"date", in.Date, d.Date}} {
		if f.to == nil {
			continue
		}
		to := strings.TrimSpace(*f.to)
		given := f.was != ""
		// A new document's title is its file's name, which nobody gave it unless a person kept it.
		if f.name == "title" && f.was == d.File.Name {
			if err := t.DB.R.QueryRowContext(ctx, "SELECT set_by_person & ? <> 0 FROM documents WHERE id = ?", int64(classify.FieldTitle), in.ID).Scan(&given); err != nil {
				return m, err
			}
		}
		changes(becomes(noun(set, f.name), to), f.was, to != f.was, given)
	}
	for _, f := range []struct {
		name string
		to   *api.SetRef
		was  *api.Ref
	}{{"sender", in.Sender, d.Sender}, {"type", in.Type, d.Type}} {
		if f.to == nil {
			continue
		}
		a, _ := set.ByKey(f.name)
		to, name, err := t.picked(ctx, a, *f.to)
		if err != nil {
			return m, err
		}
		detail := becomes(noun(set, f.name), name)
		if name != "" {
			called, err := t.called(ctx, a, to, name)
			if err != nil {
				return m, err
			}
			detail = noun(set, f.name) + " to " + called
		}
		var was int64
		if f.was != nil {
			was = f.was.ID
		}
		changes(detail, was, to != was, f.was != nil)
	}
	type list struct {
		a         attributes.Attribute
		one, many string
		has       []api.Ref
		add       []api.SetRef
		remove    []int64
	}
	tags, _ := set.ByKey("tag")
	people, _ := set.ByKey("person")
	lists := []list{
		{tags, noun(set, "tags"), noun(set, "tags"), d.Tags, in.AddTags, in.RemoveTags},
		{people, noun(set, "person"), noun(set, "person"), d.People, in.AddPeople, in.RemovePeople},
	}
	if one, many := plain(tags); one != "" {
		lists[0].one, lists[0].many = one, many
	}
	if one, many := plain(people); one != "" {
		lists[1].one, lists[1].many = one, many
	}
	for _, key := range slices.Sorted(maps.Keys(in.Attributes)) {
		a, _ := set.ByKey(key)
		c := in.Attributes[key]
		var has api.AttributeValue
		if i := slices.IndexFunc(d.Attributes, func(v api.AttributeValue) bool { return v.Key == key }); i >= 0 {
			has = d.Attributes[i]
		}
		switch {
		case a.Kind == attributes.Several:
			l := list{a, label(a), label(a), has.Refs, c.Add, c.Remove}
			if c.Refs != nil || c.Clear {
				l.add = append(slices.Clone(l.add), c.Refs...)
				for _, r := range has.Refs {
					l.remove = append(slices.Clone(l.remove), r.ID)
				}
			}
			lists = append(lists, l)
		case c.Clear:
			given := len(has.Refs) > 0 || has.Account != nil || has.Text != "" || has.Date != "" || has.Amount != nil
			changes(label(a)+" cleared", has, given, true)
		case c.Text != nil:
			to := strings.TrimSpace(*c.Text)
			changes(becomes(label(a), to), has.Text, to != has.Text, has.Text != "")
		case c.Date != nil:
			to := strings.TrimSpace(*c.Date)
			changes(becomes(label(a), to), has.Date, to != has.Date, has.Date != "")
		case c.Amount != nil:
			to := api.AmountValue{Figure: strings.TrimSpace(c.Amount.Figure), Currency: strings.TrimSpace(c.Amount.Currency)}
			changes(becomes(label(a), strings.TrimSpace(to.Figure+" "+to.Currency)), has.Amount,
				has.Amount == nil || *has.Amount != to, has.Amount != nil)
		case c.ID != nil || c.IDs != nil:
			ids := c.IDs
			if c.ID != nil {
				ids = append([]string{*c.ID}, ids...)
			}
			// An ID the account has is added to it, which takes nothing away.
			same := has.Account != nil && slices.ContainsFunc(ids, func(id string) bool { return idmatch.Norm(id) == idmatch.Norm(has.Account.ID) })
			differs := !same || len(ids) > 1
			changes(becomes(label(a), strings.Join(ids, ", ")), has.Account, differs, has.Account != nil && !same)
		case c.Ref != nil:
			to, name, err := t.picked(ctx, a, *c.Ref)
			if err != nil {
				return m, err
			}
			detail := becomes(label(a), name)
			if name != "" {
				called, err := t.called(ctx, a, to, name)
				if err != nil {
					return m, err
				}
				detail = label(a) + " to " + called
			}
			var was int64
			if len(has.Refs) > 0 {
				was = has.Refs[0].ID
			}
			changes(detail, was, to != was, was != 0)
		}
	}
	for _, l := range lists {
		has := func(id int64) bool { return slices.ContainsFunc(l.has, func(r api.Ref) bool { return r.ID == id }) }
		off := slices.DeleteFunc(slices.Clone(l.has), func(r api.Ref) bool { return !slices.Contains(l.remove, r.ID) })
		var on, adding []string
		for _, ref := range l.add {
			id, name, err := t.picked(ctx, l.a, ref)
			if err != nil {
				return m, err
			}
			if !has(id) && !slices.ContainsFunc(adding, func(n string) bool { return db.SameName(n, name) }) {
				called, err := t.called(ctx, l.a, id, name)
				if err != nil {
					return m, err
				}
				adding, on = append(adding, name), append(on, called)
			}
			off = slices.DeleteFunc(off, func(r api.Ref) bool { return r.ID == id })
		}
		var gone []string
		for _, r := range off {
			called, err := t.called(ctx, l.a, r.ID, r.Name)
			if err != nil {
				return m, err
			}
			gone = append(gone, called)
		}
		changes(pick(len(on) == 1, l.one, l.many)+" "+few(on)+" added", nil, len(on) > 0, false)
		changes(pick(len(gone) == 1, l.one, l.many)+" "+few(gone)+" taken off", off, len(gone) > 0, true)
	}
	if len(details) > 0 {
		m.changed = []int64{in.ID}
		m.lose = [2]string{"change ", ": " + strings.Join(details, ", ")}
	}
	return m, nil
}

// losing is the moves of a bulk edit that takes a value off a list, or clears or
// replaces a value already set. Filling in what was empty loses nothing.
func (t *tools) losing(ctx context.Context, set attributes.Set, in bulkIn) (m moves, err error) {
	a, ok := set.ByKey(cmp.Or(in.Attribute, opKeys[in.Op]))
	if ok && t.p.Has(authz.Edit) && in.Change != nil {
		return t.overwriting(ctx, a, in)
	}
	if !ok || !t.p.Has(authz.Edit) || in.Value == nil {
		return m, nil
	}
	id, name := in.Value.ID, strings.TrimSpace(in.Value.Name)
	switch {
	case id != 0:
		// A value the person may not choose is the store's to refuse, unnamed here.
		if !t.p.AllCollections {
			if ok, err := t.Taxonomy.OnSeen(ctx, t.p, a.Key, id); err != nil || !ok {
				return m, err
			}
		}
		if name = t.valueName(ctx, a, id); name == "" {
			return m, nil
		}
	case name != "":
		if id, err = t.valueID(ctx, a, *in.Value); err != nil {
			return m, err
		}
	}
	called, err := t.called(ctx, a, id, name)
	if err != nil {
		return m, err
	}
	removes := strings.HasPrefix(in.Op, "remove_")
	one, _ := plain(a)
	of := cmp.Or(one, label(a))
	// Links are one row for each value on a document, so none means nothing to lose.
	has := "EXISTS (SELECT 1 FROM " + a.Source().Links + " j WHERE j.document_id = d.id AND j.value_id "
	also := has + "<> ?)"
	switch {
	case removes && one != "":
		m.lose = [2]string{"take the " + one + " " + called + " off "}
		also = has + "= ?)"
	case removes:
		m.lose = [2]string{"take " + called + " off the " + label(a) + " of "}
		also = has + "= ?)"
	case name == "":
		m.lose = [2]string{"clear the " + of + " of "}
	default:
		m.lose = [2]string{"change the " + of + " of ", " to " + called}
	}
	docs, err := t.seen(ctx, authz.Live, in.IDs, also, id)
	m.lost = idsOf(docs)
	m.changed = m.lost
	if err != nil || removes || len(docs) == 0 {
		return m, err
	}
	list, err := json.Marshal(m.lost)
	if err != nil {
		return m, err
	}
	var was string
	err = t.DB.R.QueryRowContext(ctx, "SELECT json_group_array(v) FROM (SELECT value_id AS v FROM "+a.Source().Links+ //nolint:gosec // fixed fragments, ids travel as arguments
		" WHERE document_id IN (SELECT value FROM json_each(?)) ORDER BY document_id)", string(list)).Scan(&was)
	m.was = []any{was}
	return m, err
}

// overwriting is losing of an account, date, amount or text, as the store would
// write it.
func (t *tools) overwriting(ctx context.Context, a attributes.Attribute, in bulkIn) (m moves, err error) {
	r, err := t.Store.TryBulk(ctx, t.p, in.request(), limits.MCPBulkCap)
	if errors.Is(err, store.ErrCurrencies) {
		return m, badInput("These documents use different currencies, so nothing was changed. Give amount.currency, such as GBP.")
	}
	if err != nil || len(r.IDs) == 0 {
		return m, err
	}
	c, to := *in.Change, r.Amount
	switch {
	case c.ID != nil:
		to = *c.ID
	case c.IDs != nil:
		to = strings.Join(c.IDs, ", ")
	case c.Date != nil:
		to = *c.Date
	case c.Text != nil:
		to = *c.Text
	}
	if to = strings.TrimSpace(to); to == "" {
		m.lose = [2]string{"clear the " + label(a) + " of "}
	} else {
		m.lose = [2]string{"change the " + label(a) + " of ", " to " + shown(to)}
	}
	m.lost, m.changed, m.was = r.IDs, r.IDs, []any{r.Was}
	return m, nil
}
