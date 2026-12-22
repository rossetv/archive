package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/web"
)

func (f *fixture) securityKinds(t *testing.T, kind string) int {
	t.Helper()
	entries, _, err := seclog.New(f.app.DB).List(context.Background(), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func TestEmptyingTheTrashThroughTheAppIsRecordedInTheSecurityLog(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	session, err := f.app.Auth.CreateSession(ctx, f.alex.UserID, auth.KindNormal, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	const grant, nonce = "grant-token", "grant-nonce"
	hash := func(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }
	_, err = f.app.DB.W.ExecContext(ctx, `INSERT INTO stepup_grants (token_hash, user_id, nonce_hash, action, expires_at) VALUES (?, ?, ?, ?, ?)`,
		hash(grant), f.alex.UserID, hash(nonce), passkey.ActionEmptyTrash, time.Now().Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/trash/empty", nil)
	req.Header.Set(web.CSRFHeader, "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set(web.StepupHeader, grant)
	req.AddCookie(&http.Cookie{Name: web.SessionCookie, Value: session})
	req.AddCookie(&http.Cookie{Name: web.StepupCookie, Value: nonce})
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty trash = %d %s", rec.Code, rec.Body)
	}
	if n := f.securityKinds(t, seclog.TrashEmptied); n != 1 {
		t.Fatalf("trash_emptied logged %d times", n)
	}
}

func TestUploadLinkIssuedOverMCPIsRecordedInTheSecurityLog(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := f.app.Settings.Put(ctx, settings.KeyPublicURL, "https://archive.example.com"); err != nil {
		t.Fatal(err)
	}
	token, h := auth.NewToken()
	_, err := f.app.DB.W.ExecContext(ctx, `INSERT INTO oauth_clients (client_id, name, created_at) VALUES ('c1', 'Claude', ?)`, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.app.DB.W.ExecContext(ctx, `INSERT INTO oauth_tokens (kind, token_hash, family_id, client_id, user_id, expires_at) VALUES ('access', ?, 'f1', 'c1', ?, ?)`,
		h, f.alex.UserID, time.Now().Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_upload_link","arguments":{}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("/drop/")) {
		t.Fatalf("create_upload_link = %d %s", rec.Code, rec.Body)
	}
	if n := f.securityKinds(t, seclog.UploadLinkIssued); n != 1 {
		t.Fatalf("upload_link_issued logged %d times", n)
	}
}

func TestProcessingADocumentReportsProviderHealth(t *testing.T) {
	f := newFixture(t)
	f.settled(t, f.alex, f.upload(t, "scan0001.pdf", textPDF("Invoice from Acme Energy")))
	var openai *health.Status
	for _, s := range f.app.Health.Snapshot() {
		if s.Part == health.AIOpenAI {
			openai = &s
		}
	}
	if openai == nil || !openai.OK {
		t.Fatalf("openai health = %+v", openai)
	}
}

func TestOpeningAPdfFillsTheCacheFolderUnderTheDataDir(t *testing.T) {
	f := newFixture(t)
	f.settled(t, f.alex, f.upload(t, "scan0001.pdf", textPDF("Invoice from Acme Energy")))
	files := 0
	err := filepath.WalkDir(filepath.Join(f.data, "cache", "pdfium"), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files++
		}
		return err
	})
	if err != nil || files == 0 {
		t.Fatalf("pdf cache folder: %v, %d files", err, files)
	}
}

func TestAWarningCarriesTheMissingPasswordFault(t *testing.T) {
	a := &App{Health: health.New()}
	a.Health.SetFailed(health.Mail, health.FaultPassword, "Enter the mail password again.", "")
	got := a.warnings(context.Background(), authz.Principal{Perms: authz.ManageSettings})
	if len(got) != 1 || got[0].Fault != "needs_password" {
		t.Fatalf("warnings = %+v", got)
	}
}

func TestWarningsCarryTheirSecondSentenceForAdminsOnly(t *testing.T) {
	a := &App{Health: health.New()}
	a.Health.Set(health.Mail, false, "dial tcp refused")
	got := a.warnings(context.Background(), authz.Principal{Perms: authz.ManageSettings})
	if len(got) != 1 || got[0].Explain != health.Explanation(health.Mail, "") || got[0].Explain == "" {
		t.Fatalf("admin warnings = %+v", got)
	}
	if a.warnings(context.Background(), authz.Principal{Perms: authz.View}) != nil {
		t.Fatal("a non-admin saw warnings")
	}
}
