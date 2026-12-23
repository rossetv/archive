package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/auth/passkey"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/mcp"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/taxonomy"
	"github.com/rossetv/archive/internal/uploadlink"
	"github.com/rossetv/archive/internal/web"
)

type actsAs struct{ p authz.Principal }

func (a actsAs) Verify(context.Context, string) (authz.Principal, error) { return a.p, nil }
func (actsAs) Challenge(context.Context) string                          { return "Bearer" }

type anyBearer struct{}

func (anyBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer x")
	return http.DefaultTransport.RoundTrip(r)
}

type plainSealer struct{}

func (plainSealer) Seal(_ string, p []byte) ([]byte, error) { return p, nil }
func (plainSealer) Open(_ string, c []byte) ([]byte, error) { return c, nil }

func TestClaudesUndoOfATrashingAsksAgainOnceSomebodyHasJoined(t *testing.T) {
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
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := d.W.Exec(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	home := exec(`INSERT INTO collections (name) VALUES ('Home')`)
	alex, err := users.CreateUser(ctx, "alex@example.com", "Alex")
	if err != nil {
		t.Fatal(err)
	}
	family, err := users.CreateGroup(ctx, auth.Group{Name: "Family", Perms: authz.View, Collections: []int64{home}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i := range 11 {
		ids = append(ids, exec(`INSERT INTO documents (collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
			VALUES (?, ?, 'Payslip', 'ready', 'p.pdf', 'application/pdf', ?, 'upload', 1, 1)`, home, alex, fmt.Sprintf("%064d", i)))
	}
	token, err := users.IssueInvite(ctx, "robin@example.com", []int64{family}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mcp.New(mcp.Deps{DB: d, Store: store.New(d), Taxonomy: &taxonomy.Service{DB: d}, Uploads: &uploadlink.Service{DB: d},
		Verifier: actsAs{authz.Principal{UserID: alex, Collections: []int64{home}, Perms: authz.View | authz.Trash | authz.Restore}}}))
	t.Cleanup(srv.Close)
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx,
		&sdk.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: anyBearer{}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	call := func(tool string, args any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*sdk.TextContent).Text, res.IsError
	}

	text, isErr := call("bulk_edit", map[string]any{"ids": ids, "op": "trash"})
	var trashed struct{ Batch string }
	if err := json.Unmarshal([]byte(text), &trashed); err != nil || isErr {
		t.Fatal(text)
	}
	r := httptest.NewRequest("POST", "/api/invites/"+token+"/accept", strings.NewReader(`{"method":"password","password":"correct horse battery"}`))
	r.Header.Set(web.CSRFHeader, "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	if app.ServeHTTP(rec, r); rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if text, isErr = call("undo", map[string]any{"batch": trashed.Batch}); !isErr || !strings.Contains(text, "in Archive now") {
		t.Errorf("undone without a question: %s", text)
	}

	entries, _, err := log.List(ctx, 0, 10)
	if err != nil || len(entries) != 2 || entries[0].Kind != seclog.SignIn || entries[1].Kind != seclog.UserChanged || entries[1].Detail["action"] != "joined" {
		t.Errorf("the log holds %+v, %v", entries, err)
	}
}
