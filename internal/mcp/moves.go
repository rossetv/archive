package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
)

// moves is what one call would do to documents that a person may want to stop:
// put them in the Trash, bring them where other people read, or take details
// away. Each is the ids of the documents, in order.
type moves struct {
	trash []int64
	// moved go to another collection or out of the Trash; shared are those of
	// them that arrive where others read.
	moved, shared []int64
	// lost have a value cleared or replaced.
	lost []int64
	// how reads "move" or "restore"; into is the one collection moved into,
	// where there is one.
	how, into string
	// lose is what a question says before and after the documents of lost.
	lose [2]string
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
	change, err := digest(tool, args, []any{m.trash, m.moved, m.shared, m.lost, m.how, m.into, m.lose, m.undoes})
	if err != nil {
		return nil, nil, err
	}
	was := t.g.counted(t.p.UserID, t.now())
	now := tally{was.trashed + len(m.trash), was.shared + len(m.shared), was.lost + len(m.lost), was.from}
	done = func() { t.g.count(t.p.UserID, now) }
	if t.saidYes(ctx, change) {
		if len(m.trash) > 0 {
			now.trashed = 0
		}
		if len(m.shared) > 0 {
			now.shared = 0
		}
		if len(m.lost) > 0 {
			now.lost = 0
		}
		return nil, done, nil
	}
	overShared := len(m.shared) > 0 && now.shared > askAfter
	if m.undoes == "" && !overShared && (len(m.trash) == 0 || now.trashed <= askAfter) && (len(m.lost) == 0 || now.lost <= askAfter) {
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
		say(m.trash, [2]string{"move ", " to the Trash"}, "moved %d there", was.trashed, "You can undo this in Activity."),
		say(m.shared, [2]string{m.how + " ", " into " + where}, "put %d where others read", was.shared, "What they read cannot be taken back."),
		say(m.lost, m.lose, "cleared or replaced details of %d", was.lost, "You can undo this in Activity."))
	return strings.Join(words, " "), err
}

// naming is how a question speaks of documents: by title where there is one,
// else by their number, with the first few titles apart.
func (t *tools) naming(ctx context.Context, ids []int64) (them, list string, err error) {
	titles := make([]string, len(ids))
	for i, id := range ids[:min(len(ids), 3)] {
		if err := t.DB.R.QueryRowContext(ctx, "SELECT COALESCE(NULLIF(title, ''), filename) FROM documents WHERE id = ?", id).Scan(&titles[i]); err != nil {
			return "", "", err
		}
		titles[i] = shown(titles[i])
	}
	if len(ids) == 1 {
		return titles[0], "", nil
	}
	return counted(len(ids)), few(titles), nil
}

// readByOthers reports whether someone else can view the collection's documents.
func (t *tools) readByOthers(ctx context.Context, collection int64) (bool, error) {
	var yes bool
	err := t.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users u WHERE u.id <> ? AND u.disabled = 0
		AND EXISTS (SELECT 1 FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = u.id AND g.perms & ? <> 0)
		AND EXISTS (SELECT 1 FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = u.id
			AND (g.all_collections OR EXISTS (SELECT 1 FROM group_collections c WHERE c.group_id = g.id AND c.collection_id = ?))))`,
		t.p.UserID, int64(authz.View), collection).Scan(&yes)
	return yes, err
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
	shared, err := t.readByOthers(ctx, to)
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
	m.how = "restore"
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
		yes, known := read[d.collection]
		if !known {
			if yes, err = t.readByOthers(ctx, d.collection); err != nil {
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

// losing is the moves of a bulk edit that takes off a tag, or clears or replaces
// a sender, type or person already set. Filling in what was empty loses nothing.
func (t *tools) losing(ctx context.Context, in bulkIn) (m moves, err error) {
	if !t.p.Has(authz.Edit) || in.Value == nil {
		return m, nil
	}
	_, kind, _ := strings.Cut(in.Op, "_")
	id, name := in.Value.ID, strings.TrimSpace(in.Value.Name)
	switch {
	case id != 0:
		// A value the person may not choose is the store's to refuse, unnamed here.
		if !t.p.AllCollections {
			if ok, err := t.Taxonomy.OnSeen(ctx, t.p, kind, id); err != nil || !ok {
				return m, err
			}
		}
		if name = t.valueName(ctx, kind, id); name == "" {
			return m, nil
		}
	case name != "":
		// A name not on the list yet stays 0, the id of no value.
		if id, err = db.Named(ctx, t.DB.R, valueTables[kind], name, 0); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return m, err
		}
	}
	also := "d." + kind + "_id <> ?" // kept from none, as NULL differs from nothing
	switch {
	case in.Op == "remove_tag":
		m.lose = [2]string{"take the tag " + shown(name) + " off "}
		also = "EXISTS (SELECT 1 FROM document_tags dt WHERE dt.document_id = d.id AND dt.tag_id = ?)"
	case name == "":
		m.lose = [2]string{"clear the " + kind + " of "}
	default:
		m.lose = [2]string{"change the " + kind + " of ", " to " + shown(name)}
	}
	docs, err := t.seen(ctx, authz.Live, in.IDs, also, id)
	m.lost = idsOf(docs)
	return m, err
}
