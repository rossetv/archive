//go:build dev

package main

// The made-up household: users, collections, documents and mail.

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/auth"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/collections"
	"github.com/rossetv/archive/internal/devtools/seed"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/ingest"
	"github.com/rossetv/archive/internal/rulecheck"
	"github.com/rossetv/archive/internal/settings"
)

// The 12-page document is also the one the duplicate sample repeats.
const tenancy = 9037

var names = []string{"alex", "sam", "robin"}

// The values -rules takes.
var ruleSets = []string{"change", "merge", "ask", "same", "three", "cantwork"}

// credentials are made up on the first start and kept, so that a restart with
// the same data folder, or one on a copy of it, gives a test the same.
type credentials struct {
	Password, Mail, AIKey string
	TOTP                  map[string]string
	// Made is when the times of the sessions and links were last right; zero until
	// a start has made all that follows.
	Made     int64
	Sessions map[string]string // by first name
	Links    map[string]string // by kind and state, without the public address
	Arrived  [][]byte          // the messages it put in the mailbox
	AI       string            // the -ai mode that has left its document behind
	Health   []health.Status
}

func loadCredentials(dir string) *credentials {
	c := &credentials{Sessions: map[string]string{}, Links: map[string]string{}}
	if b, err := os.ReadFile(credentialsPath(dir)); err == nil {
		must(json.Unmarshal(b, c))
		return c
	}
	// The fake AI refuses a key containing "bad", which random letters can spell.
	c.Password, c.Mail, c.TOTP = "pw-"+rand.Text(), rand.Text(), map[string]string{}
	c.AIKey = "test-" + strings.ReplaceAll(rand.Text(), "B", "7")
	for _, who := range names {
		c.TOTP[who] = rand.Text()
	}
	c.save(dir)
	return c
}

func credentialsPath(dir string) string { return filepath.Join(dir, "standin-credentials.json") }

func (c *credentials) save(dir string) {
	b, err := json.Marshal(c)
	must(err)
	writeWhole(credentialsPath(dir), b)
}

// writeWhole renames the file into place, so that it is whole as soon as it exists.
func writeWhole(path string, b []byte) {
	must(os.WriteFile(path+".tmp", b, 0o600))
	must(os.Rename(path+".tmp", path))
}

type library struct {
	a      *app.App
	creds  *credentials
	public string
	render renderer
	cols   []int64
	guess  bool
}

// unsureAs sets, with no line in Activity, what the AI does where it is unsure:
// which papers of a household wait depends on it. -guess leaves it alone.
func (l *library) unsureAs(ctx context.Context, query string, args ...any) {
	if l.guess {
		return
	}
	_, err := l.a.DB.W.ExecContext(ctx, query, args...)
	must(err)
}

func (l *library) leaveUnsure(ctx context.Context, key string) {
	l.unsureAs(ctx, `UPDATE attributes SET unsure = 'leave' WHERE key = ?`, key)
}

func (l *library) userIDs(ctx context.Context) map[string]int64 {
	ids := map[string]int64{}
	for _, who := range names {
		var id int64
		if err := l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM users WHERE email = ?`, who+"@example.com").Scan(&id); err == nil {
			ids[who] = id
		}
	}
	return ids
}

// seed runs the dev seed, then adds what a browser test needs on top: a third
// user, more collections, and a password and authenticator for everyone.
func (l *library) seed(ctx context.Context, cfg app.Config) {
	_, err := seed.Run(ctx, l.a, cfg)
	must(err)
	for _, name := range []string{"Household", "Car", "Medical", "Sam's school", "A collection with a remarkably long name to test wrapping"} {
		_, err := l.a.DB.W.ExecContext(ctx, `INSERT OR IGNORE INTO collections (name) VALUES (?)`, name)
		must(err)
		var id int64
		must(l.a.DB.R.QueryRowContext(ctx, `SELECT id FROM collections WHERE name = ?`, name).Scan(&id))
		l.cols = append(l.cols, id)
	}
	viewers, err := l.a.Auth.CreateGroup(ctx, auth.Group{Name: "Viewers", Perms: authz.View, Collections: l.cols[1:2]})
	must(err)
	robin, err := l.a.Auth.CreateUser(ctx, "robin@example.com", "Robin Featherstonehaugh-Villanueva")
	must(err)
	must(l.a.Auth.SetUserGroups(ctx, robin, []int64{viewers}))
	for who, id := range l.userIDs(ctx) {
		must(l.a.Auth.SetPassword(ctx, id, l.creds.Password))
		code, err := totp.GenerateCode(l.creds.TOTP[who], time.Now())
		must(err)
		must(l.a.Auth.ConfirmTOTP(ctx, id, l.creds.TOTP[who], code, 0, ""))
		// Otherwise the first sign-in within 30 seconds is refused as a replay.
		_, err = l.a.DB.W.ExecContext(ctx, `UPDATE users SET totp_last_step = 0 WHERE id = ?`, id)
		must(err)
	}
}

// adder uploads a file as alex.
func (l *library) adder(ctx context.Context, alex int64) func(data []byte, name string, col int64) int64 {
	p, err := l.a.Auth.PrincipalFor(ctx, alex)
	must(err)
	return func(data []byte, name string, col int64) int64 {
		res, err := l.a.Ingest.Ingest(ctx, p, ingest.Input{Reader: bytes.NewReader(data), Filename: name, Source: "upload", CollectionID: col})
		must(err)
		return res.DocumentID
	}
}

// fill sends documents through the app's own pipeline; a.Run must be running.
func (l *library) fill(ctx context.Context, docs int, alex int64) {
	add := l.adder(ctx, alex)
	var ids []int64
	for n := 100; n < 100+docs; n++ {
		ids = append(ids, add(pagesPDF(makePaper(n, 1+n%9/8*3).Pages, nil, ""), fmt.Sprintf("scan%04d.pdf", n), l.cols[n%len(l.cols)]))
	}
	if len(ids) >= 8 {
		l.wait(ctx, 10*time.Minute)
		code, b := l.call(ctx, alex, "POST", "/api/bulk", map[string]any{"ids": ids[len(ids)-8:], "op": "trash"})
		log.Printf("trash: %d %.200s", code, b)
	}
	// Added last so they top the library: several pages, a scan, photographs.
	add(pagesPDF(makePaper(tenancy, 12).Pages, nil, ""), "tenancy-and-cover-12-pages.pdf", l.cols[0])
	add(l.render.scanPDF(ctx, makePaper(9014, 3)), "scanned-letter.pdf", l.cols[0])
	add(toJPEG(l.render.scanImage(ctx, makePaper(9032, 1), 1, true)), "passport-photo.jpg", l.cols[0])
	add(toJPEG(l.render.scanImage(ctx, makePaper(9017, 1), 1, true)), "boiler-record-photo.jpg", l.cols[0])
	l.wait(ctx, 2*time.Minute)
}

func (l *library) wait(ctx context.Context, limit time.Duration) {
	for deadline := time.Now().Add(limit); ; time.Sleep(200 * time.Millisecond) {
		var left int
		must(l.a.DB.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents WHERE status = 'processing'`).Scan(&left))
		if left == 0 || time.Now().After(deadline) {
			log.Printf("still processing: %d", left)
			return
		}
	}
}

// call makes a request as the user, through the app's own handler.
func (l *library) call(ctx context.Context, user int64, method, path string, body any) (int, []byte) {
	j, err := json.Marshal(body)
	must(err)
	req := httptest.NewRequestWithContext(ctx, method, l.public+path, bytes.NewReader(j))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Archive", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", l.public)
	tok, err := l.a.Auth.CreateSession(ctx, user, auth.KindNormal, "127.0.0.1", "standin", true)
	must(err)
	req.AddCookie(&http.Cookie{Name: "__Host-archive", Value: tok})
	rec := httptest.NewRecorder()
	l.a.Handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// resume takes up what an earlier start left, before a.Run polls the mailbox.
func (l *library) resume(ctx context.Context, ms *mailServer) {
	// The other saved addresses are safe without this: AI goes to the fake, Access
	// only through the proxy.
	m, err := l.a.Settings.SavedMail(ctx)
	must(err)
	switch {
	// A copy of a real install's folder must not have its mailbox read.
	case !onThisMachine(m.Host):
		log.Printf("outgoing REFUSED the saved mail server %q: taken out of the settings", m.Host)
		m.Host = ""
		must(l.a.Settings.Put(ctx, settings.KeyMail, m))
	// The port may be another stand-in's by now, whose mail this one would read.
	case m.Host != "":
		_, err := l.a.DB.W.ExecContext(ctx, `UPDATE mail_seen SET mailbox = replace(mailbox, ?, ?)`,
			fmt.Sprintf("%s\n%d\n", m.Host, m.Port), fmt.Sprintf("%s\n%d\n", m.Host, ms.port))
		must(err)
		m.Port = ms.port
		must(l.a.Settings.Put(ctx, settings.KeyMail, m))
	}
	if l.creds.Made == 0 {
		return
	}
	// Where the first start's own check moved them to; in the inbox they would be new mail.
	if len(l.creds.Arrived) > 0 {
		_ = ms.user.Create(processedFolder, nil)
	}
	for _, msg := range l.creds.Arrived {
		ms.append(processedFolder, msg)
	}
	for _, h := range l.creds.Health {
		if h.OK {
			l.a.Health.Set(h.Part, true, "")
		} else {
			l.a.Health.SetFailed(h.Part, h.Fault, h.Message, h.Detail)
		}
	}
	// As young as they were then: a session is fresh for minutes only.
	now := time.Now().Unix()
	age := now - l.creds.Made
	must(l.a.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET created_at = created_at + ?1, last_seen = last_seen + ?1,
			expires_at = expires_at + ?1, fresh_until = fresh_until + ?1`, age); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE links SET expires_at = expires_at + ?`, age)
		return err
	}))
	// At once: a start that dies later on must not leave them to be moved again.
	l.creds.Made = now
	l.creds.save(l.render.dir)
}

// session is the one kept for the person, or a new one if that has ended.
func (l *library) session(ctx context.Context, who string, id int64) string {
	tok := l.creds.Sessions[who]
	if s, err := l.a.Auth.LookupSession(ctx, tok); err == nil && s.UserID == id {
		return tok
	}
	tok, err := l.a.Auth.CreateSession(ctx, id, auth.KindNormal, "127.0.0.1", "standin", true)
	must(err)
	l.creds.Sessions[who] = tok
	return tok
}

// pointMail sets the mail settings to the fake mailbox and, on the first start,
// puts some mail from strangers in it.
func (l *library) pointMail(ctx context.Context, ms *mailServer, ctl *control, alex int64, fresh bool) {
	must(l.a.Settings.Put(ctx, settings.KeyMail, settings.Mail{Host: "127.0.0.1", Port: ms.port, Security: "none"}))
	code, b := l.call(ctx, alex, "PUT", "/api/settings/mail", map[string]any{"server": "127.0.0.1", "port": ms.port, "login": mailLogin, "password": l.creds.Mail,
		"accept_for": mailTo, "read_folder": inbox, "processed_folder": processedFolder, "require_authenticated_sender": true,
		"trusted_authserv_id": "mx.example.com", "senders": []map[string]any{{"address": "alex@example.net", "user_id": alex}}})
	log.Printf("mail settings: %d %.200s", code, b)
	if !fresh {
		return
	}
	for i, s := range []string{"Cheap pills", "Your invoice is attached and overdue please respond immediately to avoid further action", "Re: holiday photos"} {
		msg, _, err := ctl.message(ctx, mailRequest{From: fmt.Sprintf("Stranger %d <stranger%d@example.net>", i, i), Subject: s})
		must(err)
		ms.append(inbox, msg)
		l.creds.Arrived = append(l.creds.Arrived, msg)
	}
	if err := l.a.Mail.Poll(ctx); err != nil {
		log.Print("first mail poll: ", err)
	}
}

// counts is the number of documents in each state.
func (l *library) counts(ctx context.Context) map[string]int {
	rows, err := l.a.DB.R.QueryContext(ctx, `SELECT status || CASE WHEN trashed_at IS NULL THEN '' ELSE '/trashed' END, COUNT(*) FROM documents GROUP BY 1`)
	must(err)
	defer func() { _ = rows.Close() }()
	counts := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		must(rows.Scan(&s, &n))
		counts[s] = n
	}
	must(rows.Err())
	return counts
}

// rules saves the numbered rules of a set, two collection rules and an
// attribute, and has each rule of the household's own checked.
func (l *library) rules(ctx context.Context, set string, alex int64, opts []ai.Option) {
	second, last := "Name the car's papers after the car.", "Write the names of places in English."
	switch set {
	case "same":
		second = "Keep titles short and in plain words, so that they are easy to search for."
	case "three":
		last = "Leave the currency out of notes."
	case "cantwork":
		last = "Leave due dates out of everything."
	}
	first := []string{"When one letter covers several people, name the first one it lists.", second,
		"Spell out the currency in a note, such as 40 euros, and never use the sign there."}
	texts := slices.Concat(first, classify.Defaults(), []string{"Remind me a week before a bill is due.", last})
	var rules []api.FilingRule
	for _, text := range texts {
		rules = append(rules, api.FilingRule{Text: text})
	}
	var held api.RulesResponse
	l.ask(ctx, alex, "GET", "/api/rules", nil, &held)
	l.ask(ctx, alex, "PUT", "/api/rules", api.RulesRequest{Rules: rules, Version: held.Version}, &held)

	const again = "Things I should read again next year."
	var cols api.CollectionRulesResponse
	l.ask(ctx, alex, "GET", "/api/collection-rules", nil, &cols)
	l.ask(ctx, alex, "PUT", "/api/collection-rules", api.CollectionRulesRequest{Version: cols.Version, Rules: []api.CollectionRuleInput{
		{Kind: collections.Sender, Value: "*@school.example", CollectionID: l.cols[schoolSlot]},
		{Kind: collections.AI, Value: again, CollectionID: l.cols[0]},
	}}, &cols)

	checker := ai.New(ai.OpenAI, l.creds.AIKey, opts...)
	check := func(list rulecheck.List, texts []string, i int) {
		_, err := rulecheck.Check(ctx, l.a.DB, checker, "gpt-5-mini", list, texts, i)
		must(err)
	}
	for i, text := range texts {
		if !slices.Contains(classify.Defaults(), text) {
			check(rulecheck.Filing, texts, i)
		}
	}
	check(rulecheck.Collection, []string{again}, 0)

	p, err := l.a.Auth.PrincipalFor(ctx, alex)
	must(err)
	team, err := (&attrchange.Service{DB: l.a.DB}).Add(ctx, p, attrchange.New{Name: "Team", Kind: attributes.One,
		Rule: "The team the document is about, and its place in the league."})
	must(err)
	_, err = rulecheck.CheckAttribute(ctx, l.a.DB, checker, "gpt-5-mini", rulecheck.Draft{Name: team.Name, Kind: team.Kind, Rule: team.Rule})
	must(err)
}

// ask makes a request that must succeed, and reads its answer into out.
func (l *library) ask(ctx context.Context, user int64, method, path string, body, out any) {
	code, b := l.call(ctx, user, method, path, body)
	if code != http.StatusOK {
		must(fmt.Errorf("%s %s: %d %.200s", method, path, code, b))
	}
	must(json.Unmarshal(b, out))
}
