//go:build dev

package main

import (
	"bytes"
	"net"
	"sync"
	"time"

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

const (
	inbox           = "INBOX"
	processedFolder = "Processed"
)

func mailbox(password string) *mailServer {
	good, bad := imapmemserver.New(), imapmemserver.New() // bad has no users, so every login fails
	m := &mailServer{mode: "ok", user: imapmemserver.NewUser(mailLogin, password)}
	_ = m.user.Create(inbox, nil)
	good.AddUser(m.user)
	// The inbox is new on every start and its UIDs begin again at 1, so it must not
	// keep the UIDVALIDITY under which a kept database has marked those handled.
	// In tenths of a second, as a folder can be started twice within one.
	validity := uint32(time.Now().UnixMilli() / 100)
	m.is = imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.mode == "badpassword" {
				return bad.NewSession(), nil, nil
			}
			return session{good.NewSession().(imapserver.SessionIMAP4rev2), validity}, nil, nil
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

type session struct {
	imapserver.SessionIMAP4rev2
	validity uint32
}

func (s session) Select(name string, o *imap.SelectOptions) (*imap.SelectData, error) {
	d, err := s.SessionIMAP4rev2.Select(name, o)
	if d != nil {
		d.UIDValidity = s.validity
	}
	return d, err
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

// append puts a message in a folder directly, so it works while the server is "down".
func (m *mailServer) append(folder string, msg []byte) {
	_, err := m.user.Append(folder, bytes.NewReader(msg), &imap.AppendOptions{})
	must(err)
}
