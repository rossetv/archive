package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
)

// maxProxyAnswer bounds what a proxy may say before the tunnel is open.
const maxProxyAnswer = 8 << 10

const orDirect = "or name the mail server in NO_PROXY to connect directly."

// proxyError carries the sentence shown to an admin for a fault at the proxy.
// Neither it nor its cause may hold the proxy's credentials.
type proxyError struct {
	msg   string
	cause error
}

func (e *proxyError) Error() string {
	if e.cause == nil {
		return e.msg
	}
	return e.msg + " (" + e.cause.Error() + ")"
}
func (e *proxyError) Unwrap() error { return e.cause }

func unreachableProxy(cause error) error {
	return &proxyError{"The proxy at HTTPS_PROXY could not be reached or did not answer. Check that it is running and that HTTPS_PROXY is right.", cause}
}

// open opens a byte stream to addr, through a proxy when the environment names
// one for it. A clear stream, whose password anyone on the way could read, is not
// sent through one.
func (s *Service) open(ctx context.Context, addr string, clear bool) (conn net.Conn, proxied bool, err error) {
	find := s.proxy
	if find == nil {
		find = http.ProxyFromEnvironment
	}
	u, err := find(&http.Request{URL: &url.URL{Scheme: "https", Host: addr}})
	if err != nil {
		// The cause quotes the variable, credentials and all.
		return nil, false, &proxyError{msg: "HTTPS_PROXY is not a proxy address Archive can read. Check it."}
	}
	var d net.Dialer
	if u == nil {
		conn, err = d.DialContext(ctx, "tcp", addr)
		return conn, false, err
	}
	port := u.Port()
	switch {
	case clear:
		return nil, true, &proxyError{msg: "Archive does not send the mail password unencrypted through the proxy at HTTPS_PROXY. Choose TLS or STARTTLS, " + orDirect}
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, true, &proxyError{msg: fmt.Sprintf("HTTPS_PROXY names a %s proxy, and mail needs an http:// or https:// one. Change HTTPS_PROXY, %s", u.Scheme, orDirect)}
	case port == "" && u.Scheme == "http":
		port = "80"
	case port == "":
		port = "443"
	}
	conn, err = d.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return nil, true, unreachableProxy(err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	raw := conn
	if u.Scheme == "https" {
		tc := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), RootCAs: s.roots})
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, true, unreachableProxy(err)
		}
		conn = tc
	}
	if err := tunnel(conn, u.User, addr); err != nil {
		_ = raw.Close()
		return nil, true, err
	}
	return conn, true, nil
}

// tunnel asks the proxy at the other end of conn to join it to addr.
func tunnel(conn net.Conn, user *url.Userinfo, addr string) error {
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: addr}, Host: addr, Header: http.Header{}}
	if user != nil {
		pw, _ := user.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user.Username()+":"+pw)))
	}
	if err := req.Write(conn); err != nil {
		return unreachableProxy(err)
	}
	// A byte at a time: what follows the answer is the mail server's and must stay unread.
	var head []byte
	for b := make([]byte, 1); !bytes.HasSuffix(head, []byte("\n\r\n")) && !bytes.HasSuffix(head, []byte("\n\n")); {
		if len(head) == maxProxyAnswer {
			return unreachableProxy(errors.New("its answer is too long"))
		}
		if _, err := io.ReadFull(conn, b); err != nil {
			return unreachableProxy(err)
		}
		head = append(head, b[0])
	}
	res, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(head)), req)
	if err != nil {
		return unreachableProxy(errors.New("its answer is not HTTP"))
	}
	// The status text is ours: the proxy's own words are not shown.
	status := fmt.Sprintf("%d %s", res.StatusCode, http.StatusText(res.StatusCode))
	switch {
	case res.StatusCode == http.StatusProxyAuthRequired:
		return &proxyError{msg: fmt.Sprintf("The proxy at HTTPS_PROXY refused to connect to %s (%s). Put the proxy's user name and password in HTTPS_PROXY, %s", addr, status, orDirect)}
	case res.StatusCode >= http.StatusBadGateway && res.StatusCode <= http.StatusGatewayTimeout:
		return &proxyError{msg: fmt.Sprintf("The proxy at HTTPS_PROXY could not connect to %s (%s). Check the server and port, %s", addr, status, orDirect)}
	case res.StatusCode < 200 || res.StatusCode > 299:
		return &proxyError{msg: fmt.Sprintf("The proxy at HTTPS_PROXY refused to connect to %s (%s). Allow that address in the proxy, %s", addr, status, orDirect)}
	}
	return nil
}

// cut puts a tunnel that was closed down to the proxy, and leaves other errors as they are.
func cut(err error, msg string) error {
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, syscall.EPIPE) {
		return err
	}
	return &proxyError{msg, err}
}
