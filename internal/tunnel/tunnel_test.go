package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProxy answers CONNECT and joins every tunnel to one backend, whatever host was asked for.
type fakeProxy struct {
	url     *url.URL
	backend string
	status  string // the answer's status line, "" to say nothing at all
	early   bool   // send the server's first words together with the answer
	cut     bool   // answer, then close once the client speaks

	mu     sync.Mutex
	target string
	auth   string
}

func startProxy(t *testing.T, p *fakeProxy, tlsCfg *tls.Config) *fakeProxy {
	t.Helper()
	ln := listen(t)
	p.url = &url.URL{Scheme: "http", Host: ln.Addr().String()}
	if tlsCfg != nil {
		ln, p.url.Scheme = tls.NewListener(ln, tlsCfg), "https"
	}
	go accept(ln, p.serve)
	return p
}

func (p *fakeProxy) serve(conn net.Conn) {
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	p.mu.Lock()
	p.target, p.auth = req.Host, req.Header.Get("Proxy-Authorization")
	p.mu.Unlock()
	if p.status == "" {
		_, _ = io.Copy(io.Discard, br)
		return
	}
	answer := []byte("HTTP/1.1 " + p.status + "\r\n\r\n")
	if p.cut {
		_, _ = conn.Write(answer)
		_, _ = br.Read(make([]byte, 4096))
		return
	}
	if !strings.HasPrefix(p.status, "200") {
		_, _ = conn.Write(answer)
		return
	}
	up, err := net.Dial("tcp", p.backend)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	if p.early {
		first := make([]byte, 4096)
		n, err := up.Read(first)
		if err != nil {
			return
		}
		answer = append(answer, first[:n]...)
	}
	if _, err := conn.Write(answer); err != nil {
		return
	}
	go func() { _, _ = io.Copy(up, br); _ = up.Close() }()
	_, _ = io.Copy(conn, up)
}

func (p *fakeProxy) got() (target, auth string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.target, p.auth
}

func (p *fakeProxy) find(*http.Request) (*url.URL, error) { return p.url, nil }

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func accept(ln net.Listener, serve func(net.Conn)) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = conn.Close() }()
			serve(conn)
		}()
	}
}

// greeter serves a server that speaks first.
func greeter(t *testing.T) string {
	t.Helper()
	ln := listen(t)
	go accept(ln, func(c net.Conn) {
		_, _ = c.Write([]byte("hello\n"))
		_, _ = io.Copy(io.Discard, c)
	})
	return ln.Addr().String()
}

// testCert is for 127.0.0.1, example.com and every name under it.
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	srv := httptest.NewTLSServer(nil)
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return srv.TLS.Certificates[0], roots
}

// secure serves TLS and greets with the server name and protocol that were asked for.
func secure(t *testing.T, cert tls.Certificate) string {
	t.Helper()
	ln := tls.NewListener(listen(t), &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"smtp"}})
	go accept(ln, func(c net.Conn) {
		tc := c.(*tls.Conn)
		if tc.Handshake() != nil {
			return
		}
		st := tc.ConnectionState()
		_, _ = tc.Write([]byte(st.ServerName + " " + st.NegotiatedProtocol + "\n"))
		_, _ = io.Copy(io.Discard, tc)
	})
	return ln.Addr().String()
}

func firstLine(t *testing.T, c net.Conn) string {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(line, "\n")
}

func TestAServerIsReachedThroughTheProxy(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			t.Parallel()
			cert, roots := testCert(t)
			var proxyTLS *tls.Config
			if scheme == "https" {
				proxyTLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			p := startProxy(t, &fakeProxy{backend: secure(t, cert), status: "200 Connection established"}, proxyTLS)
			d := &Dialer{Proxy: p.find, Roots: roots}
			c, err := d.DialTLS(ctx, "mail.example.com:465", "smtp")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			if got := firstLine(t, c); got != "mail.example.com smtp" {
				t.Errorf("server name and protocol were %q", got)
			}
			if target, auth := p.got(); target != "mail.example.com:465" || auth != "" {
				t.Errorf("CONNECT to %q with credentials %q", target, auth)
			}

			// What the server says right behind the proxy's answer is the caller's to read.
			p = startProxy(t, &fakeProxy{backend: greeter(t), status: "200 OK", early: true}, proxyTLS)
			d.Proxy = p.find
			plain, proxied, err := d.Open(ctx, "mail.example.com:587", false)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = plain.Close() }()
			if got := firstLine(t, plain); got != "hello" || !proxied {
				t.Errorf("read %q, proxied %t", got, proxied)
			}
		})
	}
}

func TestACertificateForAnotherNameIsRefusedThroughTheProxy(t *testing.T) {
	cert, roots := testCert(t)
	p := startProxy(t, &fakeProxy{backend: secure(t, cert), status: "200 OK"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := (&Dialer{Proxy: p.find, Roots: roots}).DialTLS(ctx, "mail.example.org:465")
	var bad *tls.CertificateVerificationError
	var pe *Error
	if !errors.As(err, &bad) || errors.As(err, &pe) {
		t.Errorf("got %v", err)
	}
}

func TestWhatAProxyFailureSays(t *testing.T) {
	for name, c := range map[string]struct {
		proxy *fakeProxy
		url   string // in place of the fake proxy's address
		clear bool
		want  []string
	}{
		"forbidden":      {proxy: &fakeProxy{status: "403 Forbidden"}, want: []string{"HTTPS_PROXY refused to connect to mail.example.com:993", "403", "Allow that address", "name that server in NO_PROXY"}},
		"wants a login":  {proxy: &fakeProxy{status: "407 Proxy Authentication Required"}, want: []string{"HTTPS_PROXY refused to connect to mail.example.com:993", "407", "password in HTTPS_PROXY", "NO_PROXY"}},
		"server error":   {proxy: &fakeProxy{status: "500 Internal Server Error"}, want: []string{"could not connect to mail.example.com:993", "500", "Check the server and port", "NO_PROXY"}},
		"endless answer": {proxy: &fakeProxy{status: "200 " + strings.Repeat("x", 20000)}, want: []string{"proxy at HTTPS_PROXY could not be reached"}},
		"silent":         {proxy: &fakeProxy{}, want: []string{"proxy at HTTPS_PROXY could not be reached"}},
		// Nothing listens there: a port that a closed server gives back can be another test's a moment later.
		"not listening":  {url: "http://127.0.0.1:1", want: []string{"proxy at HTTPS_PROXY could not be reached"}},
		"another scheme": {url: "socks5://127.0.0.1:1080", want: []string{"socks5", "http://", "NO_PROXY"}},
		"cuts TLS":       {proxy: &fakeProxy{status: "200 OK", cut: true}, want: []string{"proxy at HTTPS_PROXY", "closed it", "some servers or ports"}},
		"clear text":     {proxy: &fakeProxy{status: "200 OK"}, clear: true, want: []string{"HTTPS_PROXY", "Choose TLS or STARTTLS", "NO_PROXY"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var u *url.URL
			var err error
			if c.proxy != nil {
				u = startProxy(t, c.proxy, nil).url
			} else if u, err = url.Parse(c.url); err != nil {
				t.Fatal(err)
			}
			u.User = url.UserPassword("alex", "letmein")
			d := &Dialer{Proxy: func(*http.Request) (*url.URL, error) { return u, nil }}
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			if c.clear {
				_, _, err = d.Open(ctx, "mail.example.com:993", true)
			} else {
				_, err = d.DialTLS(ctx, "mail.example.com:993")
			}
			var pe *Error
			if !errors.As(err, &pe) {
				t.Fatalf("got %v", err)
			}
			for _, w := range c.want {
				if !strings.Contains(pe.Msg, w) {
					t.Errorf("says %q, without %q", pe.Msg, w)
				}
			}
			noCredentials(t, err)
			if c.proxy == nil {
				return
			}
			target, auth := c.proxy.got()
			switch {
			case c.clear && target != "":
				t.Errorf("the proxy was asked for %q", target)
			case !c.clear && auth != "Basic YWxleDpsZXRtZWlu":
				t.Errorf("credentials sent: %q", auth)
			}
		})
	}
}

// noCredentials looks at the error and every cause behind it.
func noCredentials(t *testing.T, err error) {
	t.Helper()
	for ; err != nil; err = errors.Unwrap(err) {
		for _, secret := range []string{"alex", "letmein"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("shows the proxy's credentials: %v", err)
			}
		}
	}
}

func TestAProxyAddressThatCannotBeReadIsNotQuoted(t *testing.T) {
	for name, find := range map[string]func(*http.Request) (*url.URL, error){
		"refused by the parser": func(*http.Request) (*url.URL, error) {
			return nil, errors.New(`invalid proxy address "http://alex:letmein@%"`)
		},
		// Unencoded, the "#" ends the host early and leaves the login in its place.
		"a # in the password": func(*http.Request) (*url.URL, error) { return url.Parse("http://alex:1#letmein@192.0.2.1:3128") },
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_, _, err := (&Dialer{Proxy: find}).Open(ctx, "mail.example.com:993", false)
		if err == nil || !strings.Contains(err.Error(), "not a proxy address") {
			t.Errorf("%s: %v", name, err)
		}
		noCredentials(t, err)
	}
}

// Which hosts HTTPS_PROXY and NO_PROXY cover is the standard library's, so what matters is what it is asked.
func TestAHostNoProxyCoversIsDialledDirectly(t *testing.T) {
	addr := greeter(t)
	var asked string
	d := &Dialer{Proxy: func(r *http.Request) (*url.URL, error) { asked = r.URL.String(); return nil, nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, proxied, err := d.Open(ctx, addr, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if got := firstLine(t, c); got != "hello" || proxied || asked != "https://"+addr {
		t.Errorf("read %q, proxied %t, asked about %q", got, proxied, asked)
	}
}
