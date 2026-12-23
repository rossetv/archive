//go:build dev

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/textproto"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/auth"
)

type control struct {
	a      *app.App
	mail   *mailServer
	r      renderer
	public string
	totp   map[string]string // authenticator secret by first name
	mu     sync.Mutex
	seq    int
}

var linkPath = map[string]string{auth.LinkSetup: "setup/", auth.LinkInvite: "invite/", auth.LinkRecovery: "recover/", auth.LinkPasskey: "setup/link/"}

// link makes a one-time link with the app's own functions, then spends or expires it.
func (c *control) link(ctx context.Context, kind, state, user, email string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state == "" {
		state = "fresh"
	}
	if user == "" {
		user = "sam"
	}
	if state != "fresh" && state != "spent" && state != "expired" {
		return "", errors.New("state must be fresh, spent or expired")
	}
	var tok string
	var err error
	switch kind {
	case auth.LinkSetup:
		var created bool
		tok, created, err = c.a.Auth.EnsureSetupLink(ctx)
		if err == nil && !created { // users exist: the page must say setup is done
			tok, err = c.a.Auth.IssueLink(ctx, kind, nil, nil, 24*time.Hour)
		}
	case auth.LinkRecovery:
		tok, err = c.a.Auth.IssueRecovery(ctx)
	case auth.LinkPasskey:
		var u auth.User
		if u, err = c.a.Auth.GetUserByEmail(ctx, user+"@example.com"); err == nil {
			tok, err = c.a.Auth.IssueLink(ctx, kind, &u.ID, nil, 24*time.Hour)
		}
	case auth.LinkInvite:
		if email == "" {
			c.seq++
			email = fmt.Sprintf("invitee%d-%d@example.com", c.seq, time.Now().Unix()%100000)
		}
		var groups []int64
		var g int64
		if c.a.DB.R.QueryRowContext(ctx, `SELECT id FROM groups WHERE name = 'Members'`).Scan(&g) == nil {
			groups = []int64{g}
		}
		tok, err = c.a.Auth.IssueInvite(ctx, email, groups, 7*24*time.Hour)
	default:
		return "", errors.New("kind must be setup, invite, recovery or passkey")
	}
	if err != nil {
		return "", err
	}
	switch state {
	case "spent":
		_, err = c.a.Auth.ConsumeLink(ctx, kind, tok)
	case "expired":
		_, err = c.a.DB.W.ExecContext(ctx, `UPDATE links SET expires_at = ? WHERE id = (SELECT MAX(id) FROM links WHERE kind = ?)`, time.Now().Unix()-60, kind)
	}
	return c.public + "/#/" + linkPath[kind] + tok, err
}

// links makes every kind of one-time link in every state.
func (c *control) links(ctx context.Context, ids map[string]int64) map[string]string {
	who := "sam"
	if ids[who] == 0 { // a folder set up by hand has only alex
		who = "alex"
	}
	links := map[string]string{}
	for _, kind := range []string{auth.LinkInvite, auth.LinkRecovery, auth.LinkPasskey} {
		for _, state := range []string{"fresh", "spent", "expired"} {
			u, err := c.link(ctx, kind, state, who, "")
			must(err)
			links[kind+"_"+state] = u
		}
	}
	return links
}

type mailRequest struct {
	From, To, Subject, Attachment string
	Authenticated                 *bool
}

// message builds one mail with a fresh made-up paper attached.
func (c *control) message(ctx context.Context, q mailRequest) ([]byte, int, error) {
	c.mu.Lock()
	c.seq++
	n := 9200 + int(time.Now().Unix()%700) + c.seq
	c.mu.Unlock()
	def := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	def(&q.From, "alex@example.net")
	def(&q.To, mailTo)
	def(&q.Subject, "Your document")
	def(&q.Attachment, "text-pdf")
	p := makePaper(n, 1)
	stamp := "Sent " + time.Now().Format("15:04:05.000000")
	p.Pages[0] = append(p.Pages[0], "", stamp)
	var data []byte
	ctype, name := "application/pdf", fmt.Sprintf("mail-%d.pdf", n)
	switch q.Attachment {
	case "text-pdf":
		data = pagesPDF(p.Pages, nil, "")
	case "scan":
		data = c.r.scanPDF(ctx, p)
	case "photo":
		data, ctype, name = toJPEG(c.r.scanImage(ctx, p, 1, true)), "image/jpeg", fmt.Sprintf("photo-%d.jpg", n)
	case "big":
		data = append([]byte("%PDF-1.4\n"), make([]byte, 101<<20)...)
	default:
		return nil, 0, errors.New("attachment must be text-pdf, scan, photo or big")
	}
	verdict := "pass"
	if q.Authenticated != nil && !*q.Authenticated {
		verdict = "fail"
	}
	domain := q.From
	if a, err := mail.ParseAddress(q.From); err == nil {
		domain = a.Address
	}
	domain = domain[strings.LastIndex(domain, "@")+1:]
	clean := textproto.TrimString
	enc := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	fmt.Fprintf(&b, "Authentication-Results: mx.example.com; dmarc=%s header.from=%s\r\nFrom: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <standin-%d-%d@example.net>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=XX\r\n\r\n--XX\r\nContent-Type: %s\r\nContent-Disposition: attachment; filename=\"%s\"\r\nContent-Transfer-Encoding: base64\r\n\r\n",
		verdict, domain, clean(q.From), clean(q.To), clean(q.Subject), n, time.Now().UnixNano(), ctype, name)
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n--XX--\r\n")
	return []byte(b.String()), n, nil
}

// serve starts the control endpoint and returns its address.
func (c *control) serve(port int) string {
	mux := http.NewServeMux()
	handle := func(pattern string, fn func(r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			out, err := fn(r)
			if err != nil {
				w.WriteHeader(400)
				out = map[string]string{"error": err.Error()}
			}
			_ = json.NewEncoder(w).Encode(out)
		})
	}
	ok := map[string]bool{"ok": true}
	decode := func(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }
	handle("POST /ai", func(r *http.Request) (any, error) {
		var q struct {
			Mode    string `json:"mode"`
			DelayMs int    `json:"delayMs"`
		}
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		if q.Mode == "slow" && q.DelayMs == 0 {
			q.DelayMs = 20000
		}
		switch q.Mode {
		case "ok", "slow", "doubt", "error500", "error400", "badkey", "hang":
		default:
			return nil, errors.New("mode must be ok, slow, doubt, error500, error400, badkey or hang")
		}
		fake.set(q.Mode, time.Duration(q.DelayMs)*time.Millisecond)
		return ok, nil
	})
	handle("POST /retry", func(r *http.Request) (any, error) {
		res, err := c.a.DB.W.ExecContext(r.Context(), `UPDATE jobs SET run_after = 0 WHERE state = 'queued'`)
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		c.a.Queue.Wake()
		return map[string]int64{"woken": n}, nil
	})
	// /age makes a person's sessions two hours old, for what only a young one may do.
	handle("POST /age", func(r *http.Request) (any, error) {
		var q struct {
			User string `json:"user"`
		}
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		_, err := c.a.DB.W.ExecContext(r.Context(), `UPDATE sessions SET created_at = created_at - 7200, fresh_until = NULL
			WHERE user_id = (SELECT id FROM users WHERE email = ?)`, q.User+"@example.com")
		return ok, err
	})
	handle("POST /mail", func(r *http.Request) (any, error) {
		var q mailRequest
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		msg, n, err := c.message(r.Context(), q)
		if err != nil {
			return nil, err
		}
		c.mail.append(msg)
		c.a.Mail.Trigger()
		return map[string]string{"reference": fmt.Sprintf("REF-%04d", n)}, nil
	})
	handle("POST /mailserver", func(r *http.Request) (any, error) {
		var q struct{ Mode string }
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		if q.Mode != "ok" && q.Mode != "down" && q.Mode != "badpassword" {
			return nil, errors.New("mode must be ok, down or badpassword")
		}
		c.mail.set(q.Mode)
		c.a.Mail.Trigger()
		return ok, nil
	})
	handle("POST /totp", func(r *http.Request) (any, error) {
		var q struct{ User string }
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		secret, found := c.totp[q.User]
		if !found {
			return nil, errors.New("user must be alex, sam or robin")
		}
		// A code is good once per 30 s; forget the last one so a test can sign in again at once.
		if _, err := c.a.DB.W.ExecContext(r.Context(), `UPDATE users SET totp_last_step = 0 WHERE email = ?`, q.User+"@example.com"); err != nil {
			return nil, err
		}
		code, err := totp.GenerateCode(secret, time.Now())
		return map[string]string{"code": code}, err
	})
	handle("POST /link", func(r *http.Request) (any, error) {
		var q struct{ Kind, State, User, Email string }
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		u, err := c.link(r.Context(), q.Kind, q.State, q.User, q.Email)
		return map[string]string{"url": u}, err
	})
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	must(err)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String()
}
