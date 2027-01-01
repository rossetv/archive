//go:build dev

package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

// The test binary doubles as the program, so the run below needs no build.
func TestMain(m *testing.M) {
	if os.Getenv("STANDIN_RUN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

type running struct {
	t      *testing.T
	ctx    context.Context
	cmd    *exec.Cmd
	client *http.Client
	data   string
	info   struct {
		URL, Control string
		Alex         struct{ Email, Password, Session string }
	}
}

// start runs the program on data until it says it is ready.
func start(t *testing.T, data string, args ...string) *running {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-data", data, "-port", "0", "-docs", "0"}, args...)...)
	cmd.Env = append(os.Environ(), "STANDIN_RUN=1")
	cmd.Stderr = os.Stderr
	// Asked to stop, not killed: killed, it leaves its PDF helper behind, which goes on
	// writing to data while the test removes it.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 20 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); !strings.HasPrefix(line, "ready http") {
		t.Fatalf("first line = %q %v", line, err)
	}
	// No proxy, and none of the default transport: the wall test replaces that.
	// The certificate of -tls is made up on the spot.
	s := &running{t: t, ctx: ctx, cmd: cmd, data: data, client: &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}}
	b, err := os.ReadFile(filepath.Join(data, "standin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &s.info); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *running) stop() {
	s.t.Helper()
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		s.t.Fatal(err)
	}
	if err := s.cmd.Wait(); err != nil {
		s.t.Fatal("after SIGTERM: ", err)
	}
}

// send makes a request as alex and requires a 200 that arrives whole.
func (s *running) send(method, url, body string, out any) []byte {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.ctx, method, url, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Cookie", "__Host-archive="+s.info.Alex.Session)
	req.Header.Set("X-Archive", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 {
		s.t.Fatalf("%s: %d, %d bytes of %d, %v: %.200s", req.URL.Path, res.StatusCode, len(b), res.ContentLength, err, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			s.t.Fatalf("%s: %v: %.200s", req.URL.Path, err, b)
		}
	}
	return b
}

type documents struct {
	Total     int
	Documents []struct {
		ID        int64
		SizeBytes int `json:"size_bytes"`
	}
}

func (s *running) documents() (d documents) {
	s.t.Helper()
	s.send("GET", s.info.URL+"/api/documents", "", &d)
	return d
}

func TestSignsInWithTheSessionItHandsOutAndStopsOnSIGTERM(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir())
	if d := s.documents(); d.Total == 0 {
		t.Fatal("no documents")
	}
	req, _ := http.NewRequestWithContext(s.ctx, "PUT", s.info.URL+"/api/settings/mail", strings.NewReader(`{"server":"192.0.2.1","port":143}`))
	req.Header.Set("Cookie", "__Host-archive="+s.info.Alex.Session)
	req.Header.Set("X-Archive", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != 400 || !strings.Contains(string(body), "no internet") {
		t.Fatalf("a mail server elsewhere: %d %s %v", res.StatusCode, body, err)
	}
	s.stop()
}

func TestSignsTheSamePersonInAgainAtOnce(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir())
	for range 2 {
		var code struct{ Code string }
		s.send("POST", s.info.Control+"/totp", `{"user":"alex"}`, &code)
		var ticket struct{ Ticket string }
		s.send("POST", s.info.URL+"/api/login/password", fmt.Sprintf(`{"email":%q,"password":%q}`, s.info.Alex.Email, s.info.Alex.Password), &ticket)
		s.send("POST", s.info.URL+"/api/login/code", fmt.Sprintf(`{"ticket":%q,"code":%q}`, ticket.Ticket, code.Code), nil)
	}
}

func TestDownloadsArriveWholeOverHTTPAndTLS(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), "-tls")
	// standin.json names the https address; the plain one is a port below.
	u, err := url.Parse(s.info.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{s.info.URL, fmt.Sprintf("http://localhost:%d", port-1)} {
		var d documents
		s.send("GET", base+"/api/documents", "", &d)
		doc := d.Documents[0]
		got := s.send("GET", fmt.Sprintf("%s/api/documents/%d/download", base, doc.ID), "", nil)
		if doc.SizeBytes <= 512 || len(got) != doc.SizeBytes {
			t.Errorf("%s: %d bytes of %d", base, len(got), doc.SizeBytes)
		}
	}
}

func TestMailStillArrivesAfterARestart(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	arrive := func(s *running) {
		t.Helper()
		want := s.documents().Total + 1
		s.send("POST", s.info.Control+"/mail", `{}`, nil)
		for deadline := time.Now().Add(20 * time.Second); s.documents().Total != want; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("documents = %d, want %d", s.documents().Total, want)
			}
		}
	}
	s := start(t, data)
	arrive(s)
	before := s.documents().Total
	s.stop()
	s = start(t, data)
	if got := s.documents().Total; got != before {
		t.Fatalf("documents after the restart = %d, want %d", got, before)
	}
	arrive(s)
}

func TestAnEmailThroughTheFakeAmazonIsFiledAndConfirmed(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir())
	var info struct {
		SES  map[string]any
		SMTP map[string]any
	}
	b, err := os.ReadFile(filepath.Join(s.data, "standin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}
	body := func(v map[string]any, more map[string]any) string {
		maps.Copy(v, more)
		out, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	var page struct {
		Senders []struct {
			Address string
			User    struct{ ID int64 }
		}
	}
	s.send("GET", s.info.URL+"/api/settings/mail", "", &page)
	inbox := body(info.SES, map[string]any{"kind": "ses", "require_authenticated_sender": true,
		"senders": []map[string]any{{"address": page.Senders[0].Address, "user_id": page.Senders[0].User.ID}}})
	s.send("PUT", s.info.URL+"/api/settings/mail", inbox, nil)
	sending := body(info.SMTP, map[string]any{"on": true})
	s.send("PUT", s.info.URL+"/api/settings/confirmations", sending, nil)
	var tested struct {
		OK      bool
		Message string
	}
	s.send("POST", s.info.URL+"/api/settings/confirmations/test", "", &tested)
	if !tested.OK {
		t.Fatalf("test email: %+v", tested)
	}
	s.send("POST", s.info.URL+"/api/settings/mail/test", "", &tested)
	if !tested.OK {
		t.Fatalf("test connection: %+v", tested)
	}
	type email struct{ Subject, Text string }
	sent := func(n int) []email {
		t.Helper()
		var out []email
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			s.send("GET", s.info.Control+"/sent", "", &out)
			if len(out) >= n {
				return out
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d emails sent, want %d: %+v", len(out), n, out)
			}
			s.send("POST", s.info.Control+"/retry", `{}`, nil)
		}
	}
	s.send("POST", s.info.Control+"/mail", `{"files":["text-pdf","text-pdf","locked"]}`, nil)
	if got := sent(2)[1]; got.Subject != "Filed 2 of 3: one file waits for its password" {
		t.Errorf("partly filed: %q\n%s", got.Subject, got.Text)
	}
	s.send("POST", s.info.Control+"/mail", `{"again":true}`, nil)
	if got := sent(3)[2]; !strings.Contains(got.Text, "Already in Archive") {
		t.Errorf("sent again: %q\n%s", got.Subject, got.Text)
	}
	s.send("POST", s.info.Control+"/mail", `{"attachment":"word"}`, nil)
	if got := sent(4)[3]; !strings.HasPrefix(got.Subject, "Nothing filed") {
		t.Errorf("a Word file: %q\n%s", got.Subject, got.Text)
	}
}

func TestAMailServerSavedInTheFolderIsNotDialled(t *testing.T) {
	// The path without macOS's sandbox, which would hide the dial.
	t.Setenv("STANDIN_SANDBOXED", "1")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dialled := make(chan struct{}, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
			dialled <- struct{}{}
		}
	}()
	// Not loopback by its address, though a dial to it lands on the listener.
	const elsewhere = "0.0.0.0"
	data := t.TempDir()
	a, err := app.New(t.Context(), app.Config{Data: data})
	if err != nil {
		t.Fatal(err)
	}
	err = errors.Join(
		a.Settings.Put(t.Context(), settings.KeyMail, settings.Mail{Host: elsewhere, Port: ln.Addr().(*net.TCPAddr).Port, Security: "none", AcceptAddresses: []string{mailTo}}),
		a.Secrets.Set(t.Context(), secrets.MailPassword, elsewhere, "made-up"),
		a.Close())
	if err != nil {
		t.Fatal(err)
	}
	s := start(t, data, "-empty")
	s.send("POST", s.info.Control+"/mail", `{}`, nil) // asks for a check now, as well as the one at start
	select {
	case <-dialled:
		t.Fatal("the saved mail server was dialled")
	case <-time.After(time.Second):
	}
	s.stop()
}

func TestOnlyTheFakesAnswerOutgoingRequests(t *testing.T) {
	wallOff()
	get := func(c *http.Client, url string) (int, error) {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", url, nil)
		res, err := c.Do(req)
		if err != nil {
			return 0, err
		}
		_ = res.Body.Close()
		return res.StatusCode, nil
	}
	if code, err := get(http.DefaultClient, "https://api.openai.com/v1/models"); code != 200 {
		t.Fatalf("faked host = %d %v", code, err)
	}
	if _, err := get(http.DefaultClient, "https://unknown.example.org/"); err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Errorf("unknown host over https: %v", err)
	}
	if code, err := get(http.DefaultClient, "http://unknown.example.org/"); code != 403 {
		t.Errorf("unknown host over http = %d %v", code, err)
	}
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	if _, err := get(&http.Client{Transport: direct}, "http://192.0.2.1/"); err == nil || !strings.Contains(err.Error(), "no internet") {
		t.Errorf("dial round the proxy: %v", err)
	}
	if _, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", "unknown.example.org:443"); err == nil || !strings.Contains(err.Error(), "no internet") {
		t.Errorf("name lookup round the proxy: %v", err)
	}

	// The mail client dials by itself, so the program's handler refuses to be given another server.
	saved := settings.Mail{Host: "192.0.2.1"}
	app := guardMail(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		func(context.Context) (settings.Mail, error) { return saved, nil })
	refused := func(method, path, body string) bool {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))
		return strings.Contains(rec.Body.String(), "no internet")
	}
	for server, want := range map[string]bool{"192.0.2.1": true, " mail.example.org": true, "127.0.0.1": false, "::1": false, "localhost": false, "": false} {
		if got := refused("PUT", "/api/settings/mail", fmt.Sprintf(`{"server":%q}`, server)); got != want {
			t.Errorf("saving mail server %q: refused = %v", server, got)
		}
	}
	if refused("PUT", "/api/settings/mail", `{"kind":"ses","server":"mail.example.org"}`) {
		t.Error("saving an Amazon inbox with a mailbox server still typed: refused")
	}
	for _, path := range []string{"/api/settings/mail/test", "/api/settings/mail/poll"} {
		if !refused("POST", path, "") {
			t.Errorf("%s with a server elsewhere saved: not refused", path)
		}
	}
}

func TestAPortThatLocalhostLeadsToAnotherProgramIsNotTaken(t *testing.T) {
	other, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 here, so localhost leads nowhere else: ", err)
	}
	defer func() { _ = other.Close() }()
	if ln, err := loopback(other.Addr().(*net.TCPAddr).Port); err == nil {
		_ = ln.Close()
		t.Error("took a port on which a browser reaches the other program first")
	}
}
