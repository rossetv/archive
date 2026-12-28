package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/web"
)

func TestAnInviteIsNotAcceptedWithoutItsLineInTheSecurityLog(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	users, st, log := &auth.Service{DB: d, Sealer: plainSealer{}}, settings.New(d), seclog.New(d)
	signIn := web.AuthDeps{Auth: users, Settings: st, SecLog: log, Passkeys: &passkey.Service{DB: d, Auth: users, PublicURL: st.PublicURL}}
	app := web.New(web.Deps{Auth: users, Settings: st, SecLog: log, Static: fstest.MapFS{"index.html": {Data: []byte("x")}}},
		web.Routes(web.Areas{Auth: web.AuthArea(signIn)}))
	token, err := users.IssueInvite(ctx, "robin@example.com", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.W.Exec(`CREATE TRIGGER no_log BEFORE INSERT ON security_log BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/invites/"+token+"/accept", strings.NewReader(`{"method":"password","password":"correct horse battery"}`))
	r.Header.Set(web.CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, r)
	var made int
	if err := d.R.QueryRow(`SELECT count(*) FROM users`).Scan(&made); err != nil {
		t.Fatal(err)
	}
	if _, err := users.InviteEmail(ctx, token); rec.Code != http.StatusInternalServerError || made != 0 || err != nil {
		t.Fatalf("status %d, users %d, invite: %v", rec.Code, made, err)
	}
}
