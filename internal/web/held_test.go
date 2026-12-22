package web

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/seclog"
)

// AllowHeld is what the real service does, recorded so the route can be checked.
func (f *fakeHeld) AllowHeld(_ context.Context, id, userID int64) (mail.Allowed, error) {
	if userID == noSuchUser {
		return mail.Allowed{}, mail.ErrNoUser
	}
	f.allowed = append(f.allowed, id)
	return mail.Allowed{Released: []int64{id, id + 1}, Documents: 3, Unverified: 1}, nil
}

func TestHeldAllowFilesAndLogsWhoDecided(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	e.D.SecLog = seclog.New(e.DB)
	if rec := e.json(e.Alex, "POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: e.Sam}); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"mails_filed":2,"documents_filed":3,"held_unverified":1}` {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body)
	}
	if !slices.Equal(e.Held.allowed, []int64{7}) {
		t.Errorf("allow calls: %+v", e.Held)
	}
	var logged int
	err := e.DB.R.QueryRow(`SELECT count(*) FROM security_log WHERE kind = ? AND detail ->> 'allowed_sender' AND detail ->> 'for_user' = ? AND detail ->> 'held' IN (7, 8)`,
		string(seclog.HeldAccepted), e.Sam).Scan(&logged)
	if err != nil || logged != 2 {
		t.Errorf("security log entries = %d, %v", logged, err)
	}
	if rec := e.json(e.Alex, "POST", "/api/held/7/allow", api.AllowHeldRequest{}); rec.Code != 400 {
		t.Errorf("allow without a user: %d", rec.Code)
	}
	if rec := e.json(e.Alex, "POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: noSuchUser}); rec.Code != 400 {
		t.Errorf("allow for an unknown user: %d", rec.Code)
	}
	if rec := e.json(e.Sam, "POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: e.Sam}); rec.Code != 403 {
		t.Errorf("allow by a non-admin: %d", rec.Code)
	}
}
