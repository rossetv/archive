package mail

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

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

// fakeProxy answers CONNECT and joins every tunnel to one backend, whatever host was asked for.
type fakeProxy struct {
	url     *url.URL
	backend string
	status  string // the answer's status line, "" to say nothing at all
	early   bool   // send the server's first words together with the answer
	cut     bool   // answer, say greet, then close once the client speaks
	greet   string

	mu     sync.Mutex
	target string
	auth   string
}

func startProxy(t *testing.T, p *fakeProxy, tlsCfg *tls.Config) *fakeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.url = &url.URL{Scheme: "http", Host: ln.Addr().String()}
	if tlsCfg != nil {
		ln, p.url.Scheme = tls.NewListener(ln, tlsCfg), "https"
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(conn)
		}
	}()
	return p
}

func (p *fakeProxy) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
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
		_, _ = conn.Write(append(answer, p.greet...))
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

// testCert is for 127.0.0.1, example.com and every name under it.
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	srv := httptest.NewTLSServer(nil)
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return srv.TLS.Certificates[0], roots
}

// secureIMAP serves a mailbox with implicit TLS or STARTTLS, and says which server name was asked for.
func secureIMAP(t *testing.T, cert tls.Certificate, security string) (addr string, sni func() string) {
	t.Helper()
	var mu sync.Mutex
	var name string
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		mu.Lock()
		defer mu.Unlock()
		name = h.ServerName
		return nil, nil
	}}
	mem := imapmemserver.New()
	u := imapmemserver.NewUser("bot", "hunter2")
	_ = u.Create("INBOX", nil)
	mem.AddUser(u)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	opts := &imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps: imap.CapSet{imap.CapIMAP4rev1: {}},
	}
	if security == "tls" {
		ln, opts.InsecureAuth = tls.NewListener(ln, cfg), true
	} else {
		opts.TLSConfig = cfg
	}
	is := imapserver.New(opts)
	go func() { _ = is.Serve(ln) }()
	t.Cleanup(func() { _ = is.Close() })
	return ln.Addr().String(), func() string {
		mu.Lock()
		defer mu.Unlock()
		return name
	}
}

// through sends the service's connections to a proxy.
func (e *env) through(p *fakeProxy) {
	e.svc.proxy = func(*http.Request) (*url.URL, error) { return p.url, nil }
}

// try tests settings for a mail server that only the proxy can reach.
func (e *env) try(ctx context.Context, host, security string, port int) error {
	e.t.Helper()
	if err := e.svc.Secrets.Set(ctx, secrets.MailPassword, host, "hunter2"); err != nil {
		e.t.Fatal(err)
	}
	_, err := e.svc.TestConfig(ctx, settings.Mail{Host: host, Port: port, Security: security, Username: "bot", ReadFolder: "INBOX"}, nil)
	return err
}

func TestMailIsReachedThroughTheProxy(t *testing.T) {
	for _, security := range []string{"tls", "starttls"} {
		for _, scheme := range []string{"http", "https"} {
			t.Run(security+" "+scheme, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				cert, roots := testCert(t)
				e.svc.roots = roots
				backend, sni := secureIMAP(t, cert, security)
				var proxyTLS *tls.Config
				if scheme == "https" {
					proxyTLS = &tls.Config{Certificates: []tls.Certificate{cert}}
				}
				p := startProxy(t, &fakeProxy{backend: backend, status: "200 Connection established", early: security == "starttls"}, proxyTLS)
				e.through(p)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := e.try(ctx, "mail.example.com", security, 993); err != nil {
					t.Fatalf("%v (%v)", err, context.Cause(ctx))
				}
				if target, auth := p.got(); target != "mail.example.com:993" || auth != "" {
					t.Errorf("CONNECT to %q with credentials %q", target, auth)
				}
				if sni() != "mail.example.com" {
					t.Errorf("server name sent was %q", sni())
				}
			})
		}
	}
}

func TestACertificateForAnotherNameIsRefusedThroughTheProxy(t *testing.T) {
	for _, security := range []string{"tls", "starttls"} {
		e := newEnv(t)
		cert, roots := testCert(t)
		e.svc.roots = roots
		backend, _ := secureIMAP(t, cert, security)
		e.through(startProxy(t, &fakeProxy{backend: backend, status: "200 OK"}, nil))
		err := e.try(context.Background(), "mail.example.org", security, 993)
		var bad *tls.CertificateVerificationError
		if !errors.As(err, &bad) {
			t.Errorf("%s: %v", security, err)
		}
	}
}

func TestWhatAProxyFailureSays(t *testing.T) {
	for name, c := range map[string]struct {
		proxy    *fakeProxy
		url      string // in place of the fake proxy's address
		security string
		want     []string
		unasked  bool // the proxy is not to be contacted
	}{
		"forbidden":      {proxy: &fakeProxy{status: "403 Forbidden"}, want: []string{"HTTPS_PROXY refused to connect to mail.example.com:993", "403", "Allow that address", "NO_PROXY"}},
		"wants a login":  {proxy: &fakeProxy{status: "407 Proxy Authentication Required"}, want: []string{"HTTPS_PROXY refused to connect to mail.example.com:993", "407", "password in HTTPS_PROXY", "NO_PROXY"}},
		"server error":   {proxy: &fakeProxy{status: "500 Internal Server Error"}, want: []string{"could not connect to mail.example.com:993", "500"}},
		"bad gateway":    {proxy: &fakeProxy{status: "502 Bad Gateway"}, want: []string{"could not connect to mail.example.com:993", "502", "Check the server and port", "NO_PROXY"}},
		"unavailable":    {proxy: &fakeProxy{status: "503 Service Unavailable"}, want: []string{"could not connect to mail.example.com:993", "503"}},
		"gateway timed":  {proxy: &fakeProxy{status: "504 Gateway Timeout"}, want: []string{"could not connect to mail.example.com:993", "504"}},
		"endless answer": {proxy: &fakeProxy{status: "200 " + strings.Repeat("x", 20000)}, want: []string{"proxy at HTTPS_PROXY could not be reached"}},
		"silent":         {proxy: &fakeProxy{}, want: []string{"proxy at HTTPS_PROXY could not be reached"}},
		// Nothing listens there: a port that a closed server gives back can be another test's a moment later.
		"not listening":  {url: "http://127.0.0.1:1", want: []string{"proxy at HTTPS_PROXY could not be reached"}},
		"another scheme": {url: "socks5://127.0.0.1:1080", want: []string{"socks5", "http://", "NO_PROXY"}},
		"cuts STARTTLS":  {proxy: &fakeProxy{status: "200 OK", cut: true, greet: "* OK ready\r\n"}, security: "starttls", want: []string{"HTTPS_PROXY closed the connection during STARTTLS", "port 993"}},
		"cuts TLS":       {proxy: &fakeProxy{status: "200 OK", cut: true}, want: []string{"proxy at HTTPS_PROXY", "closed it", "some servers or ports"}},
		"clear text":     {proxy: &fakeProxy{status: "200 OK"}, security: "none", unasked: true, want: []string{"HTTPS_PROXY", "Choose TLS or STARTTLS", "NO_PROXY"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			var u *url.URL
			var err error
			if c.proxy != nil {
				u = startProxy(t, c.proxy, nil).url
			} else if u, err = url.Parse(c.url); err != nil {
				t.Fatal(err)
			}
			u.User = url.UserPassword("alex", "letmein")
			e.svc.proxy = func(*http.Request) (*url.URL, error) { return u, nil }
			if c.security == "" {
				c.security = "tls"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			started := time.Now()
			err = e.try(ctx, "mail.example.com", c.security, 993)
			if err == nil {
				t.Fatal("passed")
			}
			if took := time.Since(started); took > 3*time.Second {
				t.Errorf("took %s", took)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("says %q, without %q", err, w)
				}
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), "letmein") {
					t.Errorf("shows the proxy's password: %v", e)
				}
			}
			if c.unasked {
				if target, _ := c.proxy.got(); target != "" {
					t.Errorf("the proxy was asked for %q", target)
				}
			} else if c.proxy != nil {
				if _, auth := c.proxy.got(); auth != "Basic YWxleDpsZXRtZWlu" {
					t.Errorf("credentials sent: %q", auth)
				}
			}
		})
	}
}

func TestAProxyRefusalIsShownInTheMailStatus(t *testing.T) {
	e := newEnv(t)
	e.through(startProxy(t, &fakeProxy{status: "403 Forbidden"}, nil))
	e.svc.Health = health.New()
	cfg, err := e.svc.Settings.Mail(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Security = "tls"
	if err := e.svc.Settings.Put(context.Background(), settings.KeyMail, cfg); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Test(context.Background()); err == nil {
		t.Fatal("passed")
	}
	st, err := e.svc.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "error" || !strings.Contains(st.Message, "proxy at HTTPS_PROXY refused") {
		t.Errorf("status %q: %q", st.State, st.Message)
	}
	card := e.svc.Health.Snapshot()[0]
	if explain := health.Explanation(health.Mail, card.Fault); card.Message != st.Message || strings.Contains(explain, "login") || !strings.Contains(explain, "proxy") {
		t.Errorf("card says %q, then %q", card.Message, explain)
	}
}

func TestAPortInTheServerNameIsSaidBeforeAnythingIsDialled(t *testing.T) {
	e := newEnv(t)
	asked := false
	e.svc.proxy = func(*http.Request) (*url.URL, error) { asked = true; return nil, nil }
	for _, host := range []string{"mail.example.com:993", "[2001:db8::1]:993"} {
		err := e.try(context.Background(), host, "tls", 993)
		if err == nil || !strings.Contains(err.Error(), "port field") {
			t.Errorf("%s: %v", host, err)
		}
	}
	if asked {
		t.Error("went on to dial")
	}
}

func TestAConnectionThatClosesIsNotCalledARefusedLogin(t *testing.T) {
	for name, answers := range map[string][]string{"at the login": nil, "at the folder": {"OK done"}} {
		e := newEnv(t)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			br := bufio.NewReader(conn)
			_, _ = conn.Write([]byte("* OK ready\r\n"))
			for _, a := range answers {
				line, _ := br.ReadString('\n')
				tag, _, _ := strings.Cut(line, " ")
				_, _ = conn.Write([]byte(tag + " " + a + "\r\n"))
			}
			_, _ = br.ReadString('\n')
		}()
		err = e.try(context.Background(), "127.0.0.1", "none", ln.Addr().(*net.TCPAddr).Port)
		if err == nil || !strings.Contains(err.Error(), "connection closed") || strings.Contains(err.Error(), "password") || strings.Contains(err.Error(), "folder name") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Which hosts HTTPS_PROXY and NO_PROXY cover is the standard library's, so what matters is what it is asked.
func TestAHostNoProxyCoversIsDialledDirectly(t *testing.T) {
	e := newEnv(t)
	var asked string
	e.svc.proxy = func(r *http.Request) (*url.URL, error) { asked = r.URL.String(); return nil, nil }
	if err := e.svc.Test(context.Background()); err != nil {
		t.Fatal(err)
	}
	if asked != "https://"+e.addr {
		t.Errorf("asked about %q", asked)
	}
}
