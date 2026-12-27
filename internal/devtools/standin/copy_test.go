//go:build dev

package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
)

// handout is what standin.json says that a test may use.
type handout struct {
	URL       string
	Samples   string
	SetupLink string `json:"setup_link"`
	Links     map[string]string
	Alex      struct {
		AccessJWT string `json:"access_jwt"`
	}
	Mail struct {
		Server, Login, Password string
		Port                    int
	}
}

func (s *running) handout() (h handout) {
	s.t.Helper()
	s.read("standin.json", &h)
	return h
}

func (s *running) read(name string, out any) {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.data, name))
	if err == nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

// ask makes a request as alex, signed in both ways, and returns whatever is answered.
func (s *running) ask(method, path string) (int, string) {
	s.t.Helper()
	h := s.handout()
	req, err := http.NewRequestWithContext(s.ctx, method, h.URL+path, strings.NewReader("{}"))
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Cookie", "__Host-archive="+s.info.Alex.Session)
	req.Header.Set("Cf-Access-Jwt-Assertion", h.Alex.AccessJWT)
	req.Header.Set("X-Archive", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

// mails is how many messages each folder of the fake mailbox holds.
func (s *running) mails() string {
	s.t.Helper()
	m := s.handout().Mail
	c, err := imapclient.DialInsecure(fmt.Sprintf("%s:%d", m.Server, m.Port), nil)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Login(m.Login, m.Password).Wait(); err != nil {
		s.t.Fatal(err)
	}
	folders, err := c.List("", "*", nil).Collect()
	if err != nil {
		s.t.Fatal(err)
	}
	var out []string
	for _, f := range folders {
		d, err := c.Select(f.Mailbox, nil).Wait()
		if err != nil {
			s.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s=%d", f.Mailbox, d.NumMessages))
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func open(t *testing.T, data string) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", "file:"+filepath.Join(data, "archive.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func strs(t *testing.T, d *sql.DB, query string) (out []string) {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(query, err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		row, to := make([]any, len(cols)), make([]any, len(cols))
		for i := range row {
			to[i] = &row[i]
		}
		if err := rows.Scan(to...); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for i, v := range row {
			if n, ok := v.(int64); ok && n > 1_700_000_000 && n < 2_100_000_000 {
				v = "TIME"
			}
			if raw, ok := v.([]byte); ok {
				v = fmt.Sprintf("%x", raw)
			}
			fmt.Fprintf(&b, "%s=%v|", cols[i], v)
		}
		out = append(out, b.String())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

var stamp = regexp.MustCompile(`20\d\d-\d\d-\d\dT\d\d:\d\d:\d\d[.\d]*Z?`)

// The checks are counted since the program started, for a page to see that another
// one is over, and the version is worked out from the port as well.
var own = regexp.MustCompile(`,"(checks_begun|checks_done|read)":\d+|"version":"\w+"`)

// look is all a test can find in a stand-in, with its times and ports made alike.
func (s *running) look() map[string][]string {
	s.t.Helper()
	d := open(s.t, s.data)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if len(strs(s.t, d, `SELECT id FROM jobs WHERE state IN ('queued', 'running')`)) == 0 {
			break
		}
		if time.Now().After(deadline) {
			s.t.Fatal("jobs are still running")
		}
	}
	h := s.handout()
	public, err := url.Parse(h.URL)
	if err != nil {
		s.t.Fatal(err)
	}
	alike := strings.NewReplacer("localhost:"+public.Port(), "OWN", fmt.Sprintf("\n%d\n", h.Mail.Port), "\nOWN\n", fmt.Sprintf(`"port":%d`, h.Mail.Port), `"port":OWN`)

	seen := map[string][]string{"the mailbox": {s.mails()}}
	for _, path := range []string{"/api/health", "/api/settings/ai", "/api/settings/mail", "/api/invites"} {
		code, body := s.ask("GET", path)
		seen[path] = []string{fmt.Sprint(code, " ", body)}
	}
	var info map[string]any
	s.read("standin.json", &info)
	for k, v := range info {
		if in, ok := v.(map[string]any); ok {
			v = slices.Sorted(maps.Keys(in))
		} else {
			v = ""
		}
		seen["standin.json"] = append(seen["standin.json"], fmt.Sprint(k, v))
	}
	slices.Sort(seen["standin.json"])
	files, err := os.ReadDir(h.Samples)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, f := range files {
		i, err := f.Info()
		if err != nil {
			s.t.Fatal(err)
		}
		seen["samples"] = append(seen["samples"], fmt.Sprint(f.Name(), " ", i.Size()))
	}
	for _, name := range strs(s.t, d, `SELECT name FROM sqlite_master WHERE type = 'table' AND sql NOT LIKE 'CREATE VIRTUAL%'`) {
		table := strings.TrimSuffix(strings.TrimPrefix(name, "name="), "|")
		query := `SELECT * FROM "` + table + `"`
		if table == "security_log" {
			query += ` WHERE kind <> 'signin'` // by the requests above
		}
		seen[table] = strs(s.t, d, query)
	}
	for _, rows := range seen {
		for i, r := range rows {
			rows[i] = own.ReplaceAllString(stamp.ReplaceAllString(alike.Replace(r), "TIME"), "")
		}
	}
	return seen
}

func same(t *testing.T, got, want map[string][]string) {
	t.Helper()
	short := func(rows, but []string) (out []string) {
		for _, r := range rows {
			if !slices.Contains(but, r) && len(out) < 3 {
				out = append(out, fmt.Sprintf("%.400s", r))
			}
		}
		return out
	}
	for name := range want {
		if !slices.Equal(got[name], want[name]) {
			t.Errorf("%s: %d rows on the copy, %d after the first start\nonly on the copy: %q\nonly after the first start: %q",
				name, len(got[name]), len(want[name]), short(got[name], want[name]), short(want[name], got[name]))
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d things on the copy, %d after the first start", len(got), len(want))
	}
}

func copied(t *testing.T, data string) string {
	t.Helper()
	to := t.TempDir()
	if err := os.CopyFS(to, os.DirFS(data)); err != nil {
		t.Fatal(err)
	}
	return to
}

func TestAStartOnACopyIsLikeTheFirstStart(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"default":    {"-docs", "1"},
		"empty":      {"-empty"},
		"access":     {"-mode", "access"},
		"attributes": {"-attributes", settingsSet},
		"rules":      {"-rules", "change"},
		"failing":    {"-ai", "error400"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first := start(t, t.TempDir(), args...)
			want := first.look()
			first.stop()
			data := copied(t, first.data)
			s := start(t, data, args...)
			defer s.stop()
			got := s.look()
			if name == "failing" { // at any start the app queues another try at the document that failed
				delete(got, "jobs")
				delete(want, "jobs")
			}
			same(t, got, want)

			h := s.handout()
			valid := func(link, path string) bool {
				_, body := s.ask("GET", path+link[strings.LastIndex(link, "/")+1:])
				return strings.Contains(body, `"valid":true`)
			}
			if name == "empty" {
				if !strings.HasPrefix(h.SetupLink, h.URL+"/#/setup/") || !valid(h.SetupLink, "/api/setup/") {
					t.Errorf("the setup link %q does not work", h.SetupLink)
				}
				return
			}
			if code, body := s.ask("GET", "/api/documents"); code != 200 {
				t.Errorf("alex's sign-in: %d %.200s", code, body)
			}
			if got := s.mails(); name != "failing" && got != "INBOX=0 Processed=3" {
				t.Errorf("the mailbox: %s", got)
			}
			if name == "access" { // these links are for signing in without it
				return
			}
			for _, state := range []string{"fresh", "spent", "expired"} {
				if l := h.Links["invite_"+state]; !strings.HasPrefix(l, h.URL+"/#/invite/") || valid(l, "/api/invites/") != (state == "fresh") {
					t.Errorf("the %s invite %q", state, l)
				}
				for kind, path := range map[string]string{"recovery": "/api/recovery/", "passkey": "/api/passkey-link/"} {
					l := h.Links[kind+"_"+state]
					for i := range 2 {
						code, body := s.ask("POST", path+l[strings.LastIndex(l, "/")+1:])
						if works := state == "fresh" && i == 0; (code == 200) != works {
							t.Errorf("the %s %s link, use %d: %d %.200s", state, kind, i+1, code, body)
						}
					}
				}
			}
		})
	}
}

func TestTwoCopiesDoNotSeeEachOthersChanges(t *testing.T) {
	t.Parallel()
	first := start(t, t.TempDir())
	first.stop()
	// The mailbox whose address both copies hold is somebody else's by now.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
			t.Error("a copy read another's mailbox")
		}
	}()
	d := open(t, first.data)
	if _, err := d.ExecContext(t.Context(), `UPDATE settings SET value = json_set(value, '$.port', ?) WHERE key = 'mail'`, ln.Addr().(*net.TCPAddr).Port); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	a, b := start(t, copied(t, first.data)), start(t, copied(t, first.data))
	defer a.stop()
	defer b.stop()
	before, total := b.look(), a.documents().Total
	a.send("POST", a.info.Control+"/mail", `{}`, nil)
	for deadline := time.Now().Add(20 * time.Second); a.documents().Total != total+1; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the mail did not arrive")
		}
	}
	a.send("POST", a.info.Control+"/link", `{"kind":"invite"}`, nil)
	if code, body := b.ask("POST", "/api/settings/mail/poll"); code != http.StatusNoContent {
		t.Fatalf("checking the mail: %d %s", code, body)
	}
	same(t, b.look(), before)
}

// A copy may be used long after the folder was made, and a start on it may die.
func TestSessionsAndLinksAreAsYoungOnAnOldCopy(t *testing.T) {
	t.Parallel()
	first := start(t, t.TempDir())
	first.stop()
	data := copied(t, first.data)
	const age = 40 * 24 * 60 * 60
	d := open(t, data)
	for _, q := range []string{`UPDATE sessions SET created_at = created_at - ?1, last_seen = last_seen - ?1, expires_at = expires_at - ?1, fresh_until = fresh_until - ?1`,
		`UPDATE links SET expires_at = expires_at - ?1`} {
		if _, err := d.ExecContext(t.Context(), q, age); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(data, "standin-credentials.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var kept map[string]any
	if err := json.Unmarshal(b, &kept); err != nil {
		t.Fatal(err)
	}
	made, _ := kept["Made"].(float64)
	kept["Made"] = int64(made) - age
	if b, err = json.Marshal(kept); err == nil {
		err = os.WriteFile(path, b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	// This one dies late, on a port that is taken.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dies := exec.CommandContext(t.Context(), os.Args[0], "-data", data, "-port", "0", "-docs", "0", "-control", fmt.Sprint(ln.Addr().(*net.TCPAddr).Port))
	dies.Env = append(os.Environ(), "STANDIN_RUN=1")
	if out, err := dies.CombinedOutput(); err == nil || !strings.Contains(string(out), "address already in use") {
		t.Fatalf("a start on a taken port: %v %s", err, out)
	}
	s := start(t, data)
	defer s.stop()
	count := func(q string) int { return len(strs(t, open(t, data), q)) }
	if n := count(`SELECT id FROM sessions WHERE fresh_until > unixepoch() + 60`); n != count(`SELECT id FROM sessions`) {
		t.Errorf("%d sessions are fresh", n)
	}
	if n := count(`SELECT id FROM links WHERE expires_at > unixepoch() + 60`); n != 6 {
		t.Errorf("%d links have not expired", n)
	}
	if n := count(`SELECT id FROM links`); n != 9 {
		t.Errorf("%d links", n)
	}
}
