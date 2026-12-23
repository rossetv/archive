package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/app"
)

func TestReadLimit(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	max := write("max", "max\n")
	v1 := write("v1", "805306368\n")
	huge := write("huge", "9223372036854771712\n")
	if n, ok := readLimit(max, v1); !ok || n != 805306368 {
		t.Fatalf("falls through unlimited v2 to v1: %d %v", n, ok)
	}
	if _, ok := readLimit(max, huge, filepath.Join(dir, "missing")); ok {
		t.Fatal("unlimited reported as a limit")
	}
}

func TestMemoryLimitFollowsTheContainerOrFallsBack(t *testing.T) {
	if got := memoryLimit(1000<<20, true); got != 800<<20 {
		t.Errorf("container limit 1000 MiB gave %d MiB, want 800", got>>20)
	}
	if got := memoryLimit(0, false); got != defaultMemoryLimit {
		t.Errorf("no container limit gave %d MiB, want the default", got>>20)
	}
}

func TestRecoverWithoutAnInstallFails(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"recover", "--data", t.TempDir()}, &out, &errb); code != 1 || out.Len() != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errb.String())
	}
}

func TestServeAnswersHealthzThenStopsOnCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	data := filepath.Join(t.TempDir(), "data")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	var out, errb bytes.Buffer
	go func() { done <- run(ctx, []string{"serve", "--data", data, "--addr", addr}, &out, &errb) }()

	var herr error
	for range 100 {
		if herr = healthcheck(ctx, addr); herr == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if herr != nil {
		t.Fatalf("healthcheck: %v (%s)", herr, errb.String())
	}
	if _, err := os.Stat(filepath.Join(data, "archive.db")); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errb.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
	if err := healthcheck(context.Background(), addr); err == nil {
		t.Fatal("healthcheck passes with no server")
	}
}

func TestShutdownLetsInFlightRequestFinish(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		// Returns only once the request's own context ends or the wait runs out.
		select {
		case <-r.Context().Done():
			http.Error(w, "request context cancelled", http.StatusInternalServerError)
		case <-time.After(300 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveUntilDone(ctx, ln, h) }()

	type result struct {
		code int
		err  error
	}
	res := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err != nil {
			res <- result{err: err}
			return
		}
		_ = resp.Body.Close()
		res <- result{code: resp.StatusCode}
	}()
	<-started
	cancel()

	r := <-res
	if r.err != nil || r.code != http.StatusOK {
		t.Fatalf("in-flight request: code=%d err=%v", r.code, r.err)
	}
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

func TestRecoverRejectsABaseThatIsNotAnHTTPURL(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, err := app.New(ctx, app.Config{Data: dir})
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := a.Auth.EnsureSetupLink(ctx)
	if err == nil {
		_, err = a.Auth.CompleteSetup(ctx, tok, "alex@example.com", "Alex")
	}
	_ = a.Close()
	if err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if code := run(ctx, []string{"recover", "--data", dir, "--base", "not a url"}, &out, &errb); code != 1 || out.Len() != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errb.String())
	}
	if !strings.Contains(errb.String(), "not an absolute http(s) URL") {
		t.Fatalf("not the base error: %q", errb.String())
	}
}

func TestAnOversizedRequestHeaderIsRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveUntilDone(ctx, ln, http.NotFoundHandler()) }()
	defer func() {
		cancel()
		<-served
	}()
	req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Big", strings.Repeat("a", 100<<10))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
