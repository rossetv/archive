//go:build dev

package main

import (
	"bytes"
	"net"
	"sync"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

type mailServer struct {
	mu   sync.Mutex
	mode string
	user *imapmemserver.User
	is   *imapserver.Server
	ln   net.Listener
	addr string
	port int
}

func mailbox(password string) *mailServer {
	good, bad := imapmemserver.New(), imapmemserver.New() // bad has no users, so every login fails
	m := &mailServer{mode: "ok", user: imapmemserver.NewUser(mailLogin, password)}
	_ = m.user.Create("INBOX", nil)
	good.AddUser(m.user)
	m.is = imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.mode == "badpassword" {
				return bad.NewSession(), nil, nil
			}
			return good.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}},
		InsecureAuth: true,
	})
	m.addr = "127.0.0.1:0"
	m.listen()
	m.port = m.ln.Addr().(*net.TCPAddr).Port
	m.addr = m.ln.Addr().String()
	return m
}

func (m *mailServer) listen() {
	ln, err := net.Listen("tcp", m.addr)
	must(err)
	m.ln = ln
	go func() { _ = m.is.Serve(ln) }()
}

// set switches between ok, down (nothing listens) and badpassword.
func (m *mailServer) set(mode string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case mode == "down" && m.ln != nil:
		_ = m.ln.Close()
		m.ln = nil
	case mode != "down" && m.ln == nil:
		m.listen()
	}
	m.mode = mode
}

// append puts a message in the inbox directly, so it works while the server is "down".
func (m *mailServer) append(msg []byte) {
	_, err := m.user.Append("INBOX", bytes.NewReader(msg), &imap.AppendOptions{})
	must(err)
}
