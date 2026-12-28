// Command archive is the document archive: one program, one data folder.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/handover"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/sandbox"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// devCommands holds commands only a dev build adds, such as seed.
var devCommands = map[string]func(ctx context.Context, cfg app.Config, stdout io.Writer) error{}

type config struct {
	data, addr, key string
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c config
	fs.StringVar(&c.data, "data", envOr("ARCHIVE_DATA", "/data"), "data folder")
	fs.StringVar(&c.addr, "addr", envOr("ARCHIVE_ADDR", ":8080"), "listen address")
	fs.StringVar(&c.key, "key", os.Getenv("ARCHIVE_KEY"), "key file (default <data>/archive.key)")
	var base string
	if cmd == "recover" {
		fs.StringVar(&base, "base", "", "base URL for the link, instead of the public URL")
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if c.key == "" {
		c.key = filepath.Join(c.data, "archive.key")
	}
	switch cmd {
	case "serve":
		if err := serve(ctx, c, stdout); err != nil {
			fmt.Fprintln(stderr, "archive:", err)
			return 1
		}
		return 0
	case "recover":
		link, restored, err := app.Recover(ctx, app.Config{Data: c.data, KeyFile: c.key, Addr: c.addr, Base: base})
		if err != nil {
			fmt.Fprintln(stderr, "archive:", err)
			return 1
		}
		if restored {
			fmt.Fprintln(stdout, "Nobody had full access, so this administrator has been given every permission and every collection.")
		}
		fmt.Fprintln(stdout, "One-time admin sign-in link (valid for one hour):")
		fmt.Fprintln(stdout, link)
		return 0
	case "healthcheck":
		if err := healthcheck(ctx, c.addr); err != nil {
			fmt.Fprintln(stderr, "archive: unhealthy:", err)
			return 1
		}
		return 0
	default:
		if run, ok := devCommands[cmd]; ok {
			if err := run(ctx, app.Config{Data: c.data, KeyFile: c.key, Addr: c.addr}, stdout); err != nil {
				fmt.Fprintln(stderr, "archive:", err)
				return 1
			}
			return 0
		}
		fmt.Fprintf(stderr, "archive: unknown command %q (serve, recover, healthcheck)\n", cmd)
		return 2
	}
}

func serve(ctx context.Context, c config, stdout io.Writer) error {
	targets, err := handover.Parse(os.Getenv("ARCHIVE_HANDOVER"))
	if err != nil {
		return fmt.Errorf("ARCHIVE_HANDOVER: %w", err)
	}
	set, err := doorsFromEnv()
	if err != nil {
		return err
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(memoryLimit(cgroupMemoryLimit()))
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(gcPercent)
	}
	if err := os.MkdirAll(c.data, 0o700); err != nil {
		return err
	}
	for _, missing := range sandbox.Status() {
		slog.Warn(missing)
	}
	cfg := app.Config{Data: c.data, KeyFile: c.key, Addr: c.addr, Handover: targets, AppsDoor: set.apps != "", UploadURL: set.url}
	a, err := app.New(ctx, cfg)
	if err != nil {
		return err
	}
	if err := keepStoredFiles(ctx, a, c.data); err != nil {
		_ = a.Close()
		return err
	}
	link, err := a.SetupLink(ctx, cfg)
	if err != nil {
		_ = a.Close()
		return err
	}
	if link != "" {
		// The link is meant for whoever reads the log; it works once.
		slog.Info("first run: open this one-time link to create the first admin", "link", link)
	}
	ln, err := net.Listen("tcp", c.addr)
	if err != nil {
		_ = a.Close()
		return err
	}
	open, err := set.listen(a.PublicDoor, a.AppsDoor)
	if err != nil {
		_ = ln.Close()
		_ = a.Close()
		return err
	}
	jobsCtx, stopJobs := context.WithCancel(context.WithoutCancel(ctx))
	jobsDone := make(chan error, 1)
	go func() { jobsDone <- a.Run(jobsCtx) }()

	fmt.Fprintln(stdout, "archive: listening on", ln.Addr())
	for _, l := range open {
		fmt.Fprintln(stdout, "archive: taking uploads on", l.Addr())
	}
	h := healthz(a.Handler, a.DB.R, filepath.Join(c.data, "archive.db"), time.Now)
	serr := serveAll(ctx, append(open, listener{ln, h}), limits.DropReadDeadline, a.StopUploads)
	// Requests have drained; now let running jobs finish and go back to the queue.
	stopJobs()
	return errors.Join(serr, <-jobsDone, a.Close())
}

// keepStoredFiles makes the folder of originals only while no document or held
// message needs it, so that a lost one is not hidden by an empty one, by a start or an upload.
func keepStoredFiles(ctx context.Context, a *app.App, data string) error {
	var stored bool
	if err := a.DB.R.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM documents) OR EXISTS(SELECT 1 FROM held_mail)`).Scan(&stored); err != nil {
		return err
	}
	a.Files.FolderMustExist = true
	if stored {
		return nil
	}
	return os.MkdirAll(filepath.Join(data, "files", "files"), 0o750)
}

// defaultMemoryLimit is the soft heap limit outside a container with a memory
// limit; a batch of large photos fits in it.
const defaultMemoryLimit = 512 << 20

// gcPercent lets the heap grow by half, not double, between collections: a
// batch then peaks lower, and at idle the heap is too small for the extra
// collections to cost anything.
const gcPercent = 50

// memoryLimit is the soft heap limit: most of the container's limit, leaving
// room for what the Go heap does not count, or the default without one.
func memoryLimit(cgroup int64, ok bool) int64 {
	if !ok {
		return defaultMemoryLimit
	}
	return cgroup / 10 * 8
}

// shutdownTimeout is how long requests may take to finish. A PDF page still
// being drawn then takes limits.PdfiumGoneTime more, and all of it must stay
// well under Docker's default 10 s stop grace.
const shutdownTimeout = 5 * time.Second

// uploadCut is when an upload still arriving is cut off, early enough to answer its sender.
const uploadCut = shutdownTimeout - 2*time.Second

// serveUntilDone serves h on ln until ctx is cancelled, then drains. Requests
// get their own context, cancelled only after Shutdown returns, so in-flight
// uploads and writes finish instead of aborting on the signal. cutUploads is
// called if requests are still running after uploadCut.
func serveUntilDone(ctx context.Context, ln net.Listener, h http.Handler, bodyWait time.Duration, cutUploads func()) error {
	reqCtx, cancelReqs := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelReqs()
	// The connections that have sent nothing yet, such as those a browser opens
	// ahead of need. Shutdown waits for them longer than all of shutdownTimeout,
	// though it no longer serves what they send, so they are closed as it begins.
	var mu sync.Mutex
	unused := map[net.Conn]bool{}
	stopping := false
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		// An idle keep-alive connection holds a goroutine and its buffers.
		IdleTimeout: 2 * time.Minute,
		// No ReadTimeout or WriteTimeout: they would cut long uploads, downloads and streams.
		MaxHeaderBytes: 64 << 10,
		BaseContext:    func(net.Listener) context.Context { return reqCtx },
		// "OPTIONS *" goes to h, under its time limit, not to net/http's own answer.
		DisableGeneralOptionsHandler: true,
		// net/http refuses some requests before any handler, then still reads their body.
		ConnState: func(c net.Conn, s http.ConnState) {
			if s == http.StateActive {
				_ = c.SetReadDeadline(time.Now().Add(bodyWait))
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case s != http.StateNew:
				delete(unused, c)
			case stopping:
				_ = c.Close()
			default:
				unused[c] = true
			}
		},
	}
	srv.RegisterOnShutdown(func() {
		mu.Lock()
		defer mu.Unlock()
		stopping = true
		for c := range unused {
			_ = c.Close()
		}
	})
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	defer time.AfterFunc(uploadCut, cutUploads).Stop()
	err := srv.Shutdown(shutCtx)
	cancelReqs()
	return err
}

const (
	// healthWait is well inside the time healthcheck allows the whole answer.
	healthWait = 2 * time.Second
	// healthSilence is how long reads may go on timing out before the program
	// counts as unhealthy: heavy work and a slow disk pass, and a restart costs them.
	healthSilence = 5 * time.Minute
	// healthLogEvery is how often the reason is logged.
	healthLogEvery = time.Minute
)

// healthz answers /healthz as unhealthy when the database file or the stored
// files' folder beside it is gone, or the database does not answer a read; next
// answers everything else.
func healthz(next http.Handler, read *sql.DB, dbFile string, now func() time.Time) http.Handler {
	var mu sync.Mutex
	var silent time.Time // the first check that got no answer, zero since one that did
	var logged time.Time
	check := func(ctx context.Context) error {
		if _, err := os.Stat(dbFile); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dbFile), "files", "files")); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, healthWait)
		defer cancel()
		var n int
		// The read pool: a writer at work does not hold it up.
		err := read.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema`).Scan(&n)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err == nil, restartWouldNotHelp(err):
			silent = time.Time{}
			return nil
		case ctx.Err() == nil:
			return err
		}
		if silent.IsZero() {
			silent = now()
		}
		if now().Sub(silent) < healthSilence {
			return nil
		}
		return err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			if err := check(r.Context()); err != nil {
				mu.Lock()
				say := now().Sub(logged) >= healthLogEvery
				if say {
					logged = now()
				}
				mu.Unlock()
				if say {
					slog.Error("unhealthy", "err", err)
				}
				http.Error(w, "unhealthy", http.StatusServiceUnavailable)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// restartWouldNotHelp says whether an SQLite error is a busy database or a disk
// with no room.
func restartWouldNotHelp(err error) bool {
	var e *sqlite.Error
	if !errors.As(err, &e) {
		return false
	}
	switch e.Code() {
	case sqlite3.SQLITE_IOERR_WRITE, sqlite3.SQLITE_IOERR_TRUNCATE, sqlite3.SQLITE_IOERR_SHMSIZE, sqlite3.SQLITE_IOERR_SHMMAP:
		return true
	}
	switch e.Code() & 0xff {
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED, sqlite3.SQLITE_NOMEM, sqlite3.SQLITE_FULL:
		return true
	}
	return false
}

// healthcheck asks the local server for /healthz, for the container's
// HEALTHCHECK where no shell or curl exists. addr is the same --addr or
// ARCHIVE_ADDR value serve listens on; its host part is ignored and the port is
// dialled on 127.0.0.1.
func healthcheck(ctx context.Context, addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("status " + resp.Status)
	}
	return nil
}

// cgroupMemoryLimit reads the container's memory limit (cgroup v2, then v1).
func cgroupMemoryLimit() (int64, bool) {
	return readLimit("/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes")
}

func readLimit(paths ...string) (int64, bool) {
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		// "max" fails to parse; v1 reports a huge number when unlimited.
		if err != nil || n <= 0 || n >= 1<<60 {
			continue
		}
		return n, true
	}
	return 0, false
}
