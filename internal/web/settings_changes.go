package web

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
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
	say("default is now", names("default_collection"))
	say("added", logList[string](e, "addresses_added"))
	say("removed", logList[string](e, "addresses_removed"))
	if h, _ := e.Detail["header"].(string); h != "" {
		say("client address header", []string{h})
	}
	return strings.Join(parts, "; ")
}
