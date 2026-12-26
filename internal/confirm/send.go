package confirm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/settings"
	"github.com/rossetv/archive/internal/tunnel"
)

// Failure is why an email was not sent. Message is a sentence for the person,
// and holds nothing the server said.
type Failure struct {
	Message string
	// oneRecipient says the fault is with this recipient only.
	oneRecipient bool
	// unanswered says the whole message was handed over and no answer came, so
	// the server may have taken it.
	unanswered bool
	step       string
	code       int
}

func (f *Failure) Error() string { return f.Message }

const (
	sayLogin    = "The server refused the login or the password."
	sayUnsafe   = "The server’s security doesn’t match. Try the other choice under Security."
	sayNoAnswer = "Can’t reach the server. Check its name and the port."
	sayOther    = "The email could not be sent. Try again."
	sayVerify   = "Amazon SES has not verified this address yet. See Using Amazon SES? above."
)

type email struct {
	to     string
	ref    string // what the Message-ID is made from
	date   time.Time
	letter letter.Letter
}

// send delivers one email. The error is a *Failure.
func (s *Service) send(ctx context.Context, cfg settings.Confirmations, password string, m email) error {
	if strings.ContainsAny(cfg.From+m.to+cfg.Host, "\r\n") {
		return &Failure{Message: sayOther, step: "address"}
	}
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	fail := func(step string, err error) error { return classify(step, err, cfg, m.to) }

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	var conn net.Conn
	var proxied bool
	var err error
	switch cfg.Security {
	case "starttls", "none":
		conn, proxied, err = s.dialer.Open(ctx, addr, cfg.Security == "none")
	default:
		conn, err = s.dialer.DialTLS(ctx, addr)
	}
	if err != nil {
		return fail("connect", err)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		if proxied {
			err = tunnel.Cut(err, fmt.Sprintf("The proxy at HTTPS_PROXY opened a connection to %s and then closed it. It may only allow some servers or ports, so allow that address in the proxy.", addr))
		}
		return fail("greeting", err)
	}
	if err := c.Hello("localhost"); err != nil {
		return fail("greeting", err)
	}
	if cfg.Security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return &Failure{Message: sayUnsafe, step: "starttls"}
		}
		if err := c.StartTLS(&tls.Config{ServerName: cfg.Host, RootCAs: s.dialer.Roots}); err != nil {
			return fail("starttls", err)
		}
	}
	if cfg.Username != "" {
		if err := c.Auth(&login{user: cfg.Username, password: password}); err != nil {
			return fail("auth", err)
		}
	}
	if err := c.Mail(cfg.From); err != nil {
		return fail("mail", err)
	}
	if err := c.Rcpt(m.to); err != nil {
		return fail("rcpt", err)
	}
	w, err := c.Data()
	if err != nil {
		return fail("data", err)
	}
	if _, err := w.Write(m.bytes(cfg.From)); err != nil {
		return fail("data", err)
	}
	if err := w.Close(); err != nil {
		f := classify("data", err, cfg, m.to)
		var reply *textproto.Error
		f.unanswered = !errors.As(err, &reply)
		return f
	}
	// Accepted; what the server says to the goodbye changes nothing.
	_ = c.Quit()
	return nil
}

// classify words a failed step. The server's own text is read, never repeated.
func classify(step string, err error, cfg settings.Confirmations, to string) *Failure {
	f := &Failure{Message: sayOther, step: step}
	var proxy *tunnel.Error
	var reply *textproto.Error
	var netErr net.Error
	switch {
	case errors.As(err, &proxy):
		f.Message = proxy.Msg
	case errors.As(err, &reply):
		f.code = reply.Code
		switch {
		case reply.Code == 530 && strings.Contains(reply.Msg, "STARTTLS"):
			f.Message = sayUnsafe
		case strings.Contains(reply.Msg, "is not verified"):
			f.Message = sayVerify
			// Amazon names the addresses that failed; ours among them stops all mail.
			f.oneRecipient = !strings.Contains(reply.Msg, cfg.From)
		case strings.Contains(reply.Msg, "Sender address rejected"):
			f.Message = sayFrom(cfg.From)
		case reply.Code == 530 || step == "auth" && reply.Code >= 500:
			f.Message = sayLogin
		case step == "mail" && reply.Code >= 500:
			f.Message = sayFrom(cfg.From)
		case step == "rcpt" && reply.Code != 421:
			f.Message = "The server refused to send to " + to + "."
			f.oneRecipient = true
		}
	case errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		// A TLS alert arrives as a net.OpError too.
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "remote error" {
			f.Message = sayUnsafe
		} else {
			f.Message = sayNoAnswer
		}
	case step == "connect" || step == "starttls":
		// What is left of a handshake: not TLS at all, or a certificate not to be trusted.
		f.Message = sayUnsafe
	}
	return f
}

func sayFrom(from string) string {
	return "The server doesn’t let this login send from " + from + "."
}

// login signs in with PLAIN, or LOGIN where a server offers only that. Unlike
// smtp.PlainAuth it does so without TLS too, which is the person's choice.
type login struct {
	user, password string
	asked          int
}

func (a *login) Start(server *smtp.ServerInfo) (string, []byte, error) {
	var plain, old bool
	for _, m := range server.Auth {
		plain = plain || strings.EqualFold(m, "PLAIN")
		old = old || strings.EqualFold(m, "LOGIN")
	}
	if old && !plain {
		return "LOGIN", nil, nil
	}
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.password), nil
}

func (a *login) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.asked++
	switch a.asked {
	case 1:
		return []byte(a.user), nil
	case 2:
		return []byte(a.password), nil
	}
	return nil, errors.New("the server asked for more than a name and a password")
}

// bytes is the message as it goes over the wire.
func (m email) bytes(from string) []byte {
	sum := sha256.Sum256([]byte(m.ref))
	_, domain, _ := strings.Cut(from, "@")
	var b bytes.Buffer
	header := func(name, value string) { fmt.Fprintf(&b, "%s: %s\r\n", name, value) }
	header("From", (&mail.Address{Name: "Archive", Address: from}).String())
	header("To", (&mail.Address{Address: m.to}).String())
	// A long subject becomes several encoded words, each on a line of its own.
	header("Subject", strings.ReplaceAll(mime.QEncoding.Encode("utf-8", m.letter.Subject), "?= =?", "?=\r\n =?"))
	header("Date", m.date.Format(time.RFC1123Z))
	header("Message-ID", "<"+hex.EncodeToString(sum[:16])+"@"+domain+">")
	header("Auto-Submitted", "auto-generated")
	header("MIME-Version", "1.0")

	// Writing to a bytes.Buffer cannot fail.
	quoted := func(w io.Writer, s string) {
		q := quotedprintable.NewWriter(w)
		_, _ = q.Write([]byte(s))
		_ = q.Close()
	}
	part := func(kind string) textproto.MIMEHeader {
		return textproto.MIMEHeader{"Content-Type": {kind + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}}
	}
	if m.letter.HTML == "" {
		header("Content-Type", "text/plain; charset=utf-8")
		header("Content-Transfer-Encoding", "quoted-printable")
		b.WriteString("\r\n")
		quoted(&b, m.letter.Text)
		return b.Bytes()
	}
	parts := multipart.NewWriter(&b)
	header("Content-Type", "multipart/alternative; boundary="+parts.Boundary())
	b.WriteString("\r\n")
	for _, p := range [][2]string{{"text/plain", m.letter.Text}, {"text/html", m.letter.HTML}} {
		w, _ := parts.CreatePart(part(p[0]))
		quoted(w, p[1])
	}
	_ = parts.Close()
	return b.Bytes()
}
