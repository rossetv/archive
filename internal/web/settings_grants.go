package web

import (
	"net/http"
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

// mayGrant refuses a change unless the caller holds everything given by the
// stored groups named in ids and by the proposed groups. Someone's access is the
// union of their groups, so this also judges a disabled or invited person. An id
// naming no group gives nothing.
func (s *settingsAPI) mayGrant(r *http.Request, ids []int64, proposed ...auth.Group) error {
	stored, err := s.Auth.ListGroups(r.Context())
	if err != nil {
		return err
	}
	for _, g := range stored {
		if slices.Contains(ids, g.ID) {
			proposed = append(proposed, g)
		}
	}
	var caller *authz.Principal
	if p, ok := PrincipalFrom(r.Context()); ok {
		caller = &p
	}
	for _, g := range proposed {
		if !covers(caller, g) {
			return &apiErr{http.StatusForbidden, "this involves permissions or collections you do not have yourself"}
		}
	}
	return nil
}
