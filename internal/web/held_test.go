package web

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/seclog"
)

const mayNotAdd = 98

// AllowHeld is what the real service does, recorded so the route can be checked.
func (f *fakeHeld) AllowHeld(_ context.Context, id, userID int64) (mail.Allowed, error) {
	if f.infected {
		return mail.Allowed{}, mail.ErrInfected
	}
	if userID == noSuchUser {
		return mail.Allowed{}, mail.ErrNoUser
	}
	if userID == mayNotAdd {
		return mail.Allowed{}, ingest.ErrForbidden
	}
	f.allowed = append(f.allowed, id)
	if f.givesNothing {
		return mail.Allowed{Kept: 1}, nil
	}
	return mail.Allowed{Released: []int64{id, id + 1}, Documents: 3, Mails: 2, Unverified: 1, Kept: 1}, nil
}

func TestHeldAllowFilesAndLogsWhoDecided(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	e.D.SecLog = seclog.New(e.DB)
	if rec := e.json(e.Alex, "POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: e.Sam}); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"mails_filed":2,"documents_filed":3,"held_unverified":1,"held_kept":1}` {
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

func TestAllowingMailWithAVirusSaysItCanOnlyBeDiscarded(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	e.Held.infected = true
	rec := e.json(e.Alex, "POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: e.Sam})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "holds a virus, so it can only be discarded") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestAllowingASenderIsLoggedWhenTheirMailStaysHeld(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	e.D.SecLog = seclog.New(e.DB)
	e.Held.givesNothing = true
	if rec := e.json(e.Alex, "POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: e.Sam}); rec.Code != 200 {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body)
	}
	if en := e.entryOf(t, seclog.HeldAccepted); en.Detail["held"] != float64(7) || en.Detail["allowed_sender"] != true {
		t.Errorf("entry: %+v", en)
	}
}

func TestAManagerWhoSeesSomeCollectionsGetsNoHeldListOrCount(t *testing.T) {
	e := newDocsEnv(t)
	e.exec(t, `INSERT INTO held_mail (from_addr, subject, received_at, blob_sha256, size, attachments, expires_at)
		VALUES ('bills@example.com', 'Statement', 1, printf('%064d', 1), 1, '[]', 9999999999)`)
	// Alex may manage settings here, but sees only one collection until given them all.
	held := func() (listed, counted int) {
		var arrivals struct {
			ActivityCount int `json:"activity_count"`
		}
		rec := e.call(e.Alex, "GET", "/api/arrivals", nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &arrivals); err != nil {
			t.Fatal(err)
		}
		return len(decodeInto[api.ActivityResponse](t, e.call(e.Alex, "GET", "/api/activity", nil)).Held), arrivals.ActivityCount
	}
	if listed, counted := held(); listed != 0 || counted != 0 {
		t.Errorf("some collections: listed %d, counted %d", listed, counted)
	}
	grantEverything(t, e.sweepFixture, e.Alex)
	if listed, counted := held(); listed != 1 || counted != 1 {
		t.Errorf("every collection: listed %d, counted %d", listed, counted)
	}
}

func TestHeldPreviewSendsOnlyAPictureToWhoeverMayDecide(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	e.Held.attachments = [][]byte{photo.Bytes(), []byte("<html><script>alert(1)</script></html>"), []byte("%PDF-1.7 broken"), []byte("\xef\xbb\xbf\r\n%PDF-1.7 broken")}

	rec := e.call(e.Alex, "GET", "/api/held/7/files/0/preview", nil)
	h := rec.Header()
	if rec.Code != 200 || h.Get("Content-Type") != "image/jpeg" || h.Get("Cache-Control") != "private, no-store" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("photo: %d %v", rec.Code, h)
	}
	for n, want := range map[string]int{"1": 415, "2": 422, "3": 422, "4": 404, "-1": 404} {
		if rec := e.call(e.Alex, "GET", "/api/held/7/files/"+n+"/preview", nil); rec.Code != want || strings.Contains(rec.Body.String(), "script") {
			t.Errorf("attachment %s: %d %s", n, rec.Code, rec.Body)
		}
	}
	blob, err := e.D.Files.Path(strings.Repeat("0", 64))
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(blob)), ".tmp-*")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
	if rec := e.call(e.Sam, "GET", "/api/held/7/files/0/preview", nil); rec.Code != 403 {
		t.Errorf("preview by a non-admin: %d", rec.Code)
	}
}

func TestHeldTextGoesOnlyToWhoeverMayDecide(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	rec := e.call(e.Alex, "GET", "/api/held/7/text", nil)
	if got := decodeInto[api.HeldTextResponse](t, rec); got.Text != "<b>Dear Alex</b>" || !got.Cut || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("words: %d %v %+v", rec.Code, rec.Header(), got)
	}
	if rec := e.call(e.Alex, "GET", "/api/held/8/text", nil); rec.Code != 422 {
		t.Errorf("unreadable: %d %s", rec.Code, rec.Body)
	}
	if rec := e.call(e.Sam, "GET", "/api/held/7/text", nil); rec.Code != 403 || strings.Contains(rec.Body.String(), "Dear") {
		t.Errorf("words to a non-admin: %d %s", rec.Code, rec.Body)
	}
}

func TestHeldMailIsLeftToSomeoneWhoSeesEveryCollection(t *testing.T) {
	e := newDocsEnv(t)
	// Alex may manage settings here, but sees only one collection.
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/held/7/accept", api.AcceptHeldRequest{UserID: e.Alex}},
		{"POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: e.Alex}},
		{"POST", "/api/held/7/drop", nil},
		{"POST", "/api/held/7/undrop", nil},
		{"GET", "/api/held/7/text", nil},
		{"GET", "/api/held/7/files", nil},
		{"GET", "/api/held/7/files/0/preview", nil},
	} {
		rec := e.json(e.Alex, c.method, c.path, c.body)
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), needsAllCollections) {
			t.Errorf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if h := e.Held; len(h.accepted)+len(h.allowed)+len(h.dropped)+len(h.restored) != 0 {
		t.Errorf("held mail was decided on: %+v", h)
	}
}

func TestFilingHeldMailThatGivesNothingIsNotLoggedAsAccepted(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	e.D.SecLog = seclog.New(e.DB)
	e.Held.givesNothing = true
	said := func(path string) string {
		t.Helper()
		if rec := e.json(e.Alex, "POST", path, api.AcceptHeldRequest{UserID: e.Sam}); rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		_, what := logWords(e.entryOf(t, seclog.HeldAccepted))
		if _, err := e.DB.W.Exec(`DELETE FROM security_log`); err != nil {
			t.Fatal(err)
		}
		return what
	}
	for _, path := range []string{"/api/held/7/accept", "/api/held/7/allow"} {
		if what := said(path); strings.Contains(what, "Accepted") || !strings.Contains(what, "nothing was filed") {
			t.Errorf("%s logged as %q", path, what)
		}
	}
}

func TestFilingHeldMailAsSomeoneWhoMayNotAddSaysWhy(t *testing.T) {
	e := newDocsEnv(t)
	grantEverything(t, e.sweepFixture, e.Alex)
	rec := e.json(e.Alex, "POST", "/api/held/7/allow", api.AllowHeldRequest{UserID: mayNotAdd})
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "may not add documents") {
		t.Errorf("allow: %d %s", rec.Code, rec.Body)
	}
}
