// Package tunnel opens connections to mail services, through an outgoing proxy
// when the environment names one.
package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
)

// maxProxyAnswer bounds what a proxy may say before the tunnel is open.
const maxProxyAnswer = 8 << 10

const orDirect = "or name that server in NO_PROXY to connect directly."

// Error carries the sentence shown to an admin for a fault at the proxy.
// Neither it nor its cause may hold the proxy's credentials.
type Error struct {
	Msg   string
	Cause error
}

func (e *Error) Error() string {
	if e.Cause == nil {
		return e.Msg
	}
	return e.Msg + " (" + e.Cause.Error() + ")"
}

func (e *Error) Unwrap() error { return e.Cause }

func unreachable(cause error) error {
	return &Error{"The proxy at HTTPS_PROXY could not be reached or did not answer. Check that it is running and that HTTPS_PROXY is right.", cause}
}

// Dialer opens connections. Its zero value is ready to use.
type Dialer struct {
	// Proxy stands in for http.ProxyFromEnvironment and Roots for the system's certificates, when set.
	Proxy func(*http.Request) (*url.URL, error)
	Roots *x509.CertPool
}

// Open opens a byte stream to addr, through a proxy when the environment names
// one for it. A clear stream, whose password anyone on the way could read, is not
// sent through one.
func (d *Dialer) Open(ctx context.Context, addr string, clear bool) (conn net.Conn, proxied bool, err error) {
	find := d.Proxy
	if find == nil {
		find = http.ProxyFromEnvironment
	}
	u, err := find(&http.Request{URL: &url.URL{Scheme: "https", Host: addr}})
	// An "@" past the host means an unencoded "/", "?" or "#" in the password,
	// which leaves part of the login where the host should be.
	if err != nil || u != nil && strings.Contains(u.Path+u.RawQuery+u.Fragment, "@") {
		// The cause would quote the variable, credentials and all.
		return nil, false, &Error{Msg: "HTTPS_PROXY is not a proxy address Archive can read. Check it."}
	}
	var nd net.Dialer
	if u == nil {
		conn, err = nd.DialContext(ctx, "tcp", addr)
		return conn, false, err
	}
	port := u.Port()
	switch {
	case clear:
		return nil, true, &Error{Msg: "Archive does not send the mail password unencrypted through the proxy at HTTPS_PROXY. Choose TLS or STARTTLS, " + orDirect}
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, true, &Error{Msg: fmt.Sprintf("HTTPS_PROXY names a %s proxy, and mail needs an http:// or https:// one. Change HTTPS_PROXY, %s", u.Scheme, orDirect)}
	case port == "" && u.Scheme == "http":
		port = "80"
	case port == "":
		port = "443"
	}
	conn, err = nd.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return nil, true, unreachable(err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	raw := conn
	if u.Scheme == "https" {
		tc := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), RootCAs: d.Roots})
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, true, unreachable(err)
		}
		conn = tc
	}
	if err := connect(conn, u.User, addr); err != nil {
		_ = raw.Close()
		return nil, true, err
	}
	return conn, true, nil
}

// DialTLS opens a connection to addr that is encrypted from the start, offering
// protos to the server. ctx bounds the opening only.
func (d *Dialer) DialTLS(ctx context.Context, addr string, protos ...string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	conn, proxied, err := d.Open(ctx, addr, false)
	if err != nil {
		return nil, err
	}
	tc := tls.Client(conn, &tls.Config{ServerName: host, NextProtos: protos, RootCAs: d.Roots})
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		if proxied {
			err = Cut(err, fmt.Sprintf("The proxy at HTTPS_PROXY opened a connection to %s and then closed it. It may only allow some servers or ports, so allow that address in the proxy.", addr))
		}
		return nil, err
	}
	return tc, nil
}

// connect asks the proxy at the other end of conn to join it to addr.
func connect(conn net.Conn, user *url.Userinfo, addr string) error {
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: addr}, Host: addr, Header: http.Header{}}
	if user != nil {
		pw, _ := user.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user.Username()+":"+pw)))
	}
	if err := req.Write(conn); err != nil {
		return unreachable(err)
	}
	// A byte at a time: what follows the answer is the server's and must stay unread.
	var head []byte
	for b := make([]byte, 1); !bytes.HasSuffix(head, []byte("\n\r\n")) && !bytes.HasSuffix(head, []byte("\n\n")); {
		if len(head) == maxProxyAnswer {
			return unreachable(errors.New("its answer is too long"))
		}
		if _, err := io.ReadFull(conn, b); err != nil {
			return unreachable(err)
		}
		head = append(head, b[0])
	}
	res, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(head)), req)
	if err != nil {
		return unreachable(errors.New("its answer is not HTTP"))
	}
	// The status text is ours: the proxy's own words are not shown.
	status := fmt.Sprintf("%d %s", res.StatusCode, http.StatusText(res.StatusCode))
	switch {
	case res.StatusCode == http.StatusProxyAuthRequired:
		return &Error{Msg: fmt.Sprintf("The proxy at HTTPS_PROXY refused to connect to %s (%s). Put the proxy's user name and password in HTTPS_PROXY, %s", addr, status, orDirect)}
	case res.StatusCode >= http.StatusInternalServerError:
		return &Error{Msg: fmt.Sprintf("The proxy at HTTPS_PROXY could not connect to %s (%s). Check the server and port, %s", addr, status, orDirect)}
	case res.StatusCode < 200 || res.StatusCode > 299:
		return &Error{Msg: fmt.Sprintf("The proxy at HTTPS_PROXY refused to connect to %s (%s). Allow that address in the proxy, %s", addr, status, orDirect)}
	}
	return nil
}

// Cut puts a tunnel that was closed down to the proxy, as an Error saying msg,
// and leaves other errors as they are.
func Cut(err error, msg string) error {
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, syscall.EPIPE) {
		return err
	}
	return &Error{msg, err}
}
