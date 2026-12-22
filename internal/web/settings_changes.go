package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/seclog"
)

// logCollection is a collection as a log entry keeps it, so that each reader
// can be shown only the names they may see. From is the name it had before.
type logCollection struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	From string `json:"from,omitempty"`
}

// permWords are the permissions as the group screen names them.
var permWords = map[string]string{
	"view": "View", "download": "Download", "upload": "Upload", "edit": "Edit details", "trash": "Move to Trash",
	"restore": "Restore from Trash", "empty_trash": "Empty the Trash", "manage_settings": "Change settings", "manage_users": "Manage people",
}

// without gives what is in a and not in b.
func without[T comparable](a, b []T) []T {
	return slices.DeleteFunc(slices.Clone(a), func(v T) bool { return slices.Contains(b, v) })
}

func named[T comparable](ids []T, names map[T]string) []string {
	out := []string{}
	for _, id := range ids {
		out = append(out, names[id])
	}
	return out
}

func logCollections(ids []int64, names map[int64]string) []logCollection {
	out := []logCollection{}
	for _, id := range ids {
		out = append(out, logCollection{ID: id, Name: names[id]})
	}
	return out
}

// groupAccess adds to a log entry what a group's access gained and lost.
func groupAccess(detail map[string]any, old, now auth.Group, collections map[int64]string) {
	detail["allowed"] = without(now.Perms.Names(), old.Perms.Names())
	detail["disallowed"] = without(old.Perms.Names(), now.Perms.Names())
	detail["collections_added"] = logCollections(without(now.Collections, old.Collections), collections)
	detail["collections_removed"] = logCollections(without(old.Collections, now.Collections), collections)
	if old.AllCollections != now.AllCollections {
		detail["all_collections"] = now.AllCollections
	}
}

// logRule is a rule of one collection, worded as it was, kept with the
// collection it files into so that only those who see that one read it.
type logRule struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Rule string `json:"rule"`
}

// quoted puts a rule's words in quotes, cut to a length a log line can hold.
func quoted(text string) string {
	if r := []rune(text); len(r) > 80 {
		text = string(r[:80]) + "…"
	}
	return "“" + text + "”"
}

// querier is the database or a transaction on it.
type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// column reads the single text column a query gives.
func column(ctx context.Context, q querier, query string) ([]string, error) {
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// reordered says whether the entries both lists hold come in another order.
func reordered[T comparable](old, next []T) bool {
	return !slices.Equal(without(old, without(old, next)), without(next, without(next, old)))
}

// filingChanges adds to a log entry how the filing rules differ from the stored
// ones once builtin and own are saved. It runs before they are replaced.
func filingChanges(ctx context.Context, tx *sql.Tx, detail map[string]any, builtin []api.BuiltinToggle, own []string) error {
	old, err := column(ctx, tx, `SELECT text FROM classification_rules ORDER BY position, id`)
	if err != nil {
		return err
	}
	off, err := column(ctx, tx, `SELECT id FROM builtin_rules WHERE enabled = 0`)
	if err != nil {
		return err
	}
	words := func(texts []string) []string {
		out := []string{}
		for _, t := range texts {
			out = append(out, quoted(t))
		}
		return out
	}
	titles := map[string]string{}
	for _, b := range classify.Builtins() {
		titles[b.ID] = b.Title
	}
	var on, switchedOff []string
	for _, t := range builtin {
		switch {
		case t.Enabled && slices.Contains(off, t.ID):
			on = append(on, titles[t.ID])
		case !t.Enabled && !slices.Contains(off, t.ID):
			switchedOff = append(switchedOff, titles[t.ID])
		}
	}
	detail["filing_added"], detail["filing_removed"] = words(without(own, old)), words(without(old, own))
	detail["rules_reordered"] = reordered(old, own)
	detail["switched_on"], detail["switched_off"] = words(on), words(switchedOff)
	return nil
}

// collectionRuleChanges adds to a log entry which collection rules next adds to
// the stored ones and which it takes away. It runs before they are replaced.
func collectionRuleChanges(ctx context.Context, tx *sql.Tx, detail map[string]any, next []ruleRow) error {
	rows, err := tx.QueryContext(ctx, `SELECT kind, value, collection_id FROM collection_rules ORDER BY position, id`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var old []ruleRow
	for rows.Next() {
		var r ruleRow
		if err := rows.Scan(&r.kind, &r.value, &r.collection); err != nil {
			return err
		}
		old = append(old, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	worded := func(list []ruleRow) ([]logRule, error) {
		out := []logRule{}
		for _, r := range list {
			l := logRule{ID: r.collection}
			if err := tx.QueryRowContext(ctx, `SELECT name FROM collections WHERE id = ?`, r.collection).Scan(&l.Name); err != nil {
				return nil, err
			}
			switch r.kind {
			case collections.ReceivedAt:
				l.Rule = "received at " + r.value
			case collections.Sender:
				l.Rule = "from " + r.value
			case collections.BroughtBy:
				var name string
				if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT name FROM users WHERE CAST(id AS TEXT) = ?), 'a removed person')`, r.value).Scan(&name); err != nil {
					return nil, err
				}
				l.Rule = "added by " + name
			default:
				l.Rule = quoted(r.value)
			}
			out = append(out, l)
		}
		return out, nil
	}
	added, err := worded(without(next, old))
	if err != nil {
		return err
	}
	removed, err := worded(without(old, next))
	if err != nil {
		return err
	}
	detail["rules_added"], detail["rules_removed"] = added, removed
	detail["rules_reordered"] = reordered(old, next)
	return nil
}

// logList reads a list from a stored entry's detail.
func logList[T any](e seclog.Entry, key string) []T {
	var out []T
	if b, err := json.Marshal(e.Detail[key]); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// logChanges says what an entry changed, as p may read it, or "".
func logChanges(e seclog.Entry, p authz.Principal) string {
	seen := func(c logCollection) bool { return p.AllCollections || slices.Contains(p.Collections, c.ID) }
	// Hidden collections read as one, so their number does not show either.
	names := func(key string) []string {
		var out []string
		for _, c := range logList[logCollection](e, key) {
			name := c.Name
			if !seen(c) {
				name = "another collection"
			}
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
		return out
	}
	var parts []string
	say := func(words string, list []string) {
		if len(list) > 0 {
			parts = append(parts, words+" "+strings.Join(list, ", "))
		}
	}
	perms := func(key string) []string {
		var out []string
		for _, n := range logList[string](e, key) {
			out = append(out, permWords[n])
		}
		return out
	}
	say("added to", logList[string](e, "groups_added"))
	say("removed from", logList[string](e, "groups_removed"))
	say("allowed", perms("allowed"))
	say("no longer allowed", perms("disallowed"))
	if all, ok := e.Detail["all_collections"].(bool); ok {
		if all {
			parts = append(parts, "now sees all collections")
		} else {
			parts = append(parts, "no longer sees all collections")
		}
	}
	say("added collections", names("collections_added"))
	say("removed collections", names("collections_removed"))
	say("added", names("added_collections"))
	say("removed", names("removed_collections"))
	var renamed []string
	for _, c := range logList[logCollection](e, "renamed_collections") {
		change := c.From + " to " + c.Name
		if !seen(c) {
			change = "another collection"
		}
		if !slices.Contains(renamed, change) {
			renamed = append(renamed, change)
		}
	}
	say("renamed", renamed)
	rules := func(verb, key string) {
		hidden := false
		for _, x := range logList[logRule](e, key) {
			if seen(logCollection{ID: x.ID}) {
				parts = append(parts, verb+" rule "+x.Rule+" → "+x.Name)
			} else {
				hidden = true
			}
		}
		if hidden {
			parts = append(parts, verb+" a rule for another collection")
		}
	}
	rules("added", "rules_added")
	rules("removed", "rules_removed")
	say("added rule", logList[string](e, "filing_added"))
	say("removed rule", logList[string](e, "filing_removed"))
	if moved, _ := e.Detail["rules_reordered"].(bool); moved {
		parts = append(parts, "changed the order of the rules")
	}
	say("switched on", logList[string](e, "switched_on"))
	say("switched off", logList[string](e, "switched_off"))
	say("default is now", names("default_collection"))
	say("added", logList[string](e, "addresses_added"))
	say("removed", logList[string](e, "addresses_removed"))
	if h, _ := e.Detail["header"].(string); h != "" {
		say("client address header", []string{headerName(h)})
	}
	return strings.Join(parts, "; ")
}
