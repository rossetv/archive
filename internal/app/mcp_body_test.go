package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/auth"
)

const shortBody = 200 * time.Millisecond

func shortBodyServer(t *testing.T) (*fixture, *httptest.Server) {
	t.Helper()
	f := newFixture(t, func(c *Config) { c.DropReadDeadline = shortBody })
	srv := httptest.NewServer(f.app.Handler)
	t.Cleanup(srv.Close)
	return f, srv
}

func connect(t *testing.T, srv *httptest.Server) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c, bufio.NewReader(c)
}

func reply(t *testing.T, br *bufio.Reader) *http.Response {
	t.Helper()
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp
}

func TestABodySentToClaudesAddressWithoutASignInIsGivenUpWhenItStops(t *testing.T) {
	t.Parallel()
	_, srv := shortBodyServer(t)
	for _, c := range []struct {
		name, path, header string
		want               int
	}{
		{"no token", "/mcp", "", http.StatusUnauthorized},
		{"a dead token", "/mcp", "Authorization: Bearer gone\r\n", http.StatusUnauthorized},
		{"below the address", "/mcp/x", "", http.StatusUnauthorized},
		{"an untidy address", "/x/../mcp", "", http.StatusTemporaryRedirect},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			conn, br := connect(t, srv)
			fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: a\r\n%sContent-Length: 10\r\n\r\nabc", c.path, c.header)
			resp := reply(t, br)
			if resp.StatusCode != c.want {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			if c.want == http.StatusUnauthorized && !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
				t.Fatalf("challenge = %q", resp.Header.Get("WWW-Authenticate"))
			}
		})
	}
}

func TestClaudesSignedInBodyMayArriveLate(t *testing.T) {
	t.Parallel()
	f, srv := shortBodyServer(t)
	token, h := auth.NewToken()
	ctx := context.Background()
	if _, err := f.app.DB.W.ExecContext(ctx, `INSERT INTO oauth_clients (client_id, name, created_at) VALUES ('c1', 'Claude', ?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.W.ExecContext(ctx, `INSERT INTO oauth_tokens (kind, token_hash, family_id, client_id, user_id, expires_at) VALUES ('access', ?, 'f1', 'c1', ?, ?)`,
		h, f.alex.UserID, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	conn, br := connect(t, srv)
	// Twice on one connection: a kept-alive call gets the same.
	for range 2 {
		fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n\r\n%s", token, len(body), body[:10])
		time.Sleep(2 * shortBody)
		fmt.Fprint(conn, body[10:])
		if resp := reply(t, br); resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
	}
}
