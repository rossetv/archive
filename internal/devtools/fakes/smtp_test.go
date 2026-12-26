package fakes

import (
	"crypto/tls"
	"errors"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
)

const letter = "Subject: =?utf-8?q?Filed:_Caf=C3=A9?=\r\n" +
	"Content-Type: multipart/alternative; boundary=b\r\n\r\n" +
	"--b\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\ncaf=C3=A9\r\n" +
	"--b\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\nPHA+aGk8L3A+\r\n--b--\r\n"

// send does what a client does, with whichever way of signing in it is given.
func send(s *SMTP, security string, auth smtp.Auth) error {
	cfg := &tls.Config{RootCAs: s.Roots, ServerName: "127.0.0.1"}
	var conn net.Conn
	var err error
	if security == "tls" {
		conn, err = tls.Dial("tcp", s.Addr(), cfg)
	} else {
		conn, err = net.Dial("tcp", s.Addr())
	}
	if err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, "127.0.0.1")
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = c.Close() }()
	if security == "starttls" {
		if err := c.StartTLS(cfg); err != nil {
			return err
		}
	}
	if err := c.Auth(auth); err != nil {
		return err
	}
	if err := c.Mail("archive@example.com"); err != nil {
		return err
	}
	if err := c.Rcpt("alex@example.com"); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(letter)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

type loginAuth struct{}

func (loginAuth) Start(*smtp.ServerInfo) (string, []byte, error) { return "LOGIN", nil, nil }

func (loginAuth) Next(challenge []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	if string(challenge) == "Username:" {
		return []byte("sam"), nil
	}
	return []byte("made-up"), nil
}

var plain = smtp.PlainAuth("", "sam", "made-up", "127.0.0.1")

func newSMTP(t *testing.T, security string) *SMTP {
	t.Helper()
	s, err := NewSMTP(security, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestSMTPKeepsWhatItAccepts(t *testing.T) {
	t.Parallel()
	for security, auth := range map[string]smtp.Auth{"tls": plain, "starttls": loginAuth{}, "none": plain} {
		s := newSMTP(t, security)
		if err := send(s, security, auth); err != nil {
			t.Fatalf("%s: %v", security, err)
		}
		got := s.Sent()
		if len(got) != 1 {
			t.Fatalf("%s: %d sent", security, len(got))
		}
		m := got[0]
		if m.From != "archive@example.com" || len(m.To) != 1 || m.To[0] != "alex@example.com" || m.Subject != "Filed: Café" ||
			m.Text != "café" || m.HTML != "<p>hi</p>" || m.Login != "sam" || m.Password != "made-up" || m.TLS != (security != "none") {
			t.Errorf("%s: %+v", security, m)
		}
	}
}

func TestSMTPModes(t *testing.T) {
	t.Parallel()
	for mode, want := range map[SMTPMode]struct {
		code  int
		words string
	}{
		SMTPBadLogin:     {535, "Authentication Credentials Invalid"},
		SMTPBadSender:    {553, "Sender address rejected"},
		SMTPBadRecipient: {550, "Recipient address rejected"},
		SMTPNotVerified:  {554, "Email address is not verified"},
		SMTPDown:         {},
	} {
		s := newSMTP(t, "tls")
		if err := s.SetMode(mode); err != nil {
			t.Fatal(err)
		}
		err := send(s, "tls", plain)
		var refused *textproto.Error
		switch {
		case err == nil || len(s.Sent()) != 0:
			t.Errorf("%s: sent", mode)
		case want.code == 0:
			if errors.As(err, &refused) {
				t.Errorf("%s: answered %v", mode, err)
			}
		case !errors.As(err, &refused) || refused.Code != want.code || !strings.Contains(refused.Msg, want.words):
			t.Errorf("%s: %v", mode, err)
		}
	}
}

func TestSMTPWithSTARTTLSWantsItFirst(t *testing.T) {
	t.Parallel()
	s := newSMTP(t, "starttls")
	if err := send(s, "none", plain); err == nil || len(s.Sent()) != 0 {
		t.Errorf("sent without TLS: %v", err)
	}
}
