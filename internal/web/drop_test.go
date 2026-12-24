package web

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const shortDrop = 200 * time.Millisecond

// dropServer serves a stand-in upload handler that reads its body, after giving
// itself more time when the address asks for it.
func dropServer(t *testing.T) *httptest.Server {
	t.Helper()
	f := newSweepFixture(t)
	reg := Routes(Areas{Library: func(r *Registry) {
		r.HandlePublic("POST", "/drop/{token}", func(w http.ResponseWriter, r *http.Request) {
			if r.PathValue("token") == "claimed" {
				if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
					Error(w, http.StatusInternalServerError, err.Error())
					return
				}
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				Error(w, http.StatusRequestTimeout, "too slow")
				return
			}
			JSON(w, http.StatusOK, len(body))
		})
	}})
	srv := httptest.NewServer(New(Deps{Auth: f.Auth, Settings: f.Settings, Verifier: noVerifier{}, Static: testShell(), DropReadDeadline: shortDrop}, reg))
	t.Cleanup(srv.Close)
	return srv
}

// dial opens a connection that fails the test rather than hang.
func dial(t *testing.T, srv *httptest.Server) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	return c, bufio.NewReader(c)
}

func send(t *testing.T, c net.Conn, s string) {
	t.Helper()
	if _, err := io.WriteString(c, s); err != nil {
		t.Fatal(err)
	}
}

func answer(t *testing.T, br *bufio.Reader) int {
	t.Helper()
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestADropBodyThatStopsArrivingIsGivenUp(t *testing.T) {
	srv := dropServer(t)
	for _, line := range []string{"POST /drop/tok", "PUT /drop/tok", "GET /drop/a/b", "POST /drop"} {
		t.Run(line, func(t *testing.T) {
			t.Parallel()
			c, br := dial(t, srv)
			send(t, c, line+" HTTP/1.1\r\nHost: a\r\nContent-Length: 10\r\n\r\nabc")
			answer(t, br)
		})
	}
}

func TestAnUploadThatGivesItselfMoreTimeMayArriveLate(t *testing.T) {
	c, br := dial(t, dropServer(t))
	send(t, c, "POST /drop/claimed HTTP/1.1\r\nHost: a\r\nContent-Length: 4\r\n\r\nab")
	time.Sleep(2 * shortDrop)
	send(t, c, "cd")
	if got := answer(t, br); got != http.StatusOK {
		t.Fatalf("status = %d", got)
	}
}

func TestAConnectionServesTheNextRequestAfterADropDeadline(t *testing.T) {
	c, br := dial(t, dropServer(t))
	send(t, c, "POST /drop/tok HTTP/1.1\r\nHost: a\r\nContent-Length: 2\r\n\r\nab")
	if got := answer(t, br); got != http.StatusOK {
		t.Fatalf("upload = %d", got)
	}
	time.Sleep(2 * shortDrop)
	send(t, c, "GET /healthz HTTP/1.1\r\nHost: a\r\n\r\n")
	if got := answer(t, br); got != http.StatusOK {
		t.Fatalf("next request = %d", got)
	}
}

func TestOnlyAPostToALinkAddressReachesTheUpload(t *testing.T) {
	f := newSweepFixture(t)
	h := newSweepServer(f, testRoutes())
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/drop/tok", 200},
		{"GET", "/drop/tok", 405},
		{"HEAD", "/drop/tok", 405},
		{"OPTIONS", "/drop/tok", 405},
		{"POST", "/drop", 200},
		{"GET", "/drop", 405},
		{"POST", "/drop/", 404},
		{"GET", "/drop/a/b", 404},
		{"POST", "//drop/tok", 404},
		{"GET", "/drop/../api/ping", 404},
		{"POST", "/drop/..", 404},
		{"GET", "/%64rop/tok", 404},
		{"GET", "/drop%2Ftok", 404},
	} {
		req := f.as(f.Alex, c.method, c.path, nil)
		rec := serve(h, req)
		name := c.method + " " + c.path
		if rec.Code != c.want {
			t.Errorf("%s = %d, want %d", name, rec.Code, c.want)
			continue
		}
		if c.want == 200 {
			continue
		}
		hd := rec.Header()
		if strings.Contains(rec.Body.String(), "shell") || hd.Get("Set-Cookie") != "" || hd.Get("Location") != "" {
			t.Errorf("%s answered %v %q", name, hd, rec.Body)
		}
		if hd.Get("Content-Security-Policy") != csp || hd.Get("Referrer-Policy") != "no-referrer" || hd.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s headers = %v", name, hd)
		}
		if c.want == 405 && hd.Get("Allow") != "POST" {
			t.Errorf("%s Allow = %q", name, hd.Get("Allow"))
		}
	}
}

func TestAnUploadByLinkIgnoresTheCallersCookies(t *testing.T) {
	f := newSweepFixture(t)
	reg := Routes(Areas{Library: func(r *Registry) {
		r.HandlePublic("POST", "/drop/{token}", func(w http.ResponseWriter, r *http.Request) {
			_, signedIn := IdentityFrom(r.Context())
			JSON(w, http.StatusOK, map[string]bool{"signedIn": signedIn, "cookies": len(r.Cookies()) > 0})
		})
	}})
	rec := serve(newSweepServer(f, reg), f.as(f.Alex, "POST", "/drop/tok", nil))
	if got := strings.TrimSpace(rec.Body.String()); got != `{"cookies":false,"signedIn":false}` {
		t.Fatalf("the upload saw %s", got)
	}
}

// slowServer gives a request without a sign-in shortDrop to arrive.
func slowServer(t *testing.T) (*sweepFixture, *httptest.Server) {
	t.Helper()
	f := newSweepFixture(t)
	read := func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			Error(w, http.StatusRequestTimeout, "too slow")
			return
		}
		JSON(w, http.StatusOK, len(body))
	}
	reg := Routes(Areas{Library: func(r *Registry) {
		r.HandlePublic("POST", "/oauth/token", read)
		r.Handle("POST", "/api/ping", 0, read)
		r.HandlePublic("GET", "/api/wait", func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
				Error(w, http.StatusInternalServerError, "cut off")
			case <-time.After(2 * shortDrop):
				JSON(w, http.StatusOK, nil)
			}
		})
	}})
	srv := httptest.NewServer(New(Deps{Auth: f.Auth, Settings: f.Settings, Verifier: noVerifier{}, Static: testShell(), DropReadDeadline: shortDrop}, reg))
	t.Cleanup(srv.Close)
	return f, srv
}

func TestABodySentWithoutASignInIsGivenUpWhenItStops(t *testing.T) {
	_, srv := slowServer(t)
	for _, c := range []struct{ name, line string }{
		{"a route open to all", "POST /oauth/token"},
		{"a route that needs a sign-in", "POST /api/ping"},
		{"a page that takes no body", "POST /"},
		{"an unknown address", "POST /api/nothing"},
		{"the health check", "GET /healthz"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			conn, br := dial(t, srv)
			send(t, conn, c.line+" HTTP/1.1\r\nHost: a\r\nX-Archive: 1\r\nSec-Fetch-Site: same-origin\r\nContent-Length: 10\r\n\r\nabc")
			answer(t, br)
		})
	}
}

func TestASignedInBodyMayArriveLate(t *testing.T) {
	f, srv := slowServer(t)
	c, br := dial(t, srv)
	send(t, c, "POST /api/ping HTTP/1.1\r\nHost: a\r\nX-Archive: 1\r\nSec-Fetch-Site: same-origin\r\nCookie: "+
		f.AlexCookie.Name+"="+f.AlexCookie.Value+"\r\nContent-Length: 4\r\n\r\nab")
	time.Sleep(2 * shortDrop)
	send(t, c, "cd")
	if got := answer(t, br); got != http.StatusOK {
		t.Fatalf("status = %d", got)
	}
}

func TestARequestWithNoBodyMayBeAnsweredLate(t *testing.T) {
	_, srv := slowServer(t)
	c, br := dial(t, srv)
	send(t, c, "GET /api/wait HTTP/1.1\r\nHost: a\r\n\r\n")
	if got := answer(t, br); got != http.StatusOK {
		t.Fatalf("status = %d", got)
	}
}
