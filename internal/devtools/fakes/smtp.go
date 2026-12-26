package fakes

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"time"
)

// SMTPMode is what the fake sending server refuses.
type SMTPMode string

const (
	SMTPOK           SMTPMode = "ok"
	SMTPBadLogin     SMTPMode = "badlogin"     // 535 to AUTH
	SMTPBadSender    SMTPMode = "badsender"    // 553 to MAIL FROM
	SMTPBadRecipient SMTPMode = "badrecipient" // 550 to RCPT TO
	SMTPNotVerified  SMTPMode = "notverified"  // Amazon SES's 554 once the message has been sent
	SMTPDown         SMTPMode = "down"         // the connection closes without a greeting
)

// Sent is a message the server accepted. Its line ends are LF.
type Sent struct {
	From       string   // the envelope's sender
	To         []string // the envelope's recipients
	Subject    string   // decoded
	Header     mail.Header
	Text, HTML string
	Login      string // "" where the client did not sign in
	Password   string
	TLS        bool
	Raw        []byte
}

// SMTP is a sending server on 127.0.0.1.
type SMTP struct {
	// Roots trusts the server's own certificate, which is for 127.0.0.1, example.com and every
	// name under it. It is nil where the caller brought a certificate.
	Roots *x509.CertPool

	security string
	tlsCfg   *tls.Config
	ln       net.Listener

	mu          sync.Mutex
	mode        SMTPMode
	mechanisms  []string
	sent        []Sent
	connections int
	conns       map[net.Conn]bool
}

// NewSMTP listens on a free port. security is "tls", "starttls" or "none"; cfg may be nil.
func NewSMTP(security string, cfg *tls.Config) (*SMTP, error) {
	if !slices.Contains([]string{"tls", "starttls", "none"}, security) {
		return nil, fmt.Errorf("unknown security %q", security)
	}
	s := &SMTP{security: security, tlsCfg: cfg, mode: SMTPOK, mechanisms: []string{"PLAIN", "LOGIN"}, conns: map[net.Conn]bool{}}
	if cfg == nil {
		srv := httptest.NewTLSServer(nil)
		defer srv.Close()
		s.tlsCfg = &tls.Config{Certificates: srv.TLS.Certificates[:1], MinVersion: tls.VersionTLS12}
		s.Roots = x509.NewCertPool()
		s.Roots.AddCert(srv.Certificate())
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s.ln = ln
	go s.accept()
	return s, nil
}

// Addr is the host and port to connect to.
func (s *SMTP) Addr() string { return s.ln.Addr().String() }

// Port is the port alone.
func (s *SMTP) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// Close stops the server and drops its connections.
func (s *SMTP) Close() {
	_ = s.ln.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		_ = c.Close()
	}
}

// SetMode changes what the server does from the next command on.
func (s *SMTP) SetMode(m SMTPMode) error {
	if !slices.Contains([]SMTPMode{SMTPOK, SMTPBadLogin, SMTPBadSender, SMTPBadRecipient, SMTPNotVerified, SMTPDown}, m) {
		return fmt.Errorf("unknown SMTP mode %q", m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = m
	return nil
}

// SetMechanisms sets the ways to sign in that are offered, "PLAIN" and "LOGIN" to start with.
func (s *SMTP) SetMechanisms(m ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mechanisms = m
}

// Sent is what has been accepted, oldest first.
func (s *SMTP) Sent() []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sent)
}

// Connections counts every connection made, refused ones too.
func (s *SMTP) Connections() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connections
}

func (s *SMTP) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.connections++
		s.conns[conn] = true
		down := s.mode == SMTPDown
		s.mu.Unlock()
		go func() {
			if !down {
				s.serve(conn)
			}
			_ = conn.Close()
			s.mu.Lock()
			delete(s.conns, conn)
			s.mu.Unlock()
		}()
	}
}

func (s *SMTP) is(m SMTPMode) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode == m
}

func (s *SMTP) offered() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.mechanisms)
}

func (s *SMTP) serve(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	var secured bool
	if s.security == "tls" {
		conn, secured = tls.Server(conn, s.tlsCfg), true
	}
	tp := textproto.NewConn(conn)
	say := func(line string) bool { return tp.PrintfLine("%s", line) == nil }
	// ask sends a challenge and decodes what the client answers it with.
	ask := func(challenge string) (string, bool) {
		if !say("334 " + base64.StdEncoding.EncodeToString([]byte(challenge))) {
			return "", false
		}
		line, err := tp.ReadLine()
		b, bad := base64.StdEncoding.DecodeString(line)
		return string(b), err == nil && bad == nil
	}
	var m Sent
	var mailing bool
	if !say("220 smtp.example.com ESMTP") {
		return
	}
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		verb = strings.ToUpper(verb)
		if s.security == "starttls" && !secured && (verb == "AUTH" || verb == "MAIL") {
			if !say("530 Must issue a STARTTLS command first") {
				return
			}
			continue
		}
		reply := "250 Ok"
		switch verb {
		case "EHLO":
			lines := []string{"smtp.example.com", "8BITMIME"}
			if s.security == "starttls" && !secured {
				lines = append(lines, "STARTTLS")
			} else if offered := s.offered(); len(offered) > 0 {
				lines = append(lines, "AUTH "+strings.Join(offered, " "))
			}
			for _, l := range lines[:len(lines)-1] {
				if !say("250-" + l) {
					return
				}
			}
			reply = "250 " + lines[len(lines)-1]
		case "HELO", "NOOP":
		case "STARTTLS":
			if s.security != "starttls" || secured {
				reply = "502 Command not implemented"
				break
			}
			if !say("220 Ready to start TLS") {
				return
			}
			conn, secured = tls.Server(conn, s.tlsCfg), true
			tp, m, mailing = textproto.NewConn(conn), Sent{}, false
			continue
		case "AUTH":
			mechanism, first, _ := strings.Cut(arg, " ")
			mechanism = strings.ToUpper(mechanism)
			if !slices.Contains(s.offered(), mechanism) {
				reply = "504 Unrecognized authentication type"
				break
			}
			initial, bad := base64.StdEncoding.DecodeString(first)
			if bad != nil {
				reply = "501 Syntax error in parameters"
				break
			}
			value, ok := string(initial), true
			var user, password string
			if mechanism == "PLAIN" {
				if first == "" {
					value, ok = ask("")
				}
				parts := strings.Split(value, "\x00")
				if ok = ok && len(parts) == 3; ok {
					user, password = parts[1], parts[2]
				}
			} else {
				if first == "" {
					value, ok = ask("Username:")
				}
				user = value
				if ok {
					password, ok = ask("Password:")
				}
			}
			switch {
			case !ok:
				reply = "501 Syntax error in parameters"
			case s.is(SMTPBadLogin):
				reply = "535 Authentication Credentials Invalid"
			default:
				m.Login, m.Password = user, password
				reply = "235 Authentication successful"
			}
		case "MAIL":
			m.From, m.To, mailing = path(arg), nil, true
			if s.is(SMTPBadSender) {
				mailing = false
				reply = "553 5.7.1 <" + m.From + ">: Sender address rejected: not owned by this login"
			}
		case "RCPT":
			to := path(arg)
			switch {
			case !mailing:
				reply = "503 Bad sequence of commands"
			case s.is(SMTPBadRecipient):
				reply = "550 5.1.1 <" + to + ">: Recipient address rejected: User unknown"
			default:
				m.To = append(m.To, to)
			}
		case "DATA":
			if len(m.To) == 0 {
				reply = "503 Bad sequence of commands"
				break
			}
			if !say("354 End data with <CR><LF>.<CR><LF>") {
				return
			}
			raw, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			reply = s.take(m, raw, secured)
			m.To, mailing = nil, false
		case "RSET":
			m.To, mailing = nil, false
		case "QUIT":
			say("221 Bye")
			return
		default:
			reply = "502 Command not implemented"
		}
		if !say(reply) {
			return
		}
	}
}

// path is the address in "FROM:<a@example.com> BODY=8BITMIME".
func path(arg string) string {
	_, after, _ := strings.Cut(arg, "<")
	address, _, _ := strings.Cut(after, ">")
	return address
}

// take reads a message into what was sent, and says what the server answers.
func (s *SMTP) take(m Sent, raw []byte, secured bool) string {
	if s.is(SMTPNotVerified) {
		return "554 Message rejected: Email address is not verified. The following identities failed the check in region EU-WEST-1: " + strings.Join(m.To, ", ")
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return "554 Transaction failed: the message cannot be read"
	}
	m.Raw, m.TLS, m.Header = raw, secured, msg.Header
	if m.Subject, err = new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject")); err != nil {
		return "554 Transaction failed: the subject cannot be read"
	}
	if err := m.body(textproto.MIMEHeader(msg.Header), msg.Body); err != nil {
		return "554 Transaction failed: the body cannot be read"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m)
	return "250 Ok"
}

// body finds the plain text and the HTML in a part and the parts inside it.
func (m *Sent) body(h textproto.MIMEHeader, r io.Reader) error {
	kind, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if h.Get("Content-Type") == "" {
		kind, err = "text/plain", nil
	}
	if err != nil {
		return err
	}
	if strings.HasPrefix(kind, "multipart/") {
		parts := multipart.NewReader(r, params["boundary"])
		for {
			// NextRawPart leaves the encoding to the code below.
			p, err := parts.NextRawPart()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			if err := m.body(p.Header, p); err != nil {
				return err
			}
		}
	}
	switch strings.ToLower(h.Get("Content-Transfer-Encoding")) {
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r)
	}
	b, err := io.ReadAll(r)
	switch kind {
	case "text/plain":
		m.Text += string(b)
	case "text/html":
		m.HTML += string(b)
	}
	return err
}
