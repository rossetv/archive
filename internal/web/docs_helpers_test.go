package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/jobs"
	"github.com/rossetv/archive/internal/mail"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/pipeline"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
)

const fakeNonce = "nonce-1"

// fakeStepUp spends grants the way the passkey service does: once, for the
// user, nonce and action they were issued for.
type fakeStepUp struct {
	mu     sync.Mutex
	grants map[string]string // token -> user:action
	spent  map[string]bool
}

func newFakeStepUp() *fakeStepUp {
	return &fakeStepUp{grants: map[string]string{}, spent: map[string]bool{}}
}

func (f *fakeStepUp) issue(token string, user int64, action string) {
	f.grants[token] = key(user, action)
}

func key(user int64, action string) string {
	b, _ := json.Marshal([]any{user, action})
	return string(b)
}

func (f *fakeStepUp) ConsumeStepUp(_ context.Context, token, nonce string, user int64, action string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if nonce != fakeNonce || f.spent[token] || f.grants[token] != key(user, action) {
		return passkey.ErrGrant
	}
	f.spent[token] = true
	return nil
}

type rerunCall struct {
	ID   int64
	What string
}

type fakeRerun struct {
	calls []rerunCall
	busy  map[int64]bool
}

func (f *fakeRerun) Rerun(_ context.Context, _ authz.Principal, id int64, what string) error {
	f.calls = append(f.calls, rerunCall{id, what})
	if f.busy[id] {
		return pipeline.ErrBusy
	}
	return nil
}

type fakeHeld struct {
	dropped, accepted, allowed, restored []int64
	attachments                          [][]byte
	// givesNothing makes filing held mail file nothing and keep the message.
	givesNothing bool
	// infected makes allowing refuse the message for a virus.
	infected bool
}

func (f *fakeHeld) ListHeld(context.Context) ([]mail.Held, error) {
	return []mail.Held{{ID: 7, From: "bills@example.com", Subject: "Statement", ReceivedAt: time.Unix(1_700_000_000, 0), Files: 2}}, nil
}

// noSuchUser is the id the fake held mail refuses, as the real service does for an unknown user.
const noSuchUser = 9999

func (f *fakeHeld) AcceptHeld(_ context.Context, id, userID int64) (int, bool, error) {
	if userID == noSuchUser {
		return 0, false, mail.ErrNoUser
	}
	f.accepted = append(f.accepted, id)
	if f.givesNothing {
		return 0, true, nil
	}
	return 1, false, nil
}

func (f *fakeHeld) DropHeld(_ context.Context, id, _ int64) error {
	f.dropped = append(f.dropped, id)
	return nil
}

func (f *fakeHeld) UndropHeld(_ context.Context, id int64) error {
	f.restored = append(f.restored, id)
	return nil
}

func (f *fakeHeld) HeldFiles(context.Context, int64) ([]mail.HeldFile, error) {
	return []mail.HeldFile{{Name: "statement.pdf", Size: 9}}, nil
}

func (f *fakeHeld) HeldText(_ context.Context, id int64) (string, bool, error) {
	if id != 7 {
		return "", false, mail.ErrUnreadable
	}
	return "<b>Dear Alex</b>", true, nil
}

func (f *fakeHeld) HeldAttachment(_ context.Context, _ int64, n int) ([]byte, error) {
	if n >= len(f.attachments) {
		return nil, mail.ErrNotFound
	}
	return f.attachments[n], nil
}

// newTestDocs builds Docs over the fixture's database with files under dir.
func newTestDocs(f *sweepFixture, dir string) (*Docs, *fakeStepUp, *fakeRerun, *fakeHeld) {
	fs := files.New(dir)
	fs.InUse = func(sha string) (bool, error) { return store.FileInUse(context.Background(), f.DB.R, sha) }
	heavy := imaging.NewHeavy()
	su, rr, held := newFakeStepUp(), &fakeRerun{}, &fakeHeld{}
	return &Docs{
		Store: store.New(f.DB), DB: f.DB, Files: fs, PDF: pdf.New(pdf.WithHeavy(heavy)), Heavy: heavy,
		Ingest:     &ingest.Service{DB: f.DB, Files: fs, Queue: jobs.NewQueue(f.DB), Now: time.Now, IndexMeta: search.IndexMeta},
		Taxonomy:   &taxonomy.Service{DB: f.DB, Now: time.Now},
		Attributes: &attrchange.Service{DB: f.DB, Now: time.Now},
		StepUp:     su, Rerun: rr, Mail: held,
	}, su, rr, held
}

// docsSweepAreas is what the scope sweep registers for the library, document,
// bulk, upload, values, activity and Trash areas.
func docsSweepAreas(f *sweepFixture) Areas {
	d, _, _, _ := newTestDocs(f, filepath.Join(os.TempDir(), "archive-sweep-unused"))
	return d.Areas()
}

// docsEnv is the fixture served by the docs routes, with a third user, Robin,
// who sees Alex's collection and may empty the Trash.
type docsEnv struct {
	*sweepFixture
	D      *Docs
	H      http.Handler
	Step   *fakeStepUp
	Rerun  *fakeRerun
	Held   *fakeHeld
	Dir    string
	Robin  int64
	robinC *http.Cookie
	// viewerID and viewerC are set by a test that asks for one.
	viewerID int64
	viewerC  *http.Cookie
}

func newDocsEnv(t *testing.T) *docsEnv {
	t.Helper()
	f := newSweepFixture(t)
	e := &docsEnv{sweepFixture: f, Dir: t.TempDir()}
	e.D, e.Step, e.Rerun, e.Held = newTestDocs(f, e.Dir)
	e.H = newSweepServer(f, Routes(e.D.Areas()))
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE collections SET is_default = 1 WHERE id = ?`, f.AlexCol)
		return err
	}))
	var err error
	e.Robin, err = f.Auth.CreateUser(ctx, "robin@example.com", "Robin")
	must(err)
	gid, err := f.Auth.CreateGroup(ctx, auth.Group{Name: "Robin group", Collections: []int64{f.AlexCol},
		Perms: authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash | authz.Restore | authz.EmptyTrash})
	must(err)
	must(f.Auth.SetUserGroups(ctx, e.Robin, []int64{gid}))
	tok, err := f.Auth.CreateSession(ctx, e.Robin, auth.KindNormal, "192.0.2.1", "test", false)
	must(err)
	e.robinC = &http.Cookie{Name: SessionCookie, Value: tok}
	return e
}

// call serves one request as user (f.Alex, f.Sam or e.Robin).
func (e *docsEnv) call(user int64, method, path string, body io.Reader, hdr ...string) *httptest.ResponseRecorder {
	r := e.as(user, method, path, body)
	if user == e.Robin {
		r.Header.Del("Cookie")
		r.AddCookie(e.robinC)
	}
	if e.viewerC != nil && user == e.viewerID {
		r.Header.Del("Cookie")
		r.AddCookie(e.viewerC)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
		if hdr[i] == StepupHeader {
			r.AddCookie(&http.Cookie{Name: StepupCookie, Value: fakeNonce})
		}
	}
	rec := httptest.NewRecorder()
	e.H.ServeHTTP(rec, r)
	return rec
}

func (e *docsEnv) json(user int64, method, path string, v any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(v)
	return e.call(user, method, path, bytes.NewReader(b), "Content-Type", "application/json")
}

// stepUp issues a grant for action to user and returns the headers that spend it.
func (e *docsEnv) stepUp(user int64, token, action string) []string {
	e.Step.issue(token, user, action)
	return []string{StepupHeader, token}
}

func (e *docsEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	ctx := context.Background()
	if err := e.DB.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, q, args...); return err }); err != nil {
		t.Fatal(err)
	}
}

func decodeInto[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return v
}

// multipartBody builds a form with one "files" part per name/content pair.
func multipartBody(parts ...[2]string) (io.Reader, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		w, _ := mw.CreateFormFile("files", p[0])
		_, _ = w.Write([]byte(p[1]))
	}
	_ = mw.Close()
	return &buf, mw.FormDataContentType()
}
