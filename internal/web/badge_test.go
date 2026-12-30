package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
)

func TestTheActivityCountIncludesHeldMailForThoseWhoSeeIt(t *testing.T) {
	f := newSweepFixture(t)
	if err := f.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO held_mail (from_addr, subject, received_at, blob_sha256, size, attachments, expires_at)
			VALUES ('bills@example.com', 'Statement', 1, printf('%064d', 1), 1, '[]', 9999999999);
			INSERT INTO held_mail (from_addr, subject, received_at, blob_sha256, size, attachments, expires_at, dropped_at)
			VALUES ('bills@example.com', 'Dropped', 1, printf('%064d', 2), 1, '[]', 9999999999, 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	grantEverything(t, f, f.Alex)
	d, _, _, _ := newTestDocs(f, t.TempDir())
	areas := d.Areas()
	areas.Session = SessionArea(SessionDeps{AuthDeps: AuthDeps{Auth: f.Auth, Settings: f.Settings},
		ActivityCount: func(context.Context, authz.Principal) (int, error) { return 2, nil }})
	h := newSweepServer(f, Routes(areas))
	count := func(user int64, path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, f.as(user, "GET", path, nil))
		authWantStatus(t, rec, http.StatusOK)
		var out struct {
			ActivityCount int `json:"activity_count"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.ActivityCount
	}
	// The fixture's documents are all filed, so arrivals counts the held message alone.
	for _, c := range []struct {
		who  string
		user int64
		path string
		want int
	}{
		{"admin", f.Alex, "/api/me", 3},
		{"admin", f.Alex, "/api/arrivals", 1},
		{"other", f.Sam, "/api/me", 2},
		{"other", f.Sam, "/api/arrivals", 0},
	} {
		if got := count(c.user, c.path); got != c.want {
			t.Errorf("%s %s: activity_count = %d, want %d", c.who, c.path, got, c.want)
		}
	}
}

func TestArrivalsLeavesWhatIsBeingReadOutOfTheBadge(t *testing.T) {
	e := newDocsEnv(t)
	for i, status := range []string{"needs_look", "processing"} {
		id := e.addDoc(t, e.Alex, e.AlexCol, "Waiting", "application/pdf", fmt.Sprintf("%064d", i+1))
		e.exec(t, `UPDATE documents SET status = ? WHERE id = ?`, status, id)
	}
	count := func(user int64) int {
		return decodeInto[api.ArrivalsResponse](t, e.call(user, "GET", "/api/arrivals", nil)).ActivityCount
	}
	if got := count(e.Alex); got != 1 {
		t.Errorf("editor: %d, want 1", got)
	}
	gid, err := e.Auth.CreateGroup(context.Background(), auth.Group{Name: "Readers", Perms: authz.View, Collections: []int64{e.AlexCol}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Auth.SetUserGroups(context.Background(), e.Robin, []int64{gid}); err != nil {
		t.Fatal(err)
	}
	if got := count(e.Robin); got != 0 {
		t.Errorf("viewer: %d, want 0", got)
	}
}

func TestAPaperThatWaitsForSomeoneElseIsNotInTheBadge(t *testing.T) {
	e := newDocsEnv(t)
	e.secondScan(t)
	count := func(user int64) int {
		return decodeInto[api.ArrivalsResponse](t, e.call(user, "GET", "/api/arrivals", nil)).ActivityCount
	}
	if got := count(e.Alex); got != 1 {
		t.Errorf("who may answer: %d, want 1", got)
	}
	// Without Trash, Robin sees both scans and may not choose.
	e.exec(t, `UPDATE groups SET perms = ? WHERE name = 'Robin group'`, int64(authz.View|authz.Edit))
	if got := count(e.Robin); got != 0 {
		t.Errorf("who may not: %d, want 0", got)
	}
}
