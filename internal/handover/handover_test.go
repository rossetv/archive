package handover

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"
)

const code = "abcdefghijklmnopqrstuvwxyz012345"

func TestParseReadsEachAppAndItsJPEGLimits(t *testing.T) {
	t.Parallel()
	got, err := Parse(" https://budget.example.com/drop#=http://10.0.0.1:8179/drop;jpeg=3200x3145728 , https://mail.example.com/drop#=http://mail:80/drop;jpeg=4096,https://c.example.com/drop#=http://c/drop, ")
	want := []Target{
		{Prefix: "https://budget.example.com/drop#", Inside: "http://10.0.0.1:8179/drop", JPEGSide: 3200, JPEGBytes: 3145728},
		{Prefix: "https://mail.example.com/drop#", Inside: "http://mail:80/drop", JPEGSide: 4096},
		{Prefix: "https://c.example.com/drop#", Inside: "http://c/drop"},
	}
	if err != nil || len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("%v %+v", err, got)
	}
	if got[0].Host() != "budget.example.com" {
		t.Errorf("host %q", got[0].Host())
	}
}

func TestParseRefusesAMalformedEntry(t *testing.T) {
	t.Parallel()
	const ok = "https://a.example.com/drop#=http://a/drop"
	for _, bad := range []string{
		"https://a.example.com/drop#",
		"http://a.example.com/drop#=http://a/drop",
		"https://a.example.com/upload#=http://a/drop",
		"https://u@a.example.com/drop#=http://a/drop",
		"https://a.example.com/drop#=https://a/drop",
		"https://a.example.com/drop#=http://a/drop?x=1",
		"https://a.example.com/drop#=http:///drop",
		ok + ";jpeg=", ok + ";jpeg=0", ok + ";jpeg=10x", ok + ";jpeg=10x-1", ok + ";png=10", ok + ";",
		ok + "," + ok,
	} {
		if got, err := Parse(bad); err == nil {
			t.Errorf("%q was read as %+v", bad, got)
		}
	}
}

// receiver is an app's /drop, and a client that lists it.
func receiver(t *testing.T, h http.HandlerFunc) (*Client, Link) {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c := New([]Target{{Prefix: "https://budget.example.com/drop#", Inside: s.URL + "/drop"}})
	link, ok := c.Match("https://budget.example.com/drop#" + code)
	if !ok {
		t.Fatal("link not matched")
	}
	return c, link
}

func file(body string) File {
	return File{Name: "Bill é.pdf", Since: time.Date(2025, 3, 3, 12, 0, 0, 0, time.FixedZone("x", 3600)), Size: int64(len(body)), Content: strings.NewReader(body)}
}

func TestSendPostsTheFileWithItsHeadersOnce(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	c, link := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		h := r.Header
		if r.Method != "POST" || r.URL.String() != "/drop" || r.Host != "budget.example.com" || string(body) != "the file" || r.ContentLength != 8 ||
			h.Get("X-Upload-Token") != code || h.Get("X-Drop-Name") != "Bill%20%C3%A9.pdf" || h.Get("X-Drop-Since") != "2025-03-03T11:00:00Z" ||
			h.Get("Expect") != "100-continue" || h.Get("X-Drop-Place")+h.Get("X-Drop-From")+h.Get("X-Drop-Secret") != "" {
			t.Errorf("%s %s host %s headers %v body %q", r.Method, r.URL, r.Host, h, body)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":7,"echo":"`+code+`"}`)
	})
	answer, err := c.Send(context.Background(), link, file("the file"))
	if err != nil || !strings.Contains(answer, `"id":7`) || strings.Contains(answer, code) || calls.Load() != 1 {
		t.Fatalf("%q %v after %d calls", answer, err, calls.Load())
	}
}

func TestSendTellsRefusedFromUnclearFromNotSent(t *testing.T) {
	t.Parallel()
	say := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
	}
	for name, tc := range map[string]struct {
		h    http.HandlerFunc
		want error
	}{
		"says why":       {say(413, `{"error":"too big for `+code+`"}`), &Refused{Status: 413, Reason: "too big for [code]"}},
		"says why, 5xx":  {say(507, `{"error":"no room for `+code+`"}`), &Unclear{Reason: "no room for [code]"}},
		"bare 5xx":       {say(502, "bad gateway"), &Unclear{}},
		"200 not an app": {say(200, "<html>"), &Unclear{}},
		"200 with error": {say(200, `{"error":"x"}`), &Unclear{Reason: "x"}},
		"hangs up": {func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			panic(http.ErrAbortHandler)
		}, &Unclear{}},
		"5xx, file unread": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":"busy, `+code+`"}`)
		}, &NotReady{Reason: "busy, [code]", Wait: 7}},
		"hangs up unread": {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, ErrNotSent},
	} {
		c, link := receiver(t, tc.h)
		_, err := c.Send(context.Background(), link, file("x"))
		if !reflect.DeepEqual(err, tc.want) {
			t.Errorf("%s: %#v, want %#v", name, err, tc.want)
		}
	}
}

func TestAnAppThatRefusesTheLinkGetsNoneOfTheFile(t *testing.T) {
	t.Parallel()
	c, link := receiver(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	read := strings.NewReader("the file")
	_, err := c.Send(context.Background(), link, File{Name: "a", Size: 8, Content: read})
	var refused *Refused
	if !errors.As(err, &refused) || read.Len() != 8 {
		t.Fatalf("%v, %d bytes unread", err, read.Len())
	}
}

// A server that keeps the connection open: net/http's own closes it.
func TestARefusalThatKeepsTheConnectionOpenStillGetsNoneOfTheFile(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	after := make(chan string, 1) // what came after the request's headers
	go func() {
		conn, err := l.Accept()
		if err != nil {
			after <- err.Error()
			return
		}
		defer func() { _ = conn.Close() }()
		r := bufio.NewReader(conn)
		if _, err := http.ReadRequest(r); err != nil {
			after <- err.Error()
			return
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
		rest, _ := io.ReadAll(r)
		after <- string(rest)
	}()
	c := New([]Target{{Prefix: "https://budget.example.com/drop#", Inside: "http://" + l.Addr().String() + "/drop"}})
	link, _ := c.Match("https://budget.example.com/drop#" + code)
	_, err = c.Send(context.Background(), link, file("the file"))
	var refused *Refused
	if got := <-after; !errors.As(err, &refused) || got != "" {
		t.Fatalf("%v, and then came %q", err, got)
	}
}

func TestSendFollowsNoRedirect(t *testing.T) {
	t.Parallel()
	var followed atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) }))
	t.Cleanup(elsewhere.Close)
	c, link := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	})
	if _, err := c.Send(context.Background(), link, file("x")); err == nil || followed.Load() {
		t.Fatalf("%v, followed %v", err, followed.Load())
	}
}

func TestMatchTakesOnlyAListedAppsLink(t *testing.T) {
	t.Parallel()
	c := New([]Target{{Prefix: "https://budget.example.com/drop#", Inside: "http://b/drop"}})
	for _, link := range []string{
		"https://evil.example.com/drop#" + code,
		"https://budget.example.com.evil.example.com/drop#" + code,
		"https://budget.example.com/drop#short",
		"https://budget.example.com/drop#" + code + "/x",
		"https://budget.example.com/drop#" + code + "\r\nX-A: 1",
		"",
	} {
		if _, ok := c.Match(link); ok {
			t.Errorf("%q was matched", link)
		}
	}
}

func TestOneCopyAtATimeForEachUser(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, ctx := New(nil), t.Context()
		release, err := c.Claim(ctx, 1)
		other, otherErr := c.Claim(ctx, 2)
		if err != nil || otherErr != nil {
			t.Fatal(err, otherErr)
		}
		other()
		var running, took atomic.Int32
		for range 3 {
			go func() {
				release, err := c.Claim(ctx, 1)
				if err != nil {
					t.Error(err)
					return
				}
				if running.Add(1) != 1 {
					t.Error("two at once")
				}
				time.Sleep(time.Second)
				running.Add(-1)
				took.Add(1)
				release()
			}()
		}
		synctest.Wait()
		if took.Load() != 0 || running.Load() != 0 {
			t.Fatal("did not wait")
		}
		release()
		time.Sleep(time.Minute)
		if took.Load() != 3 {
			t.Fatalf("%d of 3 had their turn", took.Load())
		}
	})
}

func TestTheWaitForATurnIsBounded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := New(nil)
		release, err := c.Claim(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		ends := make(chan error, maxWaiting)
		for i := range maxWaiting {
			wait := t.Context()
			if i == 0 {
				wait = ctx
			}
			go func() {
				_, err := c.Claim(wait, 1)
				ends <- err
			}()
			synctest.Wait()
		}
		start := time.Now()
		if _, err := c.Claim(t.Context(), 1); err != ErrBusy || time.Since(start) != 0 {
			t.Errorf("one too many: %v after %v", err, time.Since(start))
		}
		cancel()
		if err := <-ends; err != context.Canceled {
			t.Errorf("cancelled: %v", err)
		}
		// Its place is free again.
		go func() {
			_, err := c.Claim(t.Context(), 1)
			ends <- err
		}()
		synctest.Wait()
		for range maxWaiting {
			if err := <-ends; err != ErrBusy {
				t.Errorf("waited out: %v", err)
			}
		}
		if waited := time.Since(start); waited != queueWait {
			t.Errorf("waited %v", waited)
		}
		release()
		if release, err = c.Claim(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		release()
		if len(c.turns) != 0 {
			t.Errorf("%d users kept", len(c.turns))
		}
	})
}

func TestALongNameIsCutAndKeepsItsEnding(t *testing.T) {
	t.Parallel()
	got := cutName(strings.Repeat("é", 200) + ".pdf")
	if len(got) > 255 || !strings.HasSuffix(got, ".pdf") || !utf8.ValidString(got) {
		t.Fatalf("%d bytes: %q", len(got), got)
	}
}
