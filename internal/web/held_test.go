package web

import (
	"context"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/seclog"
)

// AllowHeld is what the real service does, recorded so the route can be checked.
func (f *fakeHeld) AllowHeld(_ context.Context, id, userID int64) (int, error) {
	if userID == noSuchUser {
		return 0, mail.ErrNoUser
	}
	f.allowed = append(f.allowed, id)
	return 1, nil
}

func TestHeldAllowFilesAndLogsWhoDecided(t *testing.T) {
	e := newDocsEnv(t)
	e.D.SecLog = seclog.New(e.DB)
	if rec := e.json(e.Alex, "POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: e.Sam}); rec.Code != 204 {
		t.Fatalf("allow: %d", rec.Code)
	}
	if !slices.Equal(e.Held.allowed, []int64{7}) {
		t.Errorf("allow calls: %+v", e.Held)
	}
	if en := e.entryOf(t, seclog.HeldAccepted); en.Detail["allowed_sender"] != true || en.Detail["for_user"] != float64(e.Sam) {
		t.Errorf("entry: %+v", en)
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
