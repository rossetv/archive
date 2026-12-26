//go:build dev

package main

// The stand-in must reach nothing outside this machine. All its outgoing HTTP
// goes through a proxy of its own, trusted through a made-up certificate, where
// only the fakes answer, those of Amazon S3 and of a sending server included. A request that goes round the proxy is refused at the
// dial or at the name lookup, and said in the log. The mail client dials by itself,
// so a mail server elsewhere is refused when set or tried, and taken out of the
// settings before the program starts. macOS's sandbox
// also denies every connection that is not to localhost.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/settings"
)

// The Amazon inbox and the sending server of the stand-in, as they are typed in Settings.
const (
	sesRegion = "eu-west-1"
	sesBucket = "example-archive-inbox"
	sesKeyID  = "AKIAIOSFODNN7EXAMPLE"
	sesSecret = "made-up-secret-access-key"
	sesTo     = "docs@inbox.example.com"
	s3Host    = "s3." + sesRegion + ".amazonaws.com"
	smtpHost  = "smtp.example.com"
	smtpFrom  = "archive@example.com"
	smtpPass  = "made-up-app-password"
)

var fakeHosts = []string{"api.openai.com", "api.anthropic.com", team, s3Host}

var (
	bucket = fakes.NewS3(sesBucket, sesRegion, sesKeyID)
	sender *fakes.SMTP // made by wallOff, which holds the certificate it answers with
)

// sandbox re-runs the process (same pid) under macOS's sandbox-exec.
func sandbox() {
	if runtime.GOOS != "darwin" || os.Getenv("STANDIN_SANDBOXED") == "1" {
		return
	}
	self, err := os.Executable()
	must(err)
	const profile = `(version 1)(allow default)(deny network-outbound)(allow network-outbound (remote ip "localhost:*"))`
	env := append(os.Environ(), "STANDIN_SANDBOXED=1")
	must(syscall.Exec("/usr/bin/sandbox-exec", append([]string{"sandbox-exec", "-p", profile, self}, os.Args[1:]...), env))
}

// wallOff builds the wall, once per process and before any request, and returns
// the signer of the fake Cloudflare Access.
func wallOff() (sign func(email string) string) {
	sign, keys := fakeAccess()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "standin"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: append([]string{smtpHost}, fakeHosts...)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	must(err)
	cert, err := x509.ParseCertificate(der)
	must(err)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	x509.SetFallbackRoots(pool)

	tlsConfig := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	web := serveLocal(&http.Server{ReadHeaderTimeout: 10 * time.Second, TLSConfig: tlsConfig,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Host {
			case team:
				keys(w)
			case s3Host:
				bucket.ServeHTTP(w, r)
			default:
				fakeAI(w, r)
			}
		})}, true)
	sender, err = fakes.NewSMTP("tls", tlsConfig)
	must(err)
	allowed := map[string]string{smtpHost + ":465": sender.Addr()}
	for _, h := range fakeHosts {
		allowed[h+":443"] = web
	}
	proxy := serveLocal(&http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: proxyTo(allowed)}, false)
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		must(os.Setenv(k, "http://"+proxy))
	}
	for _, k := range []string{"NO_PROXY", "no_proxy", "ALL_PROXY"} {
		must(os.Unsetenv(k))
	}

	http.DefaultTransport.(*http.Transport).DialContext = onlyLocal
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		log.Print("outgoing REFUSED a name lookup by a request that bypassed the proxy")
		return nil, errors.New("stand-in: no internet")
	}}
	return sign
}

// proxyTo tunnels each faked host and port to its fake and refuses everything else.
func proxyTo(allowed map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || allowed[r.Host] == "" {
			log.Printf("outgoing REFUSED %s %s", r.Method, r.Host)
			http.Error(w, "stand-in: no internet", http.StatusForbidden)
			return
		}
		log.Printf("outgoing %s -> fake", r.Host)
		up, err := net.Dial("tcp", allowed[r.Host])
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		down, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			_ = up.Close()
			return
		}
		_, _ = io.WriteString(down, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() { _, _ = io.Copy(up, buf); _ = up.Close() }()
		_, _ = io.Copy(down, up)
		_ = down.Close()
	}
}

func serveLocal(s *http.Server, useTLS bool) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	go func() {
		if useTLS {
			_ = s.ServeTLS(ln, "", "")
		} else {
			_ = s.Serve(ln)
		}
	}()
	return ln.Addr().String()
}

// onlyLocal is the dialer of the default transport: loopback or nothing.
func onlyLocal(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
		log.Printf("outgoing REFUSED a dial to %s by a request that bypassed the proxy", addr)
		return nil, fmt.Errorf("stand-in: no internet (%s)", addr)
	}
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}

// fakeAccess is a Cloudflare Access of one key: a token signer and the key list.
func fakeAccess() (sign func(email string) string, keys func(http.ResponseWriter)) {
	b64 := base64.RawURLEncoding
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(err)
	sign = func(email string) string {
		h, err := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
		must(err)
		c, err := json.Marshal(map[string]any{"iss": "https://" + team, "aud": []string{audience}, "sub": email, "email": email,
			"iat": time.Now().Unix(), "exp": time.Now().Add(24 * time.Hour).Unix()})
		must(err)
		in := b64.EncodeToString(h) + "." + b64.EncodeToString(c)
		sum := sha256.Sum256([]byte(in))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		must(err)
		return in + "." + b64.EncodeToString(sig)
	}
	keys = func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kid": "k1", "kty": "RSA", "alg": "RS256",
			"n": b64.EncodeToString(key.N.Bytes()), "e": b64.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	}
	return sign, keys
}

// onThisMachine reports whether dialling a mail server of this name stays here;
// an empty one is no server at all.
func onThisMachine(server string) bool {
	server = strings.TrimSpace(server)
	ip := net.ParseIP(server)
	return server == "" || server == "localhost" || (ip != nil && ip.IsLoopback())
}

// guardMail keeps the mail client, which dials by itself, on this machine: the
// program is never given, or asked to try, a server elsewhere.
func guardMail(next http.Handler, saved func(context.Context) (settings.Mail, error)) http.Handler {
	const message = "stand-in: no internet, so the mail server must be on this machine (127.0.0.1)"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var server string
		status, answer := http.StatusBadRequest, any(map[string]string{"error": message})
		route := r.Method + " " + r.URL.Path
		if route == "POST /api/settings/mail/test" && r.ContentLength != 0 {
			route = "PUT /api/settings/mail" // the server to try is in the body
		}
		switch route {
		case "PUT /api/settings/mail":
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			var q struct{ Server, Kind string }
			_ = json.NewDecoder(bytes.NewReader(body)).Decode(&q) // the program refuses what does not parse
			// An Amazon inbox dials no mail server, whatever the mailbox fields still hold.
			if q.Kind != settings.KindSES {
				server = q.Server
			}
		case "POST /api/settings/mail/test", "POST /api/settings/mail/poll":
			m, err := saved(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if !m.IsSES() {
				server = m.Host
			}
			if strings.HasSuffix(r.URL.Path, "/test") {
				status, answer = http.StatusOK, map[string]any{"ok": false, "message": message}
			}
		}
		if onThisMachine(server) {
			next.ServeHTTP(w, r)
			return
		}
		log.Printf("outgoing REFUSED a mail server elsewhere: %q", server)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(answer)
	})
}
