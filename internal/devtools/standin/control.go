//go:build dev

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/devtools/ruleai"
)

type control struct {
	a      *app.App
	mail   *mailServer
	r      renderer
	public string
	totp   map[string]string // authenticator secret by first name
	mu     sync.Mutex
	seq    int
	last   []attachment // of the latest message, to send again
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

// links hands out every kind of one-time link in every state: those kept, or
// new ones in place of any not kept or no longer fresh.
func (c *control) links(ctx context.Context, ids map[string]int64, kept map[string]string) map[string]string {
	who := "sam"
	if ids[who] == 0 { // a folder set up by hand has only alex
		who = "alex"
	}
	links := map[string]string{}
	for _, kind := range []string{auth.LinkInvite, auth.LinkRecovery, auth.LinkPasskey} {
		for _, state := range []string{"fresh", "spent", "expired"} {
			name := kind + "_" + state
			if kept[name] == "" || (state == "fresh" && !c.works(ctx, kind, kept[name])) {
				u, err := c.link(ctx, kind, state, who, "")
				must(err)
				kept[name] = strings.TrimPrefix(u, c.public)
			}
			links[name] = c.public + kept[name]
		}
	}
	return links
}

func (c *control) works(ctx context.Context, kind, link string) bool {
	_, err := c.a.Auth.PeekLink(ctx, kind, link[strings.LastIndex(link, "/")+1:])
	return err == nil
}

type mailRequest struct {
	From, To, Subject, Attachment string
	// Files are several attachments, each of a kind Attachment names.
	Files []string
	// Again attaches what the message before this one did.
	Again         bool
	Authenticated *bool
}

type attachment struct {
	kind, name string
	data       []byte
}

// attach makes one attachment out of a fresh made-up paper.
func (c *control) attach(ctx context.Context, kind string) (attachment, int, error) {
	c.mu.Lock()
	c.seq++
	n := 9200 + int(time.Now().Unix()%700) + c.seq
	c.mu.Unlock()
	p := makePaper(n, 1)
	stamp := "Sent " + time.Now().Format("15:04:05.000000")
	p.Pages[0] = append(p.Pages[0], "", stamp)
	a := attachment{kind: "application/pdf", name: fmt.Sprintf("mail-%d.pdf", n)}
	switch kind {
	case "", "text-pdf":
		a.data = pagesPDF(p.Pages, nil, "")
	case "scan":
		a.data = c.r.scanPDF(ctx, p)
	case "photo":
		a.data, a.kind, a.name = toJPEG(c.r.scanImage(ctx, p, 1, true)), "image/jpeg", fmt.Sprintf("photo-%d.jpg", n)
	case "big":
		a.data = append([]byte("%PDF-1.4\n"), make([]byte, 101<<20)...)
	case "locked", "locked-tide":
		password := heron
		if kind == "locked-tide" {
			password = tide
		}
		a.data, a.name = lockedPDF(p, password), fmt.Sprintf("locked-%d.pdf", n)
	case "word":
		a.data, a.name = wordFile(stamp), fmt.Sprintf("agreement-%d.docx", n)
		a.kind = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	default:
		return a, 0, errors.New("attachment must be text-pdf, scan, photo, big, locked, locked-tide or word")
	}
	return a, n, nil
}

// wordFile is enough of a .docx to be taken for one.
func wordFile(text string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create("word/document.xml")
	must(err)
	_, err = io.WriteString(w, text)
	must(err)
	must(z.Close())
	return b.Bytes()
}

// message builds one mail and says the number of its first paper.
func (c *control) message(ctx context.Context, q mailRequest) ([]byte, int, error) {
	def := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	def(&q.From, "alex@example.net")
	def(&q.To, mailTo)
	def(&q.Subject, "Your document")
	var files []attachment
	var n int
	if q.Again {
		c.mu.Lock()
		files = c.last
		c.seq++
		n = 9200 + int(time.Now().Unix()%700) + c.seq
		c.mu.Unlock()
		if files == nil {
			return nil, 0, errors.New("no message was sent before")
		}
	} else {
		kinds := q.Files
		if len(kinds) == 0 {
			kinds = []string{q.Attachment}
		}
		for i, kind := range kinds {
			a, number, err := c.attach(ctx, kind)
			if err != nil {
				return nil, 0, err
			}
			if i == 0 {
				n = number
			}
			files = append(files, a)
		}
		c.mu.Lock()
		c.last = files
		c.mu.Unlock()
	}
	verdict := "pass"
	if q.Authenticated != nil && !*q.Authenticated {
		verdict = "fail"
	}
	domain := address(q.From)
	domain = domain[strings.LastIndex(domain, "@")+1:]
	clean := textproto.TrimString
	var b strings.Builder
	fmt.Fprintf(&b, "Authentication-Results: mx.example.com; dmarc=%s header.from=%s\r\nFrom: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <standin-%d-%d@example.net>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=XX\r\n\r\n",
		verdict, domain, clean(q.From), clean(q.To), clean(q.Subject), n, time.Now().UnixNano())
	for _, f := range files {
		fmt.Fprintf(&b, "--XX\r\nContent-Type: %s\r\nContent-Disposition: attachment; filename=\"%s\"\r\nContent-Transfer-Encoding: base64\r\n\r\n", f.kind, f.name)
		enc := base64.StdEncoding.EncodeToString(f.data)
		for len(enc) > 76 {
			b.WriteString(enc[:76] + "\r\n")
			enc = enc[76:]
		}
		b.WriteString(enc + "\r\n")
	}
	b.WriteString("--XX--\r\n")
	return []byte(b.String()), n, nil
}

// address is the address alone of "Name <address>".
func address(s string) string {
	if a, err := mail.ParseAddress(s); err == nil {
		return a.Address
	}
	return s
}

// arrive puts a new message where the saved inbox is read from: the mailbox, or
// the bucket with what Amazon writes on top.
func (c *control) arrive(ctx context.Context, q mailRequest) (int, error) {
	cfg, err := c.a.Settings.Mail(ctx)
	if err != nil {
		return 0, err
	}
	if cfg.IsSES() && q.To == "" && len(cfg.AcceptAddresses) > 0 {
		q.To = cfg.AcceptAddresses[0]
	}
	if q.From == "" {
		q.From = "alex@example.net"
	}
	if q.To == "" {
		q.To = mailTo
	}
	msg, n, err := c.message(ctx, q)
	if err != nil {
		return 0, err
	}
	if cfg.IsSES() {
		v := fakes.Verdict{Result: fakes.Pass}
		if q.Authenticated != nil && !*q.Authenticated {
			v.Result = fakes.Fail
		}
		bucket.Put(fmt.Sprintf("%sstandin-%d-%d", cfg.SESFolder, n, time.Now().UnixNano()), fakes.AmazonMail(address(q.From), address(q.To), v, msg))
	} else {
		c.mail.append(inbox, msg)
	}
	c.a.Mail.Trigger()
	return n, nil
}

// serve starts the control endpoint and returns its address. It is the last
// thing done before the stand-in says it is ready, so it first waits for the
// vectors.
func (c *control) serve(port int) string {
	if c.a != nil {
		c.waitForVectors(context.Background())
	}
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
			Mode     string       `json:"mode"`
			DelayMs  int          `json:"delayMs"`
			Batch    string       `json:"batch"`
			NoAnswer *int         `json:"noanswer"`
			Offer    ruleai.Offer `json:"offer"`
			Embed    string       `json:"embed"`
		}
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		switch q.Offer {
		case "", ruleai.Change, ruleai.Merge, ruleai.Ask:
		default:
			return nil, errors.New("offer must be change, merge or ask")
		}
		switch q.Embed {
		case "", "ok", "down", "hang":
		default:
			return nil, errors.New("embed must be ok, down or hang")
		}
		if err := half.Set(q.Batch, q.NoAnswer); err != nil {
			return nil, err
		}
		// An offer, or a change to the half-price route or to the embeddings, alone
		// leaves the mode as it is.
		if q.Mode == "" && (q.Offer != "" || q.Batch != "" || q.NoAnswer != nil || q.Embed != "") {
			if q.Embed != "" {
				embeds.set(q.Embed)
			}
			if q.Offer != "" {
				fake.setOffer(q.Offer)
			}
			return ok, nil
		}
		if q.Mode == "slow" && q.DelayMs == 0 {
			q.DelayMs = 20000
		}
		switch q.Mode {
		case "ok", "slow", "doubt", "unreadable", "error500", "error400", "badkey", "hang":
		default:
			return nil, errors.New("mode must be ok, slow, doubt, unreadable, error500, error400, badkey or hang")
		}
		if q.Offer != "" {
			fake.setOffer(q.Offer)
		}
		if q.Embed != "" {
			embeds.set(q.Embed)
		}
		fake.set(q.Mode, time.Duration(q.DelayMs)*time.Millisecond)
		return ok, nil
	})
	handle("GET /embeds", func(*http.Request) (any, error) { return embeds.list(), nil })
	handle("POST /embeds", func(*http.Request) (any, error) { embeds.clear(); return ok, nil })
	handle("GET /batches", func(*http.Request) (any, error) { return half.Counts(), nil })
	handle("POST /retry", func(r *http.Request) (any, error) {
		res, err := c.a.DB.W.ExecContext(r.Context(), `UPDATE jobs SET run_after = 0 WHERE state = 'queued'`)
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		c.a.Queue.Wake()
		if err := c.a.Confirm.Retry(r.Context()); err != nil {
			return nil, err
		}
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
		n, err := c.arrive(r.Context(), q)
		if err != nil {
			return nil, err
		}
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
	handle("POST /amazon", func(r *http.Request) (any, error) {
		var q struct{ Mode fakes.S3Mode }
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		if err := bucket.SetMode(q.Mode); err != nil {
			return nil, err
		}
		c.a.Mail.Trigger()
		return ok, nil
	})
	handle("POST /smtp", func(r *http.Request) (any, error) {
		var q struct{ Mode fakes.SMTPMode }
		if err := decode(r, &q); err != nil {
			return nil, err
		}
		return ok, sender.SetMode(q.Mode)
	})
	handle("GET /sent", func(*http.Request) (any, error) {
		type email struct {
			From    string   `json:"from"`
			To      []string `json:"to"`
			Subject string   `json:"subject"`
			Text    string   `json:"text"`
			HTML    string   `json:"html"`
		}
		out := []email{}
		for _, m := range sender.Sent() {
			out = append(out, email{From: m.From, To: m.To, Subject: m.Subject, Text: m.Text, HTML: m.HTML})
		}
		return out, nil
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
