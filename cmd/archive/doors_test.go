package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUploadDoorSettingsAreChecked(t *testing.T) {
	names := []string{"ARCHIVE_PUBLIC_DOOR", "ARCHIVE_APPS_DOOR", "ARCHIVE_UPLOAD_URL"}
	clear := func() {
		for _, n := range names {
			t.Setenv(n, "")
		}
	}
	clear()
	if d, err := doorsFromEnv(); err != nil || d != (doors{}) {
		t.Fatalf("with none set: %+v %v", d, err)
	}
	t.Setenv(names[0], "unix:/door/public.sock")
	t.Setenv(names[1], "192.0.2.10:8082")
	t.Setenv(names[2], "https://drop.example.test/archive/")
	want := doors{socket: "/door/public.sock", apps: "192.0.2.10:8082", url: "https://drop.example.test/archive"}
	if d, err := doorsFromEnv(); err != nil || d != want {
		t.Fatalf("%+v %v", d, err)
	}
	for _, c := range []struct{ name, value string }{
		{names[0], "/door/public.sock"}, {names[0], "unix:public.sock"},
		{names[1], ":8082"}, {names[1], "0.0.0.0:8082"}, {names[1], "[::]:8082"}, {names[1], "gateway:8082"}, {names[1], "192.0.2.10"},
		{names[2], "http://drop.example.test/archive"}, {names[2], "https:///archive"},
		{names[2], "https://drop.example.test/archive?a=1"}, {names[2], "https://drop.example.test/archive#"},
	} {
		clear()
		t.Setenv(c.name, c.value)
		if _, err := doorsFromEnv(); err == nil {
			t.Errorf("%s=%s was taken", c.name, c.value)
		}
	}
}

func TestUploadDoorsListenWhereSet(t *testing.T) {
	// A socket's path may only be short, shorter than t.TempDir gives.
	dir, err := os.MkdirTemp("", "d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "public.sock")
	// As a stopped run leaves it.
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	_ = old.Close()

	answer := func(s string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, s) })
	}
	open, err := doors{socket: sock, apps: "127.0.0.1:0"}.listen(answer("public"), answer("apps"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveAll(ctx, open, time.Minute, func() {}) }()
	if info, err := os.Stat(sock); err != nil || info.Mode().Perm() != 0o666 {
		t.Errorf("socket %v %v", info, err)
	}
	get := func(network, addr string) string {
		c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}}}
		res, err := c.Post("http://door/drop", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	if got := get("unix", sock); got != "public" {
		t.Errorf("the socket answers %q", got)
	}
	if got := get("tcp", open[1].Addr().String()); got != "apps" {
		t.Errorf("the apps door answers %q", got)
	}
	stop()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

func TestAStoppingCopyLeavesTheNewCopysSocket(t *testing.T) {
	// A socket's path may only be short, shorter than t.TempDir gives.
	dir, err := os.MkdirTemp("", "d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "public.sock")
	old, err := listenSocket(sock)
	if err != nil {
		t.Fatal(err)
	}
	next, err := listenSocket(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = next.Close() }()
	_ = old.Close()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("the new socket is gone: %v", err)
	}
	_ = c.Close()
}

func TestUploadDoorTakesNoFileForItsSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(path, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (doors{socket: path}).listen(nil, nil); err == nil {
		t.Fatal("listened over a file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "kept" {
		t.Fatalf("the file: %q %v", b, err)
	}
}
