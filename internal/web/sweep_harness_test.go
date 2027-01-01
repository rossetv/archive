package web

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/oauth"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/taxonomy"
)

// sweepCase says how to call one route as the other user and what must not leak.
//
// To cover a new route add a row to the sweep_<area>_test.go of its area:
//
//	{Route: "GET /api/documents/{id}", Call: func(f *sweepFixture) *http.Request {
//		return f.as(f.Sam, "GET", fmt.Sprintf("/api/documents/%d", f.AlexDoc), nil)
//	}}
//
// Call builds a request signed in as Sam aimed at Alex's data. The response
// must have a status in Allow (default: 404) and its body must hold none of
// the fixture's secrets or the row's Leaks. When Missing is set, it builds the
// same call aimed at an id that does not exist, and the two responses must
// match in status and body: a hidden id may not be told from a missing one.
type sweepCase struct {
	Route   string
	Call    func(f *sweepFixture) *http.Request
	Missing func(f *sweepFixture) *http.Request
	Allow   []int
	Leaks   []string
}

// missingID is an id no fixture row has.
const missingID = 987654

// sweepTable is every area's rows.
func sweepTable() []sweepCase {
	var all []sweepCase
	for _, t := range [][]sweepCase{sweepSession, sweepLibrary, sweepDocument, patchByValueID(), sweepBulk, sweepUpload, sweepValues, sweepActivity, sweepTrash, sweepAuth, sweepSettings} {
		all = append(all, t...)
	}
	return all
}

// minSweptRoutes guards against a sweep that registers little and so passes
// without calling much.
const minSweptRoutes = 80

// sweepAreas is the full route set the sweep covers: every area registered.
func sweepAreas(f *sweepFixture) Areas {
	deps := AuthDeps{Auth: f.Auth, Settings: f.Settings, Passkeys: &passkey.Service{DB: f.DB, Auth: f.Auth, PublicURL: f.Settings.PublicURL}}
	unlock := newFakeUnlock(f)
	docs, _, _, _ := newTestDocs(f, filepath.Join(os.TempDir(), "archive-sweep-unused"))
	docs.Unlock = unlock
	a := docs.Areas()
	a.Session = SessionArea(SessionDeps{AuthDeps: deps})
	a.Auth = AuthArea(deps)
	a.Settings = SettingsArea(SettingsDeps{DB: f.DB, Auth: f.Auth, Store: f.Settings, Taxonomy: &taxonomy.Service{DB: f.DB}, OAuth: &oauth.Server{DB: f.DB}, Unlock: unlock})
	return a
}

// sweepFixture holds two users in two collections, each with a document.
type sweepFixture struct {
	DB                    *db.DB
	Auth                  *auth.Service
	Settings              *settings.Store
	Alex, Sam             int64
	AlexDoc, SamDoc       int64
	AlexCol, SamCol       int64
	AlexCookie, SamCookie *http.Cookie
	// Secrets are strings only Alex may see.
	Secrets []string
}

const (
	alexTitle = "Alex private energy bill"
	alexCol   = "Alex household"
)

func newSweepFixture(t *testing.T) *sweepFixture {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	f := &sweepFixture{DB: d, Auth: &auth.Service{DB: d, Sealer: authTestSealer{}}, Settings: settings.New(d), Secrets: []string{alexTitle, alexCol, "alex@example.com"}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	perms := authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash | authz.Restore
	user := func(email, name, col string, perms authz.Perm) (uid, cid int64) {
		must(d.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `INSERT INTO collections (name) VALUES (?)`, col)
			if err != nil {
				return err
			}
			cid, _ = res.LastInsertId()
			return nil
		}))
		var err error
		uid, err = f.Auth.CreateUser(ctx, email, name)
		must(err)
		gid, err := f.Auth.CreateGroup(ctx, auth.Group{Name: name + " group", Perms: perms, Collections: []int64{cid}})
		must(err)
		must(f.Auth.SetUserGroups(ctx, uid, []int64{gid}))
		return uid, cid
	}
	f.Alex, f.AlexCol = user("alex@example.com", "Alex", alexCol, perms|authz.ManageSettings|authz.ManageUsers)
	f.Sam, f.SamCol = user("sam@example.com", "Sam", "Sam household", perms)
	doc := func(owner, col int64, title, sha string) int64 {
		var id int64
		must(d.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
				VALUES (?, ?, ?, 'ready', 'bill.pdf', 'application/pdf', ?, 'upload', 1, 1)`, col, owner, title, strings.Repeat(sha, 64))
			if err != nil {
				return err
			}
			id, _ = res.LastInsertId()
			return nil
		}))
		return id
	}
	f.AlexDoc = doc(f.Alex, f.AlexCol, alexTitle, "a")
	f.SamDoc = doc(f.Sam, f.SamCol, "Sam water bill", "b")
	cookie := func(uid int64) *http.Cookie {
		tok, err := f.Auth.CreateSession(ctx, uid, auth.KindNormal, "192.0.2.1", "test", false)
		must(err)
		return &http.Cookie{Name: SessionCookie, Value: tok}
	}
	f.AlexCookie, f.SamCookie = cookie(f.Alex), cookie(f.Sam)
	return f
}

// seedValues gives Alex's document a sender, type, person and tag only he may
// learn of, and search rows, so the routes that list or search them are exercised.
func (f *sweepFixture) seedValues(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	connectClaude(t, f, f.Alex)
	// Alex's document carries a sender, type and tag only he may learn of, and search rows.
	must(f.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO senders (id, name) VALUES (9001, 'Acme Energy')`, `INSERT INTO types (id, name) VALUES (9001, 'Alex Statement')`,
			`INSERT INTO tags (id, name) VALUES (9001, 'alex-only')`, `INSERT INTO people (id, name) VALUES (9001, 'Alex Person')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET sender_id = 9001, type_id = 9001 WHERE id = ?`, f.AlexDoc); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO document_people VALUES (?, 9001)`, f.AlexDoc); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO document_tags VALUES (?, 9001)`, f.AlexDoc); err != nil {
			return err
		}
		if err := search.IndexMeta(ctx, tx, f.AlexDoc, alexTitle, "Acme Energy", []string{"alex-only"}, "bill"); err != nil {
			return err
		}
		return search.IndexPages(ctx, tx, f.AlexDoc, []search.PageText{{Page: 1, Text: "energy bill"}})
	}))
	// The same for an added attribute: an account on Alex's document, and an
	// attribute limited to Alex's collection.
	must(f.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			// Sender's ready-made line names the stand-in that is secret here.
			`UPDATE attributes SET line = 'Who it is from' WHERE key = 'sender'`,
			`UPDATE attributes SET enabled = 1 WHERE key = 'account'`,
			`INSERT INTO attribute_values (id, attribute_id, name) SELECT 9001, id, 'Alex Holdings' FROM attributes WHERE key = 'account'`,
			`INSERT INTO attribute_ids (attribute_id, value_id, shown, norm) SELECT id, 9001, '9999 8888', '99998888' FROM attributes WHERE key = 'account'`,
			`INSERT INTO document_values (document_id, attribute_id, value_id, one, printed) SELECT ` + strconv.FormatInt(f.AlexDoc, 10) + `, id, 9001, 1, '9999 8888' FROM attributes WHERE key = 'account'`,
			`INSERT INTO attributes (key, name, kind, rule, everywhere, position, made_at) VALUES ('a901', 'Alex Secret Thing', 'text', 'Hidden.', 0, 99, 1)`,
			`INSERT INTO attribute_collections SELECT id, ` + strconv.FormatInt(f.AlexCol, 10) + ` FROM attributes WHERE key = 'a901'`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		return nil
	}))
	f.Secrets = append(f.Secrets, "Acme Energy", "Alex Statement", "alex-only", "Alex Person", "Alex Holdings", "9999 8888", "Alex Secret Thing")
}

// as builds a same-origin request signed in as the user with that cookie
// owner (f.Alex or f.Sam).
func (f *sweepFixture) as(user int64, method, path string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, path, body)
	r.Header.Set(CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Origin", "https://archive.example.com")
	if user == f.Alex {
		r.AddCookie(f.AlexCookie)
	} else {
		r.AddCookie(f.SamCookie)
	}
	return r
}

// uncovered lists registered routes with no row, and rows naming no route.
func uncovered(routes []Route, table []sweepCase) (missing, stale []string) {
	have := map[string]bool{}
	for _, rt := range routes {
		have[rt.Key()] = true
	}
	seen := map[string]bool{}
	for _, c := range table {
		seen[c.Route] = true
		if !have[c.Route] {
			stale = append(stale, c.Route)
		}
	}
	for _, rt := range routes {
		if !seen[rt.Key()] {
			missing = append(missing, rt.Key())
		}
	}
	return missing, stale
}

// runSweep calls every row against h and lists what went wrong.
func runSweep(f *sweepFixture, h http.Handler, table []sweepCase) []string {
	var bad []string
	for _, c := range table {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, c.Call(f))
		allow := c.Allow
		if len(allow) == 0 {
			allow = []int{http.StatusNotFound}
		}
		if !slices.Contains(allow, rec.Code) {
			bad = append(bad, fmt.Sprintf("%s: status %d, want one of %v", c.Route, rec.Code, allow))
		}
		body := rec.Body.String()
		if c.Missing != nil {
			mrec := httptest.NewRecorder()
			h.ServeHTTP(mrec, c.Missing(f))
			if mrec.Code != rec.Code || mrec.Body.String() != body {
				bad = append(bad, fmt.Sprintf("%s: a hidden id answers %d %q, a missing id %d %q", c.Route, rec.Code, body, mrec.Code, mrec.Body.String()))
			}
		}
		for _, s := range append(slices.Clone(f.Secrets), c.Leaks...) {
			if strings.Contains(body, s) {
				bad = append(bad, fmt.Sprintf("%s: response leaks %q", c.Route, s))
			}
		}
	}
	return bad
}

func newSweepServer(f *sweepFixture, reg *Registry) http.Handler {
	return New(Deps{Auth: f.Auth, Settings: f.Settings, Verifier: noVerifier{}, Static: testShell()}, reg)
}

func TestEveryRouteHasASweepRow(t *testing.T) {
	f := newSweepFixture(t)
	routes := Routes(sweepAreas(f)).Routes()
	if len(routes) < minSweptRoutes {
		t.Fatalf("only %d routes registered, want at least %d", len(routes), minSweptRoutes)
	}
	missing, stale := uncovered(routes, sweepTable())
	if len(missing) > 0 || len(stale) > 0 {
		t.Fatalf("routes without a sweep row: %v; rows without a route: %v", missing, stale)
	}
}

func TestScopeSweep(t *testing.T) {
	f := newSweepFixture(t)
	f.seedValues(t)
	if n := len(sweepTable()); n < minSweptRoutes {
		t.Fatalf("only %d rows, want at least %d", n, minSweptRoutes)
	}
	if bad := runSweep(f, newSweepServer(f, Routes(sweepAreas(f))), sweepTable()); len(bad) > 0 {
		t.Fatal(strings.Join(bad, "\n"))
	}
}
