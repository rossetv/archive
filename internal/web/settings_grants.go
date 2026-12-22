package web

import (
	"slices"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

const everyPerm = authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash |
	authz.Restore | authz.EmptyTrash | authz.ManageSettings | authz.ManageUsers

// covers reports whether caller holds at least everything g gives.
func covers(caller *authz.Principal, g auth.Group) bool {
	if caller == nil || !caller.Has(g.Perms) {
		return false
	}
	if caller.AllCollections {
		return true
	}
	return !g.AllCollections && !slices.ContainsFunc(g.Collections, func(c int64) bool {
		return !slices.Contains(caller.Collections, c)
	})
}

// coversEverything reports whether caller holds every permission and all collections.
func coversEverything(caller *authz.Principal) bool {
	return covers(caller, auth.Group{Perms: everyPerm, AllCollections: true})
}
