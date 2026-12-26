package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// doors are the upload listeners an install may have beside its main port, and
// the address public links are made at. Each is empty while not set.
type doors struct {
	socket string // path of the public door's unix socket
	apps   string // address of the door for other apps
	url    string
}

func doorsFromEnv() (d doors, err error) {
	if v := os.Getenv("ARCHIVE_PUBLIC_DOOR"); v != "" {
		path, ok := strings.CutPrefix(v, "unix:")
		if !ok || !filepath.IsAbs(path) {
			return d, errors.New("ARCHIVE_PUBLIC_DOOR: give unix: and the socket's full path")
		}
		d.socket = path
	}
	if v := os.Getenv("ARCHIVE_APPS_DOOR"); v != "" {
		// One address, so that the door is on the one network meant for it.
		a, err := netip.ParseAddrPort(v)
		if err != nil || a.Addr().IsUnspecified() || a.Port() == 0 {
			return d, errors.New("ARCHIVE_APPS_DOOR: give one IP address and a port")
		}
		d.apps = v
	}
	if v := os.Getenv("ARCHIVE_UPLOAD_URL"); v != "" {
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(v, "?#'") {
			return d, errors.New("ARCHIVE_UPLOAD_URL: give an https address with no query and no #")
		}
		d.url = strings.TrimRight(v, "/")
	}
	return d, nil
}

// listener is a port or socket and what answers there.
type listener struct {
	net.Listener
	h http.Handler
}

// listen opens the doors that are set, behind public and apps.
func (d doors) listen(public, apps http.Handler) (open []listener, err error) {
	defer func() {
		if err != nil {
			for _, l := range open {
				_ = l.Close()
			}
		}
	}()
	if d.socket != "" {
		ln, err := listenSocket(d.socket)
		if err != nil {
			return open, fmt.Errorf("public door: %w", err)
		}
		open = append(open, listener{ln, public})
	}
	if d.apps != "" {
		ln, err := net.Listen("tcp", d.apps)
		if err != nil {
			return open, fmt.Errorf("apps door: %w", err)
		}
		open = append(open, listener{ln, apps})
	}
	return open, nil
}

// listenSocket listens on a new unix socket at path, in place of one a stopped
// run left there. Anyone who reaches it may connect: its folder is the lock.
func listenSocket(path string) (net.Listener, error) {
	switch info, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	case info.Mode().Type() != fs.ModeSocket:
		return nil, fmt.Errorf("%s is there and is no socket", path)
	default:
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// By then the path may be a newer run's socket; a start removes what is left.
	ln.SetUnlinkOnClose(false)
	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // the door's caller is another user
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// serveAll serves every listener until ctx is cancelled or one fails, then
// drains them all, as serveUntilDone does.
func serveAll(ctx context.Context, all []listener, bodyWait time.Duration, cutUploads func()) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	errc := make(chan error, len(all))
	for _, l := range all {
		go func() {
			err := serveUntilDone(ctx, l.Listener, l.h, bodyWait, cutUploads)
			stop()
			errc <- err
		}()
	}
	var errs []error
	for range all {
		errs = append(errs, <-errc)
	}
	return errors.Join(errs...)
}
