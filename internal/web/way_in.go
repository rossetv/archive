package web

import (
	"net/http"
	"slices"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/settings"
)

// signInAt is how people sign in and where: as saved, or as a change would have it.
type signInAt struct {
	settings.SignIn
	public string
}

type reach int

const (
	noWay reach = iota
	// untried is a passkey from before hosts were kept: it may work here, and nothing shows it.
	untried
	works
)

// wayIn is the best way in that anybody among some people has.
type wayIn struct {
	reach reach
	// anywhere is a way in that does not hang on the public address being right.
	anywhere bool
}

// wayInOf finds the best way in among people. Behind the gateway only the caller, whom it
// has just let in, is known to have one. without is a passkey to leave out, 0 for none.
func wayInOf(v auth.View, at signInAt, people []int64, caller, without int64) (wayIn, error) {
	var out wayIn
	if at.Mode == settings.ModeCloudflare {
		if slices.Contains(people, caller) {
			out = wayIn{works, true}
		}
		return out, nil
	}
	for _, id := range people {
		w, err := v.WaysIn(id, hostname(at.public), without)
		if err != nil {
			return out, err
		}
		switch {
		case at.PasswordCode && w.Password:
			return wayIn{works, true}, nil
		case at.Passkeys && w.Passkey:
			out.reach = works
		case at.Passkeys && w.Untried:
			out.reach = max(out.reach, untried)
		}
	}
	return out, nil
}

func ownersWayIn(v auth.View, at signInAt, caller, without int64) (wayIn, error) {
	owners, err := v.Owners()
	if err != nil {
		return wayIn{}, err
	}
	return wayInOf(v, at, owners, caller, without)
}

type lockout int

const (
	noLockout lockout = iota
	nobodyLeft
	onlyUntried
	unprovenAddress
)

// lockoutOf is the one rule for every change that could leave nobody able to sign in: what
// comes after must be as sure a way in as what was there, and where passkeys become the only
// one, or their address moves, the page asking must be at the public address itself. That a
// passkey once worked there shows nothing: Archive may have moved since.
func lockoutOf(before, after wayIn, at signInAt, moved bool, from string) lockout {
	switch {
	case after.reach < before.reach && after.reach == untried:
		return onlyUntried
	case after.reach < before.reach:
		return nobodyLeft
	case at.Mode == settings.ModeDirect && at.Passkeys && !after.anywhere && (before.anywhere || moved) && from != settings.Origin(at.public):
		return unprovenAddress
	}
	return noLockout
}

// keepsAnOwnerIn refuses a change to people or groups after which no owner, someone with
// every permission and every collection, could sign in.
func (s *settingsAPI) keepsAnOwnerIn(r *http.Request) auth.Guard {
	return func(v auth.View) error {
		ctx := r.Context()
		id, _ := IdentityFrom(ctx)
		cfg, err := s.Store.SignIn(ctx)
		if err != nil {
			return err
		}
		public, err := s.Store.PublicURL(ctx)
		if err != nil {
			return err
		}
		at := signInAt{cfg, public}
		before, err := ownersWayIn(v, at, id.Principal.UserID, 0)
		if err != nil {
			return err
		}
		v.Afterwards(func(v auth.View) error {
			after, err := ownersWayIn(v, at, id.Principal.UserID, 0)
			if err != nil {
				return err
			}
			const first = "Give another admin a way to sign in first: "
			switch lockoutOf(before, after, at, false, settings.Origin(r.Header.Get("Origin"))) {
			case onlyUntried:
				return settingsBad(first + "nobody left with every permission and every collection has shown that their passkey works here. One of them has to sign in once with it")
			case nobodyLeft:
				if at.Mode == settings.ModeCloudflare {
					return settingsBad(first + "you are the only one with every permission and every collection whom the gateway is known to let in. Have another sign in through it and make this change")
				}
				return settingsBad(first + "nobody left with every permission and every collection could sign in. One of them has to add " + wayToAdd(cfg) + " under Settings, You")
			case unprovenAddress:
				return settingsBad("that would leave passkeys as the only way in, and from here Archive can’t tell that they will work at " + settings.Origin(public) +
					": open Archive there and do this from there. If nothing answers there, correct the Public address under Settings, Sign-in first")
			}
			return nil
		})
		return nil
	}
}

// wayToAdd names what somebody without a way in can add while cfg holds.
func wayToAdd(cfg settings.SignIn) string {
	switch {
	case !cfg.PasswordCode:
		return "a passkey"
	case !cfg.Passkeys:
		return "a password with a 6-digit code"
	}
	return "a passkey, or a password with a 6-digit code,"
}
