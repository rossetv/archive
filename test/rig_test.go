// Package test holds the end-to-end checks: the real wired app on a temporary
// data folder, driven through its HTTP handler, its mailbox and its AI client,
// with a fake AI provider and an in-process IMAP server standing in for the
// outside world.
package test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

const publicURL = "https://archive.example.com"

// fakeAI answers the OpenAI endpoints the way the real ones do and counts what
// it was asked, so a test can say what was sent to the provider.
type fakeAI struct {
	mu        sync.Mutex
	status    int           // when not 0, every request answers with it
	gate      chan struct{} // when set, classify requests wait until it is closed
	ocrImages int           // page images sent for reading
	classify  int           // classify calls made
	inputs    []string      // the input of each classify call
	filing    func(input string) map[string]any
	requests  int
}

func (f *fakeAI) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Input json.RawMessage `json:"input"`
	}
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.requests++
	status, gate, filing := f.status, f.gate, f.filing
	f.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if r.URL.Path == "/v1/embeddings" {
		var in []string
		_ = json.Unmarshal(body.Input, &in)
		data := make([]map[string]any, len(in))
		for i := range in {
			v := make([]float32, limits.EmbedDims)
			v[i%limits.EmbedDims] = 1
			data[i] = map[string]any{"index": i, "embedding": v}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": 1}})
		return
	}
	input := string(raw) // the instructions and the input both
	var answer any
	if images := strings.Count(string(body.Input), "input_image"); images > 0 {
		f.mu.Lock()
		f.ocrImages += images
		f.mu.Unlock()
		pages := make([]map[string]any, images)
		for i := range pages {
			pages[i] = map[string]any{"page": i + 1, "text": "Dear Sam, your boiler service from Acme Energy is booked for Friday."}
		}
		answer = map[string]any{"pages": pages}
	} else {
		f.mu.Lock()
		f.classify++
		f.inputs = append(f.inputs, input)
		f.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		answer = defaultFiling()
		if filing != nil {
			answer = filing(input)
		}
	}
	text, _ := json.Marshal(answer)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{
		"type": "message", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}})
}

func defaultFiling() map[string]any {
	return map[string]any{
		"title": "Electricity bill", "date": "2026-03-01", "sender": "Acme Energy", "type": "Bill",
		"tags": []string{"utilities"}, "people": []string{"Alex"}, "note": "", "matched_collection_rules": []int64{},
		"confidence": "high", "reason": "", "doubts": []any{},
	}
}

func (f *fakeAI) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeAI) counts() (ocr, classify int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ocrImages, f.classify
}

// rig is one running archive on its own data folder.
type rig struct {
	t    *testing.T
	app  *app.App
	data string
	ai   *fakeAI
	srv  *httptest.Server
	stop func()
}

type rigOpts struct {
	data string // reuse a data folder (a restart); empty makes a new one
	bare bool   // leave the public address and the AI unset, as on a first run
}

// newRig boots the app and runs its workers until the test ends. The public
// address is set and the AI is pointed at the fake, with a key and models.
func newRig(t *testing.T, o ...rigOpts) *rig {
	t.Helper()
	r := &rig{t: t, ai: &fakeAI{}}
	r.data = t.TempDir()
	if len(o) > 0 && o[0].data != "" {
		r.data = o[0].data
	}
	r.srv = httptest.NewServer(http.HandlerFunc(r.ai.handler))
	t.Cleanup(r.srv.Close)
	r.boot()
	ctx := context.Background()
	if len(o) > 0 && o[0].bare {
		return r
	}
	must(t, r.app.Settings.Put(ctx, settings.KeyPublicURL, publicURL))
	if ok, _ := r.app.Secrets.Status(ctx, secrets.OpenAIKey); !ok.Set {
		must(t, r.app.Secrets.Set(ctx, secrets.OpenAIKey, secrets.OpenAIHost, "test-key"))
		choice := settings.AIChoice{Provider: "openai", Model: "fake-model"}
		must(t, r.app.Settings.Put(ctx, settings.KeyAI, settings.AI{OCR: choice, Classify: choice}))
	}
	return r
}

func (r *rig) boot() {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	a, err := app.New(ctx, app.Config{Data: r.data, AIOptions: []ai.Option{ai.WithBaseURL(r.srv.URL)}})
	if err != nil {
		cancel()
		r.t.Fatal(err)
	}
	r.app = a
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	var once sync.Once
	r.stop = func() {
		once.Do(func() {
			cancel()
			<-done
			_ = a.Close()
		})
	}
	r.t.Cleanup(r.stop)
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// person is a user made straight through the auth service, with the group's
// permissions and the collections it sees.
type person struct {
	ID   int64
	P    authz.Principal
	Name string
}

func (r *rig) person(name, email string, perms authz.Perm, all bool, collections ...int64) person {
	r.t.Helper()
	ctx := context.Background()
	id, err := r.app.Auth.CreateUser(ctx, email, name)
	must(r.t, err)
	gid, err := r.app.Auth.CreateGroup(ctx, auth.Group{Name: name + " group", Perms: perms, AllCollections: all, Collections: collections})
	must(r.t, err)
	must(r.t, r.app.Auth.SetUserGroups(ctx, id, []int64{gid}))
	p, err := r.app.Auth.PrincipalFor(ctx, id)
	must(r.t, err)
	return person{ID: id, P: p, Name: name}
}

const (
	everyday = authz.View | authz.Download | authz.Upload | authz.Edit | authz.Trash | authz.Restore
	admin    = everyday | authz.EmptyTrash | authz.ManageSettings | authz.ManageUsers
)

func (r *rig) collection(name string) int64 {
	r.t.Helper()
	res, err := r.app.DB.W.Exec(`INSERT INTO collections (name) VALUES (?)`, name)
	must(r.t, err)
	id, _ := res.LastInsertId()
	return id
}

// resp is one answer from the app.
type resp struct {
	Code   int
	Body   []byte
	Header http.Header
}

func (p *resp) into(t testing.TB, v any) {
	t.Helper()
	if err := json.Unmarshal(p.Body, v); err != nil {
		t.Fatalf("answer %d is not the expected JSON: %v\n%s", p.Code, err, p.Body)
	}
}

func (p *resp) want(t testing.TB, code int) *resp {
	t.Helper()
	if p.Code != code {
		t.Fatalf("status %d, want %d: %s", p.Code, code, p.Body)
	}
	return p
}

// client is a browser: it keeps the cookies the app sets and sends the
// headers a page of Archive's own sends.
type client struct {
	r       *rig
	cookies map[string]string
}

func (r *rig) browser() *client { return &client{r: r, cookies: map[string]string{}} }

// signedIn is a browser holding a fresh session of the person.
func (r *rig) signedIn(u person) *client {
	r.t.Helper()
	tok, err := r.app.Auth.CreateSession(context.Background(), u.ID, auth.KindNormal, "192.0.2.10", "test browser", true)
	must(r.t, err)
	c := r.browser()
	c.cookies["__Host-archive"] = tok
	return c
}

func (c *client) do(method, path string, body any, hdr map[string]string) *resp {
	c.r.t.Helper()
	var rd *bytes.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case []byte:
		rd = bytes.NewReader(b)
	case url.Values:
		rd, ctype = bytes.NewReader([]byte(b.Encode())), "application/x-www-form-urlencoded"
	default:
		j, err := json.Marshal(body)
		must(c.r.t, err)
		rd, ctype = bytes.NewReader(j), "application/json"
	}
	req := httptest.NewRequest(method, publicURL+path, rd)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("X-Archive", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", publicURL)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for k, v := range c.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	rec := httptest.NewRecorder()
	c.r.app.Handler.ServeHTTP(rec, req)
	out := rec.Result()
	for _, ck := range out.Cookies() {
		if ck.MaxAge < 0 {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck.Value
		}
	}
	return &resp{Code: rec.Code, Body: rec.Body.Bytes(), Header: rec.Header()}
}

func (c *client) get(path string) *resp { return c.do("GET", path, nil, nil) }

func (c *client) send(method, path string, body any) *resp { return c.do(method, path, body, nil) }

// poll calls check until it holds, failing with msg after the deadline.
func poll(t testing.TB, msg string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting: %s", msg)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// pdfOf builds a PDF with one page per string; an empty string is a blank page.
func pdfOf(pages ...string) []byte {
	var objs []string
	kids := ""
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, t := range pages {
		kids += fmt.Sprintf("%d 0 R ", 4+2*i)
		body := ""
		if t != "" {
			body = fmt.Sprintf("BT /F1 12 Tf 50 700 Td (%s) Tj ET", t)
		}
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(body), body))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages))
	return buildPDF(objs, "")
}

// lockedPDF declares standard encryption with made-up keys, so it opens only
// with a password nobody has.
func lockedPDF() []byte {
	o := strings.Repeat("0", 64)
	return buildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] >>",
		fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /P -4 /O <%s> /U <%s> >>", o, o),
	}, "/Encrypt 4 0 R /ID [<00112233445566778899aabbccddeeff> <00112233445566778899aabbccddeeff>] ")
}

func buildPDF(objs []string, trailer string) []byte {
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
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R %s>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, trailer, x)
	return b.Bytes()
}

// photo is a small JPEG with no text layer, as a phone's camera would make.
func photo() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 160, 220))
	for y := range 220 {
		for x := range 160 {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 180, 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// mailbox is an in-process IMAP server with one account.
type mailbox struct {
	t    *testing.T
	host string
	port int
}

func newMailbox(t *testing.T) *mailbox {
	t.Helper()
	srv := imapmemserver.New()
	u := imapmemserver.NewUser("bot", "hunter2-example")
	_ = u.Create("INBOX", nil)
	srv.AddUser(u)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	is := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return srv.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}},
		InsecureAuth: true,
	})
	go func() { _ = is.Serve(ln) }()
	t.Cleanup(func() { _ = is.Close() })
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	m := &mailbox{t: t, host: host}
	_, _ = fmt.Sscan(portStr, &m.port)
	return m
}

func (m *mailbox) client() *imapclient.Client {
	m.t.Helper()
	c, err := imapclient.DialInsecure(net.JoinHostPort(m.host, fmt.Sprint(m.port)), nil)
	must(m.t, err)
	m.t.Cleanup(func() { _ = c.Close() })
	must(m.t, c.Login("bot", "hunter2-example").Wait())
	return c
}

func (m *mailbox) deliver(raw []byte) {
	m.t.Helper()
	cmd := m.client().Append("INBOX", int64(len(raw)), nil)
	_, err := cmd.Write(raw)
	must(m.t, err)
	must(m.t, cmd.Close())
	_, err = cmd.Wait()
	must(m.t, err)
}

func (m *mailbox) count(folder string) int {
	m.t.Helper()
	sel, err := m.client().Select(folder, nil).Wait()
	if err != nil {
		return 0
	}
	return int(sel.NumMessages)
}

// forward builds a message with the PDFs attached, as the mail server would hand it over.
func forward(from, to, id, subject string, files map[string][]byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Authentication-Results: mx.example.com; dmarc=pass header.from=example.org\r\n")
	fmt.Fprintf(&b, "From: Alex <%s>\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s>\r\n", from, to, subject, id)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=XX\r\n\r\n")
	b.WriteString("--XX\r\nContent-Type: text/plain\r\n\r\nfor the archive\r\n")
	for name, data := range files {
		fmt.Fprintf(&b, "--XX\r\nContent-Type: application/pdf; name=%q\r\nContent-Disposition: attachment; filename=%q\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n",
			name, name, base64.StdEncoding.EncodeToString(data))
	}
	b.WriteString("--XX--\r\n")
	return b.Bytes()
}

func itoa(n int64) string { return fmt.Sprint(n) }

// upload sends files the way the Library's drop zone does and returns the new document ids.
func (c *client) upload(t testing.TB, files map[string][]byte) []int64 {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for name, data := range files {
		part, err := mw.CreateFormFile("files", name)
		must(t, err)
		_, _ = part.Write(data)
	}
	must(t, mw.Close())
	res := c.do("POST", "/api/documents", body.Bytes(), map[string]string{"Content-Type": mw.FormDataContentType()}).want(t, 200)
	var out api.UploadResponse
	res.into(t, &out)
	var ids []int64
	for _, f := range out.Results {
		ids = append(ids, f.DocumentID)
	}
	return ids
}

// reindex writes a seeded document's search row.
func (r *rig) reindex(id int64, title string) error {
	return r.app.DB.Write(context.Background(), func(tx *sql.Tx) error {
		return search.IndexMeta(context.Background(), tx, id, title, "", nil, "")
	})
}
