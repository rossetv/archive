package web

import (
	"errors"
	"net/http"
	"slices"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

const everyPerm = auth.EveryPerm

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

var errBeyondCaller = &apiErr{http.StatusForbidden, "this involves permissions or collections you do not have yourself"}

// groupsOf names the groups a change involves, as they stand when it is made.
// needsAllCollections refuses a change to where documents are filed.
const needsAllCollections = "only someone who can see every collection can change this"

var errNeedsAllCollections = &apiErr{http.StatusForbidden, needsAllCollections}

// sightRefusal is refusal, unless p sees every collection and lacks View: that
// is then what to say.
func sightRefusal(p authz.Principal, refusal *apiErr) *apiErr {
	if p.AllCollections && !p.Has(authz.View) {
		return &apiErr{refusal.status, "your groups do not let you view files, so only someone who can view every collection can do this"}
	}
	return refusal
}

type groupsOf func(auth.View) ([]int64, error)

func theseGroups(ids ...int64) groupsOf {
	return func(auth.View) ([]int64, error) { return ids, nil }
}

// mayGrant refuses a change unless the caller holds everything given by the
// stored groups involved names and by the proposed groups. An id naming no
// group gives nothing.
func mayGrant(r *http.Request, involved groupsOf, proposed ...auth.Group) auth.Guard {
	return func(v auth.View) error {
		caller, err := callerNow(r, v)
		if err != nil {
			return err
		}
		id, _ := IdentityFrom(r.Context())
		v.MadeBy(caller.UserID, id.SessionID)
		var ids []int64
		if involved != nil {
			if ids, err = involved(v); err != nil {
				return err
			}
		}
		stored, err := v.Groups()
		if err != nil {
			return err
		}
		all := slices.Clone(proposed)
		for _, g := range stored {
			if slices.Contains(ids, g.ID) {
				all = append(all, g)
			}
		}
		for _, g := range all {
			if !covers(&caller, g) {
				return errBeyondCaller
			}
		}
		return nil
	}
}

// mayActAs refuses a way into someone's account unless the caller holds all
// their groups give and can see every document they own.
func mayActAs(r *http.Request, userID int64) []auth.Guard {
	groups := mayGrant(r, func(v auth.View) ([]int64, error) { return v.UserGroups(userID) })
	owned := func(v auth.View) error {
		caller, err := callerNow(r, v)
		if err != nil {
			return err
		}
		unseen, err := v.OwnsUnseen(caller, userID)
		if err == nil && unseen {
			err = errBeyondCaller
		}
		return err
	}
	return []auth.Guard{groups, owned}
}

// callerNow is what the caller holds inside the change's transaction; they must
// still be able to manage people.
func callerNow(r *http.Request, v auth.View) (authz.Principal, error) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		return authz.Principal{}, errBeyondCaller
	}
	now, err := v.Principal(p.UserID)
	if errors.Is(err, auth.ErrDisabled) || errors.Is(err, auth.ErrNotFound) || (err == nil && !now.Has(authz.ManageUsers)) {
		return authz.Principal{}, &apiErr{http.StatusForbidden, "you can no longer manage people"}
	}
	return now, err
}
