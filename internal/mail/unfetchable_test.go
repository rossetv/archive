package mail

import (
	"bufio"
	"context"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/settings"
)

// intercept puts a server in front of env's own that hands each request for the
// whole of a message, of a command starting with one of prefixes, to act with
// the tag of the command, in place of passing it on.
func (e *env) intercept(act func(client net.Conn, tag string), prefixes ...string) {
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
				_, _ = io.Copy(client, server)
				_ = client.Close()
			}()
			go func() {
				defer func() { _ = server.Close() }()
				for r := bufio.NewReader(client); ; {
					line, err := r.ReadString('\n')
					if tag, cmd, _ := strings.Cut(line, " "); slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(cmd, p) }) && strings.Contains(cmd, "BODY.PEEK[]") {
						act(client, tag)
						continue
					}
					if _, werr := io.WriteString(server, line); werr != nil || err != nil {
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

// stuckFirst delivers a message the test will make unfetchable and one behind
// it, and returns a clock to move.
func stuckFirst(t *testing.T) (*env, *time.Time) {
	e := newEnv(t)
	for _, id := range []string{"stuck", "later"} {
		e.deliver(msg("alex@example.org", acceptAddr, id+"@example.org", goodAuth, pdfAtt(id+".pdf", id)))
	}
	clock := e.svc.Now()
	e.svc.Now = func() time.Time { return clock }
	return e, &clock
}

// readPast polls until the message behind the stuck one is filed, then over a
// day on, and requires the stuck one to stay where it is and be tried hourly.
func (e *env) readPast(clock *time.Time) {
	e.t.Helper()
	ctx := context.Background()
	_ = e.svc.Poll(ctx)
	_ = e.svc.Poll(ctx)
	if e.n(`SELECT count(*) FROM documents WHERE filename = 'later.pdf'`) != 1 {
		e.t.Fatal("the mail behind was not read")
	}
	tries := func() int { return e.n(`SELECT attempts FROM mail_seen WHERE state = 'pending'`) }
	for range 2 {
		before := tries()
		*clock = clock.Add(giveUpAfter + time.Minute)
		_ = e.svc.Poll(ctx)
		_ = e.svc.Poll(ctx)
		if got := tries(); got != before+1 {
			e.t.Fatalf("tries = %d after %d", got, before)
		}
	}
	st, err := e.svc.Status(ctx)
	if err != nil || st.Failing != 1 || len(st.RecentSkipped) != 0 || e.count("INBOX") != 1 {
		e.t.Fatalf("status = %+v, %v, inbox = %d", st, err, e.count("INBOX"))
	}
}

func TestAMailThatDropsTheConnectionBacksOffAndIsKept(t *testing.T) {
	e, clock := stuckFirst(t)
	e.intercept(func(client net.Conn, _ string) { _ = client.Close() }, "UID FETCH 1 ")
	e.readPast(clock)
}

func TestAMailThatOutlastsTheCheckBacksOffAndIsKept(t *testing.T) {
	e, clock := stuckFirst(t)
	var mu sync.Mutex
	cancel := context.CancelFunc(func() {})
	e.svc.limit = func(ctx context.Context) (context.Context, context.CancelFunc) {
		ctx, c := context.WithCancel(ctx)
		mu.Lock()
		cancel = c
		mu.Unlock()
		return ctx, c
	}
	e.intercept(func(net.Conn, string) {
		mu.Lock()
		defer mu.Unlock()
		cancel()
	}, "UID FETCH 1 ")
	_ = e.svc.Poll(context.Background())
	if len(e.svc.wakeCh()) != 1 {
		t.Fatal("the mail behind waits for the next interval")
	}
	e.readPast(clock)
}

func TestAMailTheServerRefusesToSendIsKept(t *testing.T) {
	e, clock := stuckFirst(t)
	e.intercept(func(client net.Conn, tag string) { _, _ = io.WriteString(client, tag+" NO cannot\r\n") }, "UID FETCH 1 ")
	e.readPast(clock)
}

func TestAServerThatDropsEveryFetchIsNotLoggedInToWithoutEnd(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"1", "2", "3", "4", "5"} {
		e.deliver(msg("alex@example.org", acceptAddr, id+"@example.org", goodAuth, pdfAtt("a.pdf", id)))
	}
	e.intercept(func(client net.Conn, _ string) { _ = client.Close() }, "UID FETCH ")
	checks := 0
	for more := true; more && checks < 10; {
		_ = e.svc.Poll(context.Background())
		checks++
		select {
		case <-e.svc.wakeCh():
		default:
			more = false
		}
	}
	if checks != 3 {
		t.Fatalf("checks in a row = %d", checks)
	}
}

func TestMailBehindSeveralThatDropTheConnectionIsStillRead(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"1", "2", "3", "later"} {
		e.deliver(msg("alex@example.org", acceptAddr, id+"@example.org", goodAuth, pdfAtt(id+".pdf", id)))
	}
	clock := e.svc.Now()
	e.svc.Now = func() time.Time { return clock }
	e.intercept(func(client net.Conn, _ string) { _ = client.Close() }, "UID FETCH 1 ", "UID FETCH 2 ", "UID FETCH 3 ")
	// Three checks back to back, then one an interval on.
	for range 3 {
		_ = e.svc.Poll(context.Background())
	}
	clock = clock.Add(10 * time.Minute)
	_ = e.svc.Poll(context.Background())
	if e.n(`SELECT count(*) FROM documents WHERE filename = 'later.pdf'`) != 1 {
		t.Fatal("the mail behind was not read")
	}
}
