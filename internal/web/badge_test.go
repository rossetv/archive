package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
