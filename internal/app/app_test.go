package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/seclog"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/store"
	"github.com/rossetv/archive/internal/uploadlink"
)

// fakeAIServer answers the classify call of the OpenAI Responses API with a
// fixed filing, as the real one would.
func fakeAIServer(t *testing.T) *httptest.Server {
	t.Helper()
	answer, _ := json.Marshal(map[string]any{
		"title": "Electricity bill", "date": "2024-03-01", "sender": "Acme Energy", "type": "Bill",
		"tags": []string{"utilities"}, "people": []string{"Alex"}, "note": "", "matched_collection_rules": []int64{},
		"confidence": "high", "reason": "",
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
			"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(answer)}}}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// textPDF is a one-page PDF showing text, with a correct xref table.
func textPDF(text string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 5 0 R /Resources << /Font << /F1 3 0 R >> >> >>",
	}
	body := fmt.Sprintf("BT /F1 18 Tf 50 700 Td (%s) Tj ET", text)
	objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(body), body))
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

type fixture struct {
	app       *App
	data      string
	alex, sam authz.Principal
}

func newFixture(t *testing.T, opts ...func(*Config)) *fixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	srv := fakeAIServer(t)
	data := t.TempDir()
	cfg := Config{Data: data, AIOptions: []ai.Option{ai.WithBaseURL(srv.URL)}}
	for _, o := range opts {
		o(&cfg)
	}
	a, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = a.Close()
	})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(a.Secrets.Set(ctx, secrets.OpenAIKey, secrets.OpenAIHost, "test-key"))
	choice := settings.AIChoice{Provider: "openai", Model: "fake-model"}
	must(a.Settings.Put(ctx, settings.KeyAI, settings.AI{OCR: choice, Classify: choice}))

	f := &fixture{app: a, data: data}
	perms := authz.View | authz.Download | authz.Upload | authz.Edit
	for _, u := range []struct {
		email string
		all   bool
		p     *authz.Principal
	}{{"alex@example.com", true, &f.alex}, {"sam@example.com", false, &f.sam}} {
		id, err := a.Auth.CreateUser(ctx, u.email, "")
		must(err)
		g := auth.Group{Name: u.email, Perms: perms, AllCollections: u.all}
		if u.all {
			g.Perms |= authz.ManageSettings | authz.ManageUsers | authz.EmptyTrash
		}
		if !u.all {
			res, err := a.DB.W.ExecContext(ctx, `INSERT INTO collections (name) VALUES ('Sam only')`)
			must(err)
			cid, _ := res.LastInsertId()
			g.Collections = []int64{cid}
		}
		gid, err := a.Auth.CreateGroup(ctx, g)
		must(err)
		must(a.Auth.SetUserGroups(ctx, id, []int64{gid}))
		*u.p, err = a.Auth.PrincipalFor(ctx, id)
		must(err)
	}
	return f
}

func (f *fixture) upload(t *testing.T, name string, pdf []byte) int64 {
	t.Helper()
	res, err := f.app.Ingest.Ingest(context.Background(), f.alex, ingest.Input{Reader: bytes.NewReader(pdf), Filename: name, Source: "upload"})
	if err != nil {
		t.Fatal(err)
	}
	return res.DocumentID
}

// settled waits until the document has left processing.
func (f *fixture) settled(t *testing.T, p authz.Principal, id int64) string {
	t.Helper()
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		d, err := f.app.Store.Get(context.Background(), p, id)
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "processing" {
			return d.Status
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("document still processing")
	return ""
}

func (f *fixture) ids(t *testing.T, p authz.Principal, q string) []int64 {
	t.Helper()
	sort := query.SortNewest
	if q != "" {
		sort = query.SortBest
	}
	r, err := f.app.Store.List(context.Background(), p, query.Filter{Q: q}, sort, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []int64
	for _, d := range r.Documents {
		out = append(out, d.ID)
	}
	return out
}

func TestUploadedPDFIsExtractedAndOnlyItsOwnerFindsIt(t *testing.T) {
	f := newFixture(t)
	id := f.upload(t, "scan0001.pdf", textPDF("Invoice from Acme Energy for the quarter"))

	if st := f.settled(t, f.alex, id); st != "ready" {
		t.Fatalf("status = %s", st)
	}
	if got := f.ids(t, f.alex, ""); len(got) != 1 || got[0] != id {
		t.Fatalf("owner list = %v", got)
	}
	// Page text only reaches the index through the extract job.
	if got := f.ids(t, f.alex, "quarter"); len(got) != 1 || got[0] != id {
		t.Fatalf("owner search = %v", got)
	}
	// The sender is only known once the classify job has run against the fake AI.
	if got := f.ids(t, f.alex, "Acme"); len(got) != 1 || got[0] != id {
		t.Fatalf("search by classified sender = %v", got)
	}
	txt, err := f.app.Store.PageText(context.Background(), f.alex, id, 1)
	if err != nil || !strings.Contains(txt.Text, "Acme Energy") {
		t.Fatalf("page text = %q, %v", txt.Text, err)
	}

	if got := f.ids(t, f.sam, ""); len(got) != 0 {
		t.Fatalf("other user lists %v", got)
	}
	if got := f.ids(t, f.sam, "quarter"); len(got) != 0 {
		t.Fatalf("other user finds %v", got)
	}
	if _, err := f.app.Store.Get(context.Background(), f.sam, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("other user get: %v", err)
	}
}

func TestReindexPutsSenderAndTagsInTheFirstSearchRow(t *testing.T) {
	f := newFixture(t)
	id := f.upload(t, "a.pdf", textPDF("hello there"))
	f.settled(t, f.alex, id)
	ctx := context.Background()
	err := f.app.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO senders (name) VALUES ('Globex Water')`,
			`INSERT INTO tags (name) VALUES ('plumbing')`,
			fmt.Sprintf(`UPDATE documents SET sender_id = (SELECT id FROM senders WHERE name = 'Globex Water') WHERE id = %d`, id),
			fmt.Sprintf(`INSERT INTO document_tags (document_id, tag_id) SELECT %d, id FROM tags WHERE name = 'plumbing'`, id),
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return store.Reindex(ctx, tx, []int64{id})
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"Globex", "plumbing"} {
		if got := f.ids(t, f.alex, q); len(got) != 1 {
			t.Fatalf("search %q = %v", q, got)
		}
	}
}

func TestHandlerServesHealthAndShell(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/healthz", "/"} {
		rec := httptest.NewRecorder()
		f.app.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", path, rec.Code)
		}
	}
}

func TestMCPWithoutATokenIsChallenged(t *testing.T) {
	f := newFixture(t)
	rec := httptest.NewRecorder()
	f.app.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{}")))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Fatalf("challenge = %q", rec.Header().Get("WWW-Authenticate"))
	}
}

func TestUploadLinkFilesOneDocumentForItsCreator(t *testing.T) {
	f := newFixture(t)
	link, err := f.app.Uploads.Create(context.Background(), f.alex.UserID, uploadlink.Options{})
	if err != nil {
		t.Fatal(err)
	}
	drop := func(token string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		f.app.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/drop/"+token, bytes.NewReader(textPDF("Dropped statement"))))
		return rec
	}
	if rec := drop(link.Token); rec.Code != http.StatusOK {
		t.Fatalf("first drop = %d %s", rec.Code, rec.Body)
	}
	if rec := drop(link.Token); rec.Code != http.StatusNotFound {
		t.Fatalf("second drop = %d, want the link used up", rec.Code)
	}
	if got := f.ids(t, f.alex, ""); len(got) != 1 {
		t.Fatalf("creator lists %v", got)
	}
	if got := f.ids(t, f.sam, ""); len(got) != 0 {
		t.Fatalf("other user lists %v", got)
	}
}

func TestOAuthIsMountedOnlyInDirectMode(t *testing.T) {
	f := newFixture(t)
	get := func() int {
		rec := httptest.NewRecorder()
		f.app.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil))
		return rec.Code
	}
	if code := get(); code == http.StatusNotFound {
		t.Fatalf("direct mode: status %d", code)
	}
	err := f.app.Settings.Put(context.Background(), settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare})
	if err != nil {
		t.Fatal(err)
	}
	if code := get(); code != http.StatusNotFound {
		t.Fatalf("cloudflare mode: status %d, want 404", code)
	}
}

func TestPublicEndpointsAreRateLimited(t *testing.T) {
	f := newFixture(t)
	var last int
	for range publicRatePerMinute + 1 {
		rec := httptest.NewRecorder()
		f.app.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("")))
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("status after the limit = %d", last)
	}
}

func TestRecoverIssuesALinkThatSignsInWhileTheServerRuns(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, err := New(ctx, Config{Data: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	if _, _, err := Recover(ctx, Config{Data: dir}); err == nil {
		t.Fatal("recover with no admin should fail")
	}
	tok, _, err := a.Auth.EnsureSetupLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Auth.CompleteSetup(ctx, tok, "alex@example.com", "Alex"); err != nil {
		t.Fatal(err)
	}

	link, _, err := Recover(ctx, Config{Data: dir, Addr: ":9999"})
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "http://localhost:9999/#/recover/"
	if !strings.HasPrefix(link, prefix) {
		t.Fatalf("link = %q", link)
	}
	entries, _, err := seclog.New(a.DB).List(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	logged := 0
	for _, e := range entries {
		if e.Kind == seclog.RecoveryLink {
			logged++
			if b, _ := json.Marshal(e.Detail); e.Detail["actor"] != "system/CLI" || strings.Contains(string(b), strings.TrimPrefix(link, prefix)) {
				t.Fatalf("detail %v", e.Detail)
			}
		}
	}
	if logged != 1 {
		t.Fatalf("recovery link logged %d times", logged)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/recovery/"+strings.TrimPrefix(link, prefix), nil)
	req.Header.Set("X-Archive", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	a.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Set-Cookie"), "__Host-archive=") {
		t.Fatalf("recovery = %d, cookie %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
	rec = httptest.NewRecorder()
	a.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/recovery/"+strings.TrimPrefix(link, prefix), nil))
	if rec.Code == http.StatusOK {
		t.Fatal("the link worked twice")
	}
}

func TestRecoverBaseOverridesTheLinkAndMustBeAbsoluteHTTP(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, err := New(ctx, Config{Data: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	tok, _, err := a.Auth.EnsureSetupLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Auth.CompleteSetup(ctx, tok, "alex@example.com", "Alex"); err != nil {
		t.Fatal(err)
	}
	link, _, err := Recover(ctx, Config{Data: dir, Base: "https://new.example.com/"})
	if err != nil || !strings.HasPrefix(link, "https://new.example.com/#/recover/") {
		t.Fatalf("link = %q, %v", link, err)
	}
	for _, bad := range []string{"new.example.com", "/relative", "ftp://example.com", "javascript:alert(1)"} {
		if _, _, err := Recover(ctx, Config{Data: dir, Base: bad}); err == nil {
			t.Errorf("base %q accepted", bad)
		}
	}
}

func TestCloudflareModeChecksTheAccessAssertionBeforeTheBearer(t *testing.T) {
	f := newFixture(t)
	var got string
	h := f.app.accessTokenFirst(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
	}))
	call := func() string {
		got = ""
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer clients-own")
		req.Header.Set("Cf-Access-Jwt-Assertion", "access-jwt")
		h.ServeHTTP(httptest.NewRecorder(), req)
		return got
	}
	if g := call(); g != "Bearer clients-own" {
		t.Fatalf("direct mode Authorization = %q", g)
	}
	err := f.app.Settings.Put(context.Background(), settings.KeySignIn, settings.SignIn{Mode: settings.ModeCloudflare})
	if err != nil {
		t.Fatal(err)
	}
	if g := call(); g != "Bearer access-jwt" {
		t.Fatalf("cloudflare mode Authorization = %q", g)
	}
}

func TestRecoverGivesAnAdminFullAccessWhenNobodyHoldsIt(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, err := New(ctx, Config{Data: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	tok, _, err := a.Auth.EnsureSetupLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.Auth.CompleteSetup(ctx, tok, "alex@example.com", "Alex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.W.Exec(`UPDATE groups SET perms = ?, all_collections = 0`, int64(authz.ManageSettings|authz.ManageUsers)); err != nil {
		t.Fatal(err)
	}
	_, restored, err := Recover(ctx, Config{Data: dir})
	if err != nil || !restored {
		t.Fatalf("restored %v, %v", restored, err)
	}
	p, err := a.Auth.PrincipalFor(ctx, id)
	if err != nil || p.Perms != auth.EveryPerm || !p.AllCollections {
		t.Fatalf("principal = %+v %v", p, err)
	}
}

func TestPicturesOfAFileNoDocumentHasAreNotKept(t *testing.T) {
	a, err := New(context.Background(), Config{Data: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	sha := strings.Repeat("a", 64)
	if err := a.Files.CachePage(sha, 1, "", []byte("page")); err != nil {
		t.Fatal(err)
	}
	if f, err := a.Files.OpenCachedPage(sha, 1, ""); err == nil {
		_ = f.Close()
		t.Error("a picture of a file nothing has was cached")
	}
}
