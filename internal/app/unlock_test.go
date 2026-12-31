package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/pdf/pdftest"
	"github.com/rossetv/archive/internal/store"
)

// unlocker is a new archive with one person, who may do what unlocking takes.
func unlocker(t *testing.T) (*App, authz.Principal) {
	t.Helper()
	ctx := context.Background()
	a, err := New(ctx, Config{Data: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.Auth.CreateUser(ctx, "alex@example.com", "Alex")
	if err != nil {
		t.Fatal(err)
	}
	group, err := a.Auth.CreateGroup(ctx, auth.Group{Name: "Alex", Perms: authz.View | authz.Upload | authz.Edit | authz.ManageSettings | authz.ManageUsers, AllCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Auth.SetUserGroups(ctx, id, []int64{group}); err != nil {
		t.Fatal(err)
	}
	p, err := a.Auth.PrincipalFor(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return a, p
}

func addLocked(t *testing.T, a *App, p authz.Principal, text string) int64 {
	t.Helper()
	res, err := a.Ingest.Ingest(context.Background(), p, ingest.Input{
		Reader: strings.NewReader(string(pdftest.Locked("heron", text))), Filename: "payslip.pdf", Source: "upload"})
	if err != nil {
		t.Fatal(err)
	}
	return res.DocumentID
}

func waitFor(t *testing.T, a *App, what, query string, args ...any) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		var there bool
		if err := a.DB.R.QueryRowContext(context.Background(), "SELECT EXISTS ("+query+")", args...).Scan(&there); err != nil {
			t.Fatal(err)
		}
		if there {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("gave up waiting: " + what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTheProgramAsBuiltUnlocksALockedPDF(t *testing.T) {
	t.Parallel()
	a, p := unlocker(t)
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- a.Run(ctx) }()
	defer func() {
		cancel()
		<-ran
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	}()

	// Some fields are needed only on a rare path, where a missing one would panic.
	service := reflect.ValueOf(a.unlocks).Elem()
	for i := range service.NumField() {
		if f := service.Type().Field(i); f.IsExported() && service.Field(i).IsZero() {
			t.Errorf("the service has no %s", f.Name)
		}
	}

	session, err := a.Auth.CreateSession(context.Background(), p.UserID, auth.KindNormal, "192.0.2.10", "test browser", true)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, into any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Archive", "1")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(&http.Cookie{Name: "__Host-archive", Value: session})
		rec := httptest.NewRecorder()
		a.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d: %s", method, path, rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}

	first := addLocked(t, a, p, "Payslip for January")
	waitFor(t, a, "the paper is locked", `SELECT 1 FROM documents WHERE id = ? AND `+store.Locked("documents"), first)
	var out api.UnlockResponse
	call("POST", "/api/documents/"+strconv.FormatInt(first, 10)+"/unlock", `{"password": "heron"}`, &out)
	if !out.Unlocked {
		t.Fatalf("the typed password: %+v", out)
	}

	second := addLocked(t, a, p, "Payslip for February")
	waitFor(t, a, "the next paper opens by itself", `SELECT 1 FROM unlocked_papers WHERE document_id = ?`, second)

	var list api.PDFPasswordsResponse
	call("GET", "/api/me/pdf-passwords", "", &list)
	if len(list.Passwords) != 1 || list.Passwords[0].Opened != 2 {
		t.Errorf("remembered passwords = %+v", list.Passwords)
	}
}

func TestAStopEndsATryAndNothingElseBeforeClose(t *testing.T) {
	t.Parallel()
	a, p := unlocker(t)
	id := addLocked(t, a, p, "Payslip for April")
	if _, err := a.DB.W.Exec(`UPDATE documents SET status = 'needs_look', reason = ? WHERE id = ?`, store.ReasonLocked, id); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.W.Exec(`DELETE FROM jobs WHERE document_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	a.StopUploads()
	_, err := a.unlocks.Try(context.Background(), p, id, "heron")
	if !errors.Is(err, store.ErrInvalid) || !strings.HasSuffix(err.Error(), ": Archive is restarting. Type the password again.") {
		t.Errorf("a try cut off: %v", err)
	}
	if a.life.Err() != nil {
		t.Error("what goes on until Close ended with the tries")
	}
	if err := a.Close(); err != nil {
		t.Error(err)
	}
}

func TestCloseWaitsForAnUnlockThatStillRuns(t *testing.T) {
	t.Parallel()
	a, p := unlocker(t)
	id := addLocked(t, a, p, "Payslip for March")
	// A paper whose reading never ends holds the try until the program stops.
	err := a.DB.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE documents SET status = 'needs_look', reason = ? WHERE id = ?`, store.ReasonLocked, id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE jobs SET state = 'running' WHERE document_id = ?`, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var ended atomic.Bool
	wake := a.unlocks.Wake
	a.unlocks.Wake = func() {
		// Long enough that a Close which does not wait has returned before this.
		time.Sleep(200 * time.Millisecond)
		ended.Store(true)
		wake()
	}

	// Each request gives up soon, and the try it began goes on. Another one being
	// refused shows that it does.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		request, giveUp := context.WithTimeout(context.Background(), 50*time.Millisecond)
		_, err := a.unlocks.Try(request, p, id, "heron")
		giveUp()
		if errors.Is(err, store.ErrInvalid) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no try is running:", err)
		}
	}

	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if !ended.Load() {
		t.Error("Close returned while a try still ran")
	}
	if a.unlocks.Life.Err() == nil {
		t.Error("Close leaves a try to end by itself")
	}
}
