//go:build dev

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as the program, so the run below needs no build.
func TestMain(m *testing.M) {
	if os.Getenv("STANDIN_RUN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestSignsInWithTheSessionItHandsOutAndStopsOnSIGTERM(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	data := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0], "-data", data, "-port", "0", "-docs", "0")
	cmd.Env = append(os.Environ(), "STANDIN_RUN=1")
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	if line, err := bufio.NewReader(out).ReadString('\n'); !strings.HasPrefix(line, "ready http://localhost:") {
		t.Fatalf("first line = %q %v", line, err)
	}

	var info struct {
		URL, Control string
		Alex         struct{ Session string }
	}
	b, err := os.ReadFile(filepath.Join(data, "standin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}
	// No proxy, and none of the default transport: the wall test replaces that.
	client := &http.Client{Transport: &http.Transport{}}
	read := func(req *http.Request) string {
		t.Helper()
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: %d %s %v", req.URL.Path, res.StatusCode, body, err)
		}
		return string(body)
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", info.URL+"/api/documents", nil)
	req.Header.Set("Cookie", "__Host-archive="+info.Alex.Session)
	var list struct{ Documents []struct{ Title string } }
	if err := json.Unmarshal([]byte(read(req)), &list); err != nil || len(list.Documents) == 0 {
		t.Fatalf("documents = %d %v", len(list.Documents), err)
	}
	req, _ = http.NewRequestWithContext(ctx, "POST", info.Control+"/totp", strings.NewReader(`{"user":"alex"}`))
	var totp struct{ Code string }
	if err := json.Unmarshal([]byte(read(req)), &totp); err != nil || len(totp.Code) != 6 {
		t.Fatalf("totp = %q %v", totp.Code, err)
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal("after SIGTERM: ", err)
	}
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
}
