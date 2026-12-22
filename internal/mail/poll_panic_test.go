package mail

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/settings"
)

// brokenSearch puts a server in front of env's own that answers every search
// with "*".
func (e *env) brokenSearch() {
	e.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", e.addr)
			if err != nil {
				_ = client.Close()
				return
			}
			go func() {
				_, _ = io.Copy(server, client)
				_ = server.Close()
			}()
			go func() {
				defer func() { _ = client.Close() }()
				for r := bufio.NewReader(server); ; {
					line, err := r.ReadString('\n')
					if strings.HasPrefix(line, "* SEARCH") {
						line = "* SEARCH 0\r\n"
					}
					if _, werr := io.WriteString(client, line); werr != nil || err != nil {
						return
					}
				}
			}()
		}
	}()
	cfg, err := e.svc.Settings.Mail(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	cfg.Port, _ = strconv.Atoi(port)
	if err := e.svc.Settings.Put(context.Background(), settings.KeyMail, cfg); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) state() string {
	e.t.Helper()
	st, err := e.svc.Status(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return st.State
}

func TestASearchAnsweredWithAStarIsAMailboxError(t *testing.T) {
	e := newEnv(t)
	e.brokenSearch()
	err := e.svc.Poll(context.Background())
	if err == nil || errors.Is(err, errPanic) || e.state() != "error" {
		t.Fatalf("poll = %v, state = %s", err, e.state())
	}
}

func TestAPanicDuringACheckIsAMailboxErrorAndTheNextCheckRuns(t *testing.T) {
	e := newEnv(t)
	now, panicked := e.svc.Now, false
	e.svc.Now = func() time.Time {
		if !panicked {
			panicked = true
			panic("boom")
		}
		return now()
	}
	if err := e.svc.Poll(context.Background()); !errors.Is(err, errPanic) || e.state() != "error" {
		t.Fatalf("poll = %v, state = %s", err, e.state())
	}
	e.poll()
	if got := e.state(); got != "ok" {
		t.Fatalf("state = %s", got)
	}
}
