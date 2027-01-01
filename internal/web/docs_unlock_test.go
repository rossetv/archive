package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/store"
)

const (
	alexTry          = "alex-try"
	alexPasswordID   = 31
	alexPasswordFrom = "Alex Gas Ltd"
)

// fakeUnlock stands in for the unlock service: Alex has one paper, one try and
// one remembered password, and nobody else is told of them.
type fakeUnlock struct {
	alex, alexDoc int64
	calls         []string // what was asked, and by whom
	password      string   // the last one handed over
	answer        api.UnlockResponse
	err           error
}

func newFakeUnlock(f *sweepFixture) *fakeUnlock {
	return &fakeUnlock{alex: f.Alex, alexDoc: f.AlexDoc}
}

func (u *fakeUnlock) own(p authz.Principal, mine bool) error {
	if p.UserID != u.alex || !mine {
		return store.ErrNotFound
	}
	return u.err
}

func (u *fakeUnlock) Try(_ context.Context, p authz.Principal, id int64, password string) (api.UnlockResponse, error) {
	u.calls = append(u.calls, fmt.Sprintf("try %d by %d", id, p.UserID))
	u.password = password
	return u.answer, u.own(p, id == u.alexDoc)
}

func (u *fakeUnlock) Outcome(_ context.Context, p authz.Principal, try string) (api.UnlockResponse, error) {
	u.calls = append(u.calls, fmt.Sprintf("outcome %s by %d", try, p.UserID))
	return u.answer, u.own(p, try == alexTry)
}

func (u *fakeUnlock) Passwords(_ context.Context, p authz.Principal) ([]api.PDFPassword, error) {
	if p.UserID != u.alex {
		return nil, u.err
	}
	return []api.PDFPassword{{ID: alexPasswordID, From: alexPasswordFrom, Opened: 24, LastOpened: "2026-03-01T12:00:00Z"}}, u.err
}

func (u *fakeUnlock) Forget(_ context.Context, p authz.Principal, id int64) error {
	u.calls = append(u.calls, fmt.Sprintf("forget %d by %d", id, p.UserID))
	return u.own(p, id == alexPasswordID)
}

func unlockEnv(t *testing.T) (*docsEnv, *fakeUnlock) {
	t.Helper()
	e := newDocsEnv(t)
	u := newFakeUnlock(e.sweepFixture)
	e.D.Unlock = u
	return e, u
}

// sameJSON reports whether body says what the golden file does.
func sameJSON(t *testing.T, body []byte, golden string) bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "api", "testdata", golden))
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("body %q: %v", body, err)
	}
	return reflect.DeepEqual(want, got)
}

func TestUnlockHandsOverThePasswordAsTyped(t *testing.T) {
	e, u := unlockEnv(t)
	u.answer = api.UnlockResponse{Unlocked: true, Opened: []int64{12, 14}, Left: 2, Stuck: 1}
	rec := e.call(e.Alex, "POST", docPath(e.AlexDoc, "/unlock"), strings.NewReader(`{"password":" heron "}`))
	if rec.Code != http.StatusOK || !sameJSON(t, rec.Body.Bytes(), "unlock.json") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if u.password != " heron " {
		t.Errorf("handed over %q", u.password)
	}
	rec = e.call(e.Alex, "GET", "/api/unlocks/"+alexTry, nil)
	if rec.Code != http.StatusOK || !sameJSON(t, rec.Body.Bytes(), "unlock.json") {
		t.Errorf("asked again: %d %s", rec.Code, rec.Body)
	}
}

func TestUnlockThatOpensNothingAnswersAnEmptyList(t *testing.T) {
	e, u := unlockEnv(t)
	u.answer = api.UnlockResponse{Left: 3}
	rec := e.call(e.Alex, "POST", docPath(e.AlexDoc, "/unlock"), strings.NewReader(`{"password":"tide"}`))
	if !strings.Contains(rec.Body.String(), `"opened":[]`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestUnlockIsForThoseWhoMayEditAndSee(t *testing.T) {
	e, u := unlockEnv(t)
	viewer := e.viewer(t)
	post, ask := docPath(e.AlexDoc, "/unlock"), "/api/unlocks/"+alexTry
	for _, c := range []struct{ method, path, body string }{{"POST", post, `{"password":"heron"}`}, {"GET", ask, ""}} {
		r := e.as(e.Alex, c.method, c.path, strings.NewReader(c.body))
		r.Header.Del("Cookie")
		if rec := serve(e.H, r); rec.Code != http.StatusUnauthorized {
			t.Errorf("signed out, %s %s: %d", c.method, c.path, rec.Code)
		}
		if rec := e.call(viewer, c.method, c.path, strings.NewReader(c.body)); rec.Code != http.StatusForbidden {
			t.Errorf("viewer, %s %s: %d", c.method, c.path, rec.Code)
		}
	}
	if len(u.calls) != 0 {
		t.Fatalf("asked the service: %v", u.calls)
	}
	for path, body := range map[string]string{post: `{"password":"heron"}`, ask: ""} {
		method := "POST"
		if body == "" {
			method = "GET"
		}
		if rec := e.call(e.Sam, method, path, strings.NewReader(body)); rec.Code != http.StatusNotFound {
			t.Errorf("Sam, %s %s: %d %s", method, path, rec.Code, rec.Body)
		}
	}
	want := []string{fmt.Sprintf("try %d by %d", e.AlexDoc, e.Sam), fmt.Sprintf("outcome %s by %d", alexTry, e.Sam)}
	slices.Sort(u.calls)
	slices.Sort(want)
	if !slices.Equal(u.calls, want) {
		t.Errorf("asked %v, want %v", u.calls, want)
	}
}

func TestUnlockShowsTheRefusalInItsWords(t *testing.T) {
	e, u := unlockEnv(t)
	u.err = fmt.Errorf("%w: This paper is no longer locked", store.ErrInvalid)
	rec := e.call(e.Alex, "POST", docPath(e.AlexDoc, "/unlock"), strings.NewReader(`{"password":"heron"}`))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"This paper is no longer locked"`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestUnlockPasswordIsNeverAnsweredOrLogged(t *testing.T) {
	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })
	e, u := unlockEnv(t)
	e.D.SecLog = seclog.New(e.DB)
	path := docPath(e.AlexDoc, "/unlock")
	post := func(want int, path, body string) {
		t.Helper()
		rec := e.call(e.Alex, "POST", path, strings.NewReader(body))
		if rec.Code != want {
			t.Errorf("%.60s: %d %s, want %d", body, rec.Code, rec.Body, want)
		}
		if strings.Contains(rec.Body.String(), "heron") {
			t.Errorf("answered with the password: %s", rec.Body)
		}
	}
	password := func(n int) string { return `{"password":"` + strings.Repeat("heron", 200)[:n] + `"}` }
	post(http.StatusOK, path, password(1000))
	post(http.StatusBadRequest, path, `{"password":"heron"`)
	post(http.StatusBadRequest, path, `{"password":"heron","again":true}`)
	post(http.StatusBadRequest, path+"?password=heron", "")
	u.calls = nil
	post(http.StatusBadRequest, path, `{"password":"`+strings.Repeat("heron", 200)+`x"}`)
	if len(u.calls) != 0 {
		t.Errorf("tried a password of 1,001 bytes: %v", u.calls)
	}
	u.err = errors.New("disk on fire")
	post(http.StatusInternalServerError, path, `{"password":"heron"}`)
	if !strings.Contains(logged.String(), "disk on fire") {
		t.Fatalf("the failure was not logged: %q", logged.String())
	}
	var written int
	if err := e.DB.R.QueryRow(`SELECT count(*) FROM security_log WHERE detail LIKE '%heron%'`).Scan(&written); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logged.String(), "heron") || written != 0 {
		t.Errorf("the password was logged: %d in the security log, %s", written, logged.String())
	}
}

func TestUnlockWithoutAServiceIsNotThere(t *testing.T) {
	e := newDocsEnv(t)
	for method, path := range map[string]string{"POST": docPath(e.AlexDoc, "/unlock"), "GET": "/api/unlocks/" + alexTry} {
		if rec := e.call(e.Alex, method, path, strings.NewReader(`{"password":"heron"}`)); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
	}
}
