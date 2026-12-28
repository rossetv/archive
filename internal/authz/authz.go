// Package authz holds who a request acts as and the one place that turns that
// into a SQL scope. Every read of documents builds its scope with Visible, so
// no other package writes its own trashed_at or collection test.
package authz

import (
	"fmt"
	"regexp"
	"strings"
)

// Perm is a bitmask of what a principal may do.
type Perm uint32

const (
	View Perm = 1 << iota
	Download
	Upload
	Edit
	Trash
	Restore
	EmptyTrash
	ManageSettings
	ManageUsers
)

var permNames = []struct {
	p    Perm
	name string
}{
	{View, "view"}, {Download, "download"}, {Upload, "upload"}, {Edit, "edit"},
	{Trash, "trash"}, {Restore, "restore"}, {EmptyTrash, "empty_trash"},
	{ManageSettings, "manage_settings"}, {ManageUsers, "manage_users"},
}

// Names lists the names of the permissions set in p, in a fixed order.
func (p Perm) Names() []string {
	out := []string{}
	for _, pn := range permNames {
		if p&pn.p != 0 {
			out = append(out, pn.name)
		}
	}
	return out
}

// ParsePerms turns permission names into a mask. An unknown name is an error.
func ParsePerms(names []string) (Perm, error) {
	var p Perm
	for _, n := range names {
		found := false
		for _, pn := range permNames {
			if pn.name == n {
				p |= pn.p
				found = true
				break
			}
		}
		if !found {
			return 0, fmt.Errorf("unknown permission %q", n)
		}
	}
	return p, nil
}

// Principal is who is acting. Build it from a user's groups; never fill the
// scope fields from request input.
type Principal struct {
	UserID         int64
	Perms          Perm
	AllCollections bool
	Collections    []int64
	ViaClaude      bool
	system         bool
}

// Has reports whether p holds every permission in want.
func (p Principal) Has(want Perm) bool { return p.system || p.Perms&want == want }

// Admin reports whether p may manage settings.
func (p Principal) Admin() bool { return p.Has(ManageSettings) }

// MintSystem returns the principal for background work that sees every
// document. Only internal/authz/system calls it; the linter keeps that
// package's importers to a short list.
func MintSystem() Principal {
	return Principal{Perms: ^Perm(0), AllCollections: true, system: true}
}

// Which selects live or trashed documents.
type Which int

const (
	// Live selects documents that are not in the Trash.
	Live Which = iota
	// InTrash selects documents in the Trash. (Trash is already a Perm.)
	InTrash
)

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Visible returns a SQL condition (with its arguments) that keeps only the
// documents p may see, in the live set or in the Trash. alias is the table
// alias of documents in the query. It panics when alias is not a plain
// identifier, since it is spliced into SQL. Every branch is parenthesised, so
// the condition composes with OR. It is scope only: callers must check
// Has(View), or the permission the action needs, separately.
func Visible(p Principal, alias string, which Which) (string, []any) {
	if !identRe.MatchString(alias) {
		panic(fmt.Sprintf("authz: bad alias %q", alias))
	}
	trashed := alias + ".trashed_at IS NULL"
	if which == InTrash {
		trashed = alias + ".trashed_at IS NOT NULL"
	}
	if p.AllCollections || p.system {
		return "(" + trashed + ")", nil
	}
	if len(p.Collections) == 0 {
		return "(" + alias + ".owner_id = ? AND " + trashed + ")", []any{p.UserID}
	}
	args := make([]any, 0, len(p.Collections)+1)
	for _, c := range p.Collections {
		args = append(args, c)
	}
	args = append(args, p.UserID)
	marks := strings.TrimSuffix(strings.Repeat("?,", len(p.Collections)), ",")
	// A document still waiting for the rules is not yet shared through its collection.
	return "(((" + alias + ".collection_id IN (" + marks + ") AND " + alias + ".awaiting_rules = 0) OR " + alias + ".owner_id = ?) AND " + trashed + ")", args
}
