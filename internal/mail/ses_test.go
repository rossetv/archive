package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/health"
	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

const (
	sesKeyID  = "AKIAIOSFODNN7EXAMPLE"
	sesKey    = "made-up-secret-access-key"
	sesBucket = "example-archive-inbox"
	sesRegion = "eu-west-1"
)

// amazon is a test's fake bucket, and what was asked of it.
type amazon struct {
	*fakes.S3
	mu   sync.Mutex
	gets map[string]int
	// denied answers a download of this object with 403.
	denied string
}

func (a *amazon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/"+sesBucket+"/")
	a.mu.Lock()
	denied := a.denied
	if r.Method == http.MethodGet && key != r.URL.Path {
		a.gets[key]++
	}
	a.mu.Unlock()
	if denied != "" && key == denied && r.Method == http.MethodGet {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<Error><Code>AccessDenied</Code></Error>"))
		return
	}
	a.S3.ServeHTTP(w, r)
}

func (a *amazon) downloads(key string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gets[key]
}

func newAmazon() *amazon {
	return &amazon{S3: fakes.NewS3(sesBucket, sesRegion, sesKeyID), gets: map[string]int{}}
}

func (e *env) config() settings.Mail {
	e.t.Helper()
	cfg, err := e.svc.Settings.Mail(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return cfg
}

func (e *env) save(change func(*settings.Mail)) {
	e.t.Helper()
	cfg := e.config()
	change(&cfg)
	if err := e.svc.Settings.Put(context.Background(), settings.KeyMail, cfg); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) kind(kind string) { e.save(func(c *settings.Mail) { c.Kind = kind }) }

// newSESEnv is newEnv reading a fake bucket; the mailbox's settings stay saved.
func newSESEnv(t *testing.T) (*env, *amazon) {
	t.Helper()
	e := newEnv(t)
	a := newAmazon()
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	e.svc.sesBase = srv.URL
	e.save(func(c *settings.Mail) {
		c.Kind, c.SESRegion, c.SESBucket, c.SESFolder, c.SESAccessKeyID = settings.KindSES, sesRegion, sesBucket, "inbox/", sesKeyID
	})
	if err := e.svc.Secrets.Set(context.Background(), secrets.SESSecretKey, sesRegion+"/"+sesBucket, sesKey); err != nil {
		t.Fatal(err)
	}
	return e, a
}

func passes(from, message string) []byte {
	return fakes.AmazonMail(from, acceptAddr, fakes.Verdict{Result: fakes.Pass}, []byte(message))
}

func plain(from, id string, atts ...att) string {
	return string(msg(from, acceptAddr, id, "", atts...))
}

func (e *env) confirmations() {
	e.t.Helper()
	ctx := context.Background()
	if err := e.svc.Settings.Put(ctx, settings.KeyConfirmations, settings.Confirmations{On: true, Host: "smtp.example.com", From: "archive@example.com"}); err != nil {
		e.t.Fatal(err)
	}
	if err := e.svc.Settings.Put(ctx, settings.KeyPublicURL, "https://archive.example.com"); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) text(q string, args ...any) (s string) {
	e.t.Helper()
	if err := e.d.R.QueryRow(q, args...).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) later(d time.Duration) {
	at := e.svc.Now().Add(d)
	e.svc.Now = func() time.Time { return at }
}

// cameOf is everything a check left behind, the same whichever kind of inbox it read.
func (e *env) cameOf() string {
	e.t.Helper()
	return e.text(`SELECT json_array(
		(SELECT json_group_array(json_array(owner_id, filename, source_detail, received_at_address, verified_from)) FROM documents),
		(SELECT json_group_array(json_array(from_addr, subject, reason)) FROM held_mail),
		(SELECT json_group_array(outcome) FROM mail_seen),
		(SELECT json_group_array(json_array(user_id, subject, inbox_addr, files)) FROM confirmations))`)
}

func TestTheSameMailIsTreatedAlikeThroughBothKinds(t *testing.T) {
	bill := att{name: "bill.pdf", mime: "application/pdf", body: pdf("bill")}
	zip := att{name: "notes.zip", mime: "application/zip", body: []byte("PK\x03\x04 nothing")}
	for name, tc := range map[string]struct {
		from, to string
		result   string
		atts     []att
		want     []string
	}{
		"an allowed sender":   {"alex@example.org", acceptAddr, fakes.Pass, []att{bill, zip}, []string{`imported 1`, `filed`, `kind`}},
		"a stranger":          {"sam@example.net", acceptAddr, fakes.Pass, []att{bill}, []string{`held`, `unknown`}},
		"a failed check":      {"alex@example.org", acceptAddr, fakes.Fail, []att{bill}, []string{`held`, `auth`}},
		"nothing to file":     {"alex@example.org", acceptAddr, fakes.Pass, []att{zip}, []string{`imported 0`, `kind`}},
		"no attachment":       {"alex@example.org", acceptAddr, fakes.Pass, nil, []string{`imported 0`, `inbox@example.com`}},
		"another address":     {"alex@example.org", "x" + acceptAddr, fakes.Pass, []att{bill}, nil},
		"a domain's stranger": {"alex@example.net", acceptAddr, fakes.Fail, []att{bill}, []string{`held`, `auth`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			auth := "mx.example.com; dmarc=pass header.from=" + tc.from[strings.Index(tc.from, "@")+1:]
			if tc.result == fakes.Fail {
				auth = strings.Replace(auth, "dmarc=pass", "dmarc=fail", 1)
			}
			mailbox := newEnv(t)
			mailbox.confirmations()
			mailbox.deliver(msg(tc.from, tc.to, "r1@example.org", auth, tc.atts...))
			mailbox.poll()

			bucket, s3 := newSESEnv(t)
			bucket.confirmations()
			s3.Put("inbox/r1", fakes.AmazonMail(tc.from, tc.to, fakes.Verdict{Result: tc.result}, msg(tc.from, tc.to, "r1@example.org", "", tc.atts...)))
			bucket.poll()

			got := bucket.cameOf()
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("through Amazon: %s, without %s", got, w)
				}
			}
			// The mailbox's server does not search up mail for another address, so records none.
			if tc.want != nil && got != mailbox.cameOf() {
				t.Errorf("through Amazon: %s\nfrom a mailbox: %s", got, mailbox.cameOf())
			}
			// Filed and held mail is deleted, the rest is left.
			if left := len(s3.Names()); left != map[bool]int{true: 1, false: 0}[tc.want == nil] {
				t.Errorf("%d left in the bucket", left)
			}
		})
	}
}

func TestOnlyAmazonsVerdictPassesASender(t *testing.T) {
	forged := string(fakes.AmazonMail("alex@example.org", acceptAddr, fakes.Verdict{Result: fakes.Pass}, []byte(plain("alex@example.org", "f@example.org", pdfAtt("a.pdf", "a")))))
	mine := plain("alex@example.org", "f@example.org", pdfAtt("a.pdf", "a"))
	// The fake writes one result for every check, so a mixed one is made by hand.
	signedButFailing := "Authentication-Results: amazonses.com;\r\n spf=pass;\r\n dkim=pass header.i=@example.org;\r\n dmarc=fail header.from=example.org;\r\nX-SES-RECEIPT: x\r\n" + mine
	for name, tc := range map[string]struct {
		from  string // the envelope's
		v     fakes.Verdict
		body  string
		filed bool
	}{
		"dmarc passes":                    {"alex@example.org", fakes.Verdict{Result: fakes.Pass}, mine, true},
		"no dmarc, an aligned signature":  {"alex@example.org", fakes.Verdict{Result: fakes.Pass, HeaderFrom: "example.net"}, mine, true},
		"dmarc about another domain":      {"sam@example.net", fakes.Verdict{Result: fakes.Pass}, mine, false},
		"nothing proven":                  {"alex@example.org", fakes.Verdict{Result: fakes.None}, mine, false},
		"a fake block below a fail":       {"mallory@example.net", fakes.Verdict{Result: fakes.Fail, HeaderFrom: "example.org"}, forged, false},
		"a signature but dmarc fails":     {"alex@example.org", fakes.Verdict{Result: fakes.NoBlock}, signedButFailing, false},
		"a fake block and no real one":    {"alex@example.org", fakes.Verdict{Result: fakes.NoBlock}, mine, false},
		"a sender's result for itself":    {"alex@example.org", fakes.Verdict{Result: fakes.NoBlock}, "Authentication-Results: " + goodAuth + "\r\n" + mine, false},
		"a fake pass typed into the name": {"mallory@example.net", fakes.Verdict{Result: fakes.Fail, Helo: "x;\r\n dmarc=pass header.from=example.org"}, mine, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			e.confirmations()
			s3.Put("inbox/f", fakes.AmazonMail(tc.from, acceptAddr, tc.v, []byte(tc.body)))
			e.poll()
			docs, held, told := e.n(`SELECT count(*) FROM documents`), e.n(`SELECT count(*) FROM held_mail WHERE reason = 'auth' AND kind = 'ses'`), e.n(`SELECT count(*) FROM confirmations`)
			if tc.filed && (docs != 1 || held != 0 || told != 1) {
				t.Errorf("%d documents, %d held, %d to tell; want it filed", docs, held, told)
			}
			if !tc.filed && (docs != 0 || held != 1 || told != 0) {
				t.Errorf("%d documents, %d held, %d to tell; want it held", docs, held, told)
			}
		})
	}
}

func TestWithTheSenderCheckOffAmazonsVerdictHoldsNothing(t *testing.T) {
	e, s3 := newSESEnv(t)
	e.save(func(c *settings.Mail) { c.RequireAuthenticated = false })
	s3.Put("inbox/o", fakes.AmazonMail("alex@example.org", acceptAddr, fakes.Verdict{Result: fakes.Fail}, []byte(plain("alex@example.org", "o@example.org", pdfAtt("a.pdf", "a")))))
	e.poll()
	// A sender the verdict does not vouch for still moves nothing by collection rules.
	if got := e.text(`SELECT verified_from FROM documents`); got != "" {
		t.Errorf("verified sender %q", got)
	}
}

func TestWhatStaysInTheBucketIsNotReadAgain(t *testing.T) {
	e, s3 := newSESEnv(t)
	e.confirmations()
	e.fillHeld()
	s3.Put("inbox/"+setupNotice, []byte("From: aws@example.com\r\nTo: "+acceptAddr+"\r\n\r\nset up"))
	s3.Put("inbox/unreadable", []byte("this is no message\r\n\r\n"))
	s3.Put("inbox/stranger", passes("sam@example.net", plain("sam@example.net", "s@example.net", pdfAtt("s.pdf", "s"))))
	s3.Put("inbox/unfiled", fakes.AmazonMail("alex@example.org", acceptAddr, fakes.Verdict{Result: fakes.Fail}, []byte(plain("alex@example.org", "u@example.org", pdfAtt("u.pdf", "u")))))
	s3.Put("inbox/large", append([]byte(plain("alex@example.org", "l@example.org")), make([]byte, limits.MaxUploadBytes)...))
	e.poll()
	left := []string{"inbox/large", "inbox/stranger", "inbox/unfiled", "inbox/unreadable"}
	e.later(2 * time.Hour)
	e.poll()
	e.poll()
	if got := s3.Names(); !slices.Equal(got, left) {
		t.Fatalf("left in the bucket: %v", got)
	}
	for _, name := range left {
		if n := s3.downloads(name); n != 1 {
			t.Errorf("%s downloaded %d times", name, n)
		}
	}
	if s3.downloads("inbox/"+setupNotice) != 0 || e.n(`SELECT count(*) FROM mail_seen`) != 4 {
		t.Error("Amazon's notice was read or recorded")
	}
	var notes []string
	for _, k := range e.skipped() {
		notes = append(notes, k.From+": "+k.Outcome)
	}
	all := strings.Join(notes, "\n")
	for _, want := range []string{
		"sam@example.net: From an unknown sender and held mail is full",
		"alex@example.org: The sender check failed and held mail is full. It is still in the bucket",
		"alex@example.org: Message too large",
		": Message could not be read",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("skipped:\n%s\nwithout %q", all, want)
		}
	}
	if e.n(`SELECT count(*) FROM confirmations`) != 0 {
		t.Error("a confirmation for mail that was not filed")
	}
}

func TestAFailedDeleteRepeatsNothingButTheDelete(t *testing.T) {
	e, s3 := newSESEnv(t)
	e.confirmations()
	s3.Put("inbox/b", passes("alex@example.org", plain("alex@example.org", "b@example.org", pdfAtt("a.pdf", "a"))))
	if err := s3.SetMode(fakes.S3NoDelete); err != nil {
		t.Fatal(err)
	}
	_ = e.svc.Poll(context.Background())
	if e.n(`SELECT count(*) FROM mail_seen WHERE state = 'pending' AND outcome = 'imported 1'`) != 1 || e.n(`SELECT count(*) FROM confirmations`) != 1 {
		t.Fatal("the outcome and its confirmation were not recorded before the delete")
	}
	if err := s3.SetMode(fakes.S3OK); err != nil {
		t.Fatal(err)
	}
	// Sent and gone: a resumed message must not make another.
	if _, err := e.d.W.Exec(`DELETE FROM confirmations`); err != nil {
		t.Fatal(err)
	}
	e.later(time.Hour)
	e.poll()
	if len(s3.Names()) != 0 || e.n(`SELECT count(*) FROM documents`) != 1 || e.n(`SELECT count(*) FROM confirmations`) != 0 || s3.downloads("inbox/b") != 1 {
		t.Fatalf("left %v, %d confirmations, %d downloads", s3.Names(), e.n(`SELECT count(*) FROM confirmations`), s3.downloads("inbox/b"))
	}
}

func TestACheckWhoseListBreaksOffForgetsNothing(t *testing.T) {
	e, s3 := newSESEnv(t)
	for _, name := range []string{"a", "b"} {
		s3.Put("inbox/"+name, fakes.AmazonMail("alex@example.org", "other@example.com", fakes.Verdict{Result: fakes.Pass}, msg("alex@example.org", "other@example.com", name+"@example.org", "")))
	}
	e.poll()
	s3.SetPageSize(1)
	if err := s3.SetMode(fakes.S3Page2); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Poll(context.Background()); err == nil {
		t.Fatal("a list that broke off passed")
	}
	if n := e.n(`SELECT count(*) FROM mail_seen`); n != 2 {
		t.Fatalf("records = %d, want both", n)
	}
}

func TestMailIsTakenUpOnceItsAddressIsAccepted(t *testing.T) {
	const other = "bills@example.com"
	mailbox := newEnv(t)
	mailbox.save(func(c *settings.Mail) { c.AcceptAddresses = []string{"ills@example.com"} })
	mailbox.deliver(msg("alex@example.org", other, "p@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	bucket, s3 := newSESEnv(t)
	s3.Put("inbox/p", fakes.AmazonMail("alex@example.org", other, fakes.Verdict{Result: fakes.Pass}, msg("alex@example.org", other, "p@example.org", "", pdfAtt("a.pdf", "a"))))
	for _, e := range []*env{mailbox, bucket} {
		e.poll()
		e.poll()
		if e.n(`SELECT count(*) FROM documents`) != 0 {
			t.Fatal("filed for an address that is not accepted")
		}
		e.save(func(c *settings.Mail) { c.AcceptAddresses = []string{other} })
		e.poll()
		if e.n(`SELECT count(*) FROM documents`) != 1 {
			t.Errorf("%s: not taken up", e.config().Kind)
		}
	}
	if n := s3.downloads("inbox/p"); n != 2 {
		t.Errorf("downloaded %d times, want once for each list of addresses", n)
	}
}

func TestTheAddressAmazonTookAMessageInFor(t *testing.T) {
	to := "sam@example.net"
	body := string(msg("alex@example.org", to, "c@example.org", "", pdfAtt("a.pdf", "a")))
	for name, tc := range map[string]struct {
		raw   []byte
		taken bool
	}{
		"a blind copy": {passes("alex@example.org", body), true},
		"the address typed into the server's name": {fakes.AmazonMail("alex@example.org", to, fakes.Verdict{Result: fakes.Pass, Helo: "x for " + acceptAddr + ";"}, []byte(body)), false},
		"a made-up line lower down": {fakes.AmazonMail("alex@example.org", to, fakes.Verdict{Result: fakes.Pass},
			[]byte("Received: from mail.example.org\r\n for "+acceptAddr+";\r\n"+body)), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			s3.Put("inbox/c", tc.raw)
			e.poll()
			if got := e.n(`SELECT count(*) FROM documents`) == 1; got != tc.taken {
				t.Errorf("taken = %v, want %v", got, tc.taken)
			}
			if tc.taken {
				if at := e.text(`SELECT received_at_address FROM documents`); at != acceptAddr {
					t.Errorf("received at %q", at)
				}
			}
		})
	}
}

func TestHeldMailIsJudgedByTheKindItCameThrough(t *testing.T) {
	ctx := context.Background()
	t.Run("Amazon's marks typed into a mailbox's mail", func(t *testing.T) {
		e, _ := newSESEnv(t)
		e.kind(settings.KindIMAP)
		// Held while the check was off, so that no reason is kept against it.
		e.save(func(c *settings.Mail) { c.RequireAuthenticated = false })
		e.deliver(passes("sam@example.net", plain("sam@example.net", "h@example.net", pdfAtt("a.pdf", "a"))))
		e.poll()
		e.save(func(c *settings.Mail) { c.RequireAuthenticated = true })
		e.kind(settings.KindSES)
		held, err := e.svc.ListHeld(ctx)
		if err != nil || len(held) != 1 || held[0].Reason != reasonAuth || held[0].CanAllow {
			t.Fatalf("held = %+v, %v", held, err)
		}
		if _, err := e.svc.AllowHeld(ctx, held[0].ID, 1); !errors.Is(err, ErrCannotAllow) {
			t.Fatalf("allow = %v", err)
		}
	})
	t.Run("Amazon's mail once a mailbox is read again", func(t *testing.T) {
		e, s3 := newSESEnv(t)
		e.confirmations()
		s3.Put("inbox/1", passes("sam@example.net", plain("sam@example.net", "h1@example.net", pdfAtt("a.pdf", "a"))))
		s3.Put("inbox/2", passes("sam@example.net", plain("sam@example.net", "h2@example.net", pdfAtt("b.pdf", "b"))))
		e.poll()
		e.kind(settings.KindIMAP)
		held, err := e.svc.ListHeld(ctx)
		if err != nil || len(held) != 2 || held[0].Reason != reasonUnknown || !held[0].CanAllow {
			t.Fatalf("held = %+v, %v", held, err)
		}
		a, err := e.svc.AllowHeld(ctx, held[0].ID, 1)
		if err != nil || a.Documents != 2 || a.Unverified != 0 {
			t.Fatalf("allow = %+v, %v", a, err)
		}
		// Accepted by hand, long after the files left the bucket.
		if len(s3.Names()) != 0 || e.n(`SELECT count(*) FROM confirmations`) != 0 {
			t.Error("accepting held mail told someone")
		}
		if got := e.text(`SELECT group_concat(verified_from) FROM documents`); got != "sam@example.net,sam@example.net" {
			t.Errorf("verified sender %q", got)
		}
	})
}

func TestAConfirmationSaysWhatBecameOfEachFile(t *testing.T) {
	e, s3 := newSESEnv(t)
	e.confirmations()
	s3.Put("inbox/1", passes("alex@example.org", plain("alex@example.org", "w1@example.org", att{name: "old.pdf", mime: "application/pdf", body: pdf("old")})))
	e.poll()
	if _, err := e.d.W.Exec(`DELETE FROM confirmations`); err != nil {
		t.Fatal(err)
	}
	broken := string(brokenMsg("alex@example.org", "x@example.org"))
	broken = broken[strings.Index(broken, "--XX\r\nContent-Type: application/pdf"):]
	mixed := plain("alex@example.org", "w2@example.org",
		att{name: "new.pdf", mime: "application/pdf", body: pdf("new")},
		att{name: "again.pdf", mime: "application/pdf", body: pdf("new")},
		att{name: "old.pdf", mime: "application/pdf", body: pdf("old")},
		att{name: "notes.zip", mime: "application/zip", body: []byte("PK\x03\x04 nothing")},
	)
	mixed = strings.TrimSuffix(mixed, "--XX--\r\n") + strings.Replace(broken, "bad.pdf", "cut.pdf", 2)
	s3.Put("inbox/2", passes("alex@example.org", mixed))
	e.poll()

	var files []letter.File
	if err := json.Unmarshal([]byte(e.text(`SELECT files FROM confirmations`)), &files); err != nil {
		t.Fatal(err)
	}
	id := func(name string) int64 { return int64(e.n(`SELECT id FROM documents WHERE filename = ?`, name)) }
	want := []letter.File{
		{Name: "new.pdf", Document: id("new.pdf"), Was: letter.Filed},
		{Name: "old.pdf", Document: id("old.pdf"), Was: letter.Already},
		{Name: "notes.zip", Was: letter.Kind},
		{Name: "cut.pdf", Was: letter.Damaged},
	}
	if !slices.Equal(files, want) {
		t.Errorf("files = %+v\nwant %+v", files, want)
	}
	if got := e.text(`SELECT json_array(user_id, subject, inbox_addr) FROM confirmations`); got != `[1,"Water bill","inbox@example.com"]` {
		t.Errorf("row = %s", got)
	}
}

func TestWhenNoConfirmationIsRecorded(t *testing.T) {
	ctx := context.Background()
	mine := func(id string, headers ...string) string {
		return strings.Join(headers, "") + plain("alex@example.org", id, pdfAtt("a.pdf", id))
	}
	noID := func(tag string) string {
		return strings.Replace(mine(tag), "Message-ID: <"+tag+">\r\n", "", 1)
	}
	for name, tc := range map[string]struct {
		setup    func(*env)
		envelope string
		messages []string
		want     int
	}{
		"one a message":             {nil, "alex@example.org", []string{mine("1@example.org"), mine("2@example.org")}, 2},
		"each without a Message-ID": {nil, "alex@example.org", []string{noID("3@example.org"), noID("4@example.org")}, 2},
		"met again under a number":  {nil, "alex@example.org", []string{mine("5@example.org"), mine("5@example.org", "X-Copy: 2\r\n")}, 1},
		"switched off": {func(e *env) {
			_ = e.svc.Settings.Put(ctx, settings.KeyConfirmations, settings.Confirmations{Host: "smtp.example.com", From: "archive@example.com"})
		}, "alex@example.org", []string{mine("6@example.org")}, 0},
		"no public address":  {func(e *env) { _ = e.svc.Settings.Put(ctx, settings.KeyPublicURL, "") }, "alex@example.org", []string{mine("7@example.org")}, 0},
		"an automatic reply": {nil, "alex@example.org", []string{mine("8@example.org", "Auto-Submitted: auto-replied\r\n")}, 0},
		"said not automatic": {nil, "alex@example.org", []string{mine("9@example.org", "Auto-Submitted: No\r\n")}, 1},
		"a bounce":           {nil, "", []string{mine("10@example.org")}, 0},
		"a machine's own":    {nil, "alex@example.org", []string{mine("11@example.org", "Auto-Submitted: auto-generated\r\n")}, 1},
		"a delivery report": {nil, "alex@example.org", []string{strings.Replace(mine("12@example.org", "Auto-Submitted: auto-generated\r\n"),
			"multipart/mixed", "multipart/report; report-type=delivery-status", 1)}, 0},
		"a mail server's": {func(e *env) {
			if _, err := e.d.W.Exec(`INSERT INTO mail_senders (address, user_id) VALUES ('*@example.org', 1)`); err != nil {
				t.Fatal(err)
			}
		}, "alex@example.org", []string{strings.Replace(mine("13@example.org"), "alex@example.org", "MAILER-DAEMON@example.org", 1)}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			e.confirmations()
			if tc.setup != nil {
				tc.setup(e)
			}
			for i, m := range tc.messages {
				v := fakes.Verdict{Result: fakes.Pass, HeaderI: "@example.org", HeaderFrom: "example.org"}
				s3.Put(fmt.Sprintf("inbox/%d", i), fakes.AmazonMail(tc.envelope, acceptAddr, v, []byte(m)))
			}
			e.poll()
			if n := e.n(`SELECT count(*) FROM documents`); n == 0 {
				t.Fatal("nothing was filed")
			}
			if n := e.n(`SELECT count(*) FROM confirmations`); n != tc.want {
				t.Errorf("confirmations = %d, want %d", n, tc.want)
			}
		})
	}
}

func TestChangingTheKindAndBackFilesNothingAgain(t *testing.T) {
	e, s3 := newSESEnv(t)
	e.confirmations()
	e.save(func(c *settings.Mail) { c.ProcessedFolder = "" })
	e.kind(settings.KindIMAP)
	e.deliver(msg("alex@example.org", acceptAddr, "k1@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	e.poll()
	e.kind(settings.KindSES)
	s3.Put("inbox/k", passes("alex@example.org", plain("alex@example.org", "k2@example.org", pdfAtt("b.pdf", "b"))))
	// Start-up hands old records to the mailbox, whichever kind is in use.
	if _, err := e.d.W.Exec(`INSERT INTO mail_seen (uidvalidity, uid, state, at) VALUES (1, 50, 'done', ?)`, e.svc.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	e.claim()
	e.poll()
	e.kind(settings.KindIMAP)
	if n := e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = ? AND uid = 50`, mailboxKey(e.config())); n != 1 {
		t.Error("an old record did not go to the mailbox")
	}
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 2 || e.n(`SELECT count(*) FROM confirmations`) != 2 || e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done' AND outcome = 'imported 1'`) != 2 {
		t.Errorf("%d documents, %d confirmations", e.n(`SELECT count(*) FROM documents`), e.n(`SELECT count(*) FROM confirmations`))
	}
}

func TestChangingTheKindAndBackAfterTheRetentionReadsNothingAgain(t *testing.T) {
	long := limits.MailSeenRetention + 24*time.Hour
	t.Run("a mailbox that keeps its mail", func(t *testing.T) {
		t.Parallel()
		e, _ := newSESEnv(t)
		e.confirmations()
		e.save(func(c *settings.Mail) { c.ProcessedFolder = "" })
		e.kind(settings.KindIMAP)
		e.deliver(msg("alex@example.org", acceptAddr, "o1@example.org", goodAuth, pdfAtt("a.pdf", "a")))
		e.deliver(msg("sam@example.net", acceptAddr, "o2@example.net", goodAuth, pdfAtt("b.pdf", "b")))
		e.poll()
		e.later(long)
		e.kind(settings.KindSES)
		e.poll()
		e.kind(settings.KindIMAP)
		e.poll()
		// The stranger's message has expired by now; read again, it would be held again.
		if told, held := e.n(`SELECT count(*) FROM confirmations`), e.n(`SELECT count(*) FROM held_mail`); told != 1 || held != 0 {
			t.Errorf("%d confirmations, %d held", told, held)
		}
	})
	t.Run("a bucket with mail left in it", func(t *testing.T) {
		t.Parallel()
		e, s3 := newSESEnv(t)
		s3.Put("inbox/o", fakes.AmazonMail("alex@example.org", "x"+acceptAddr, fakes.Verdict{Result: fakes.Pass}, msg("alex@example.org", "x"+acceptAddr, "o3@example.org", "")))
		e.poll()
		e.later(long)
		e.kind(settings.KindIMAP)
		e.poll()
		e.kind(settings.KindSES)
		e.poll()
		if n := s3.downloads("inbox/o"); n != 1 {
			t.Errorf("downloaded %d times", n)
		}
	})
}

func TestAnObjectGoneBetweenTheListAndTheReadHasNoOutcome(t *testing.T) {
	e, s3 := newSESEnv(t)
	s3.Put("inbox/g", passes("alex@example.org", plain("alex@example.org", "g@example.org", pdfAtt("a.pdf", "a"))))
	s3.denied = "inbox/g"
	_ = e.svc.Poll(context.Background())
	if e.n(`SELECT count(*) FROM mail_seen WHERE state = 'done' OR outcome <> ''`) != 0 || e.n(`SELECT count(*) FROM documents`) != 0 {
		t.Fatal("a refused download counted as an outcome")
	}
	s3.mu.Lock()
	s3.denied = ""
	s3.mu.Unlock()
	e.later(time.Hour)
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 1 {
		t.Fatal("not filed once it could be read")
	}
}

func TestWhatIsSaidOfAnAmazonInbox(t *testing.T) {
	ctx := context.Background()
	mode := func(m fakes.S3Mode) func(*env, *amazon) {
		return func(_ *env, s3 *amazon) { _ = s3.SetMode(m) }
	}
	for name, tc := range map[string]struct {
		setup func(*env, *amazon)
		want  string
	}{
		"unknown key ID": {mode(fakes.S3BadKey), "Amazon doesn’t know this access key ID."},
		"wrong secret":   {mode(fakes.S3BadSecret), "This secret access key does not belong to this access key ID."},
		"not allowed":    {mode(fakes.S3Denied), "Amazon doesn’t let this access key open the bucket."},
		"no such bucket": {mode(fakes.S3NoBucket), "There is no bucket with this name."},
		"another region": {mode(fakes.S3Region), "This bucket is in another region. Check the AWS region."},
		"no answer":      {mode(fakes.S3Down), "Can’t reach Amazon."},
		"another bucket": {func(e *env, _ *amazon) { e.save(func(c *settings.Mail) { c.SESBucket = "another-bucket" }) }, "Enter the secret access key again."},
		"no key saved":   {func(e *env, _ *amazon) { _ = e.svc.Secrets.Remove(ctx, secrets.SESSecretKey) }, "Enter the secret access key again."},
		"no address":     {func(e *env, _ *amazon) { e.save(func(c *settings.Mail) { c.AcceptAddresses = nil }) }, "Enter the address to accept mail for, then save."},
		"the proxy's word": {func(e *env, _ *amazon) {
			e.svc.sesBase = "https://s3.example.com"
			e.through(startProxy(e.t, &fakeProxy{status: "403 Forbidden"}, nil))
		}, "refused to connect to s3.example.com:443"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			e.svc.Health = health.New()
			tc.setup(e, s3)
			err := e.svc.Test(ctx)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("test says %v, want %q", err, tc.want)
			}
			st, serr := e.svc.Status(ctx)
			if serr != nil || st.State != "error" || st.Message != err.Error() {
				t.Errorf("status = %+v, %v", st, serr)
			}
			card := e.svc.Health.Snapshot()[0]
			fault := health.FaultAmazon
			if strings.Contains(tc.want, "refused to connect") {
				fault = health.FaultProxy
			}
			said := card.Message + " " + health.Explanation(health.Mail, card.Fault)
			if card.Fault != fault || card.Message != err.Error() || strings.Contains(said, "mailbox") || strings.Contains(said, "folder") {
				t.Errorf("health card %q: %s", card.Fault, said)
			}
			for c := err; c != nil; c = errors.Unwrap(c) {
				if strings.Contains(c.Error(), sesKey) || strings.Contains(c.Error(), sesKeyID) {
					t.Errorf("shows a key: %v", c)
				}
			}
			// What was found about one kind of inbox is not said of the other.
			e.kind(settings.KindIMAP)
			if st, err := e.svc.Status(ctx); err != nil || st.Message != "Not checked yet." {
				t.Errorf("status of the mailbox = %+v, %v", st, err)
			}
		})
	}
}

// The health report is read by the Claude connector, which may not see the
// inbox's settings, and the URL in a raw error holds them. Not parallel: it
// takes over the default logger.
func TestAFailedAmazonCheckKeepsTheBucketToTheLog(t *testing.T) {
	ctx := context.Background()
	const folder = "letterbox-q7"
	for name, fail := range map[string]func(*env, *amazon){
		"no answer": func(_ *env, s3 *amazon) { _ = s3.SetMode(fakes.S3Down) },
		"proxy refuses": func(e *env, _ *amazon) {
			e.svc.sesBase = "https://s3.example.com"
			e.through(startProxy(e.t, &fakeProxy{status: "403 Forbidden"}, nil))
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, s3 := newSESEnv(t)
			e.svc.Health = health.New()
			e.save(func(c *settings.Mail) { c.SESFolder = folder + "/" })
			fail(e, s3)
			var logged bytes.Buffer
			before := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
			t.Cleanup(func() { slog.SetDefault(before) })
			for how, check := range map[string]func(context.Context) error{"check now": e.svc.Test, "poll": e.svc.Poll} {
				e.svc.Health.Forget(health.Mail)
				if err := check(ctx); err == nil {
					t.Fatalf("%s: no error", how)
				}
				card := e.svc.Health.Snapshot()[0]
				if said := card.Message + " " + card.Detail; card.OK || strings.Contains(said, sesBucket) || strings.Contains(said, folder) {
					t.Errorf("%s: health says %q", how, said)
				}
			}
			if !strings.Contains(logged.String(), sesBucket) || !strings.Contains(logged.String(), folder) {
				t.Errorf("the cause is not in the log: %s", logged.String())
			}
		})
	}
}

func TestTryingSettingsForABucket(t *testing.T) {
	ctx := context.Background()
	e, s3 := newSESEnv(t)
	cfg := e.config()
	wrong, empty := "wrong-key", ""
	if _, err := e.svc.TestConfig(ctx, cfg, nil); err != nil {
		t.Fatalf("saved key: %v", err)
	}
	other := cfg
	other.SESBucket = "another-bucket"
	none := cfg
	none.SESRegion = ""
	for name, tc := range map[string]struct {
		cfg    settings.Mail
		secret *string
		want   string
	}{
		"saved key, another bucket": {other, nil, "Enter the secret access key again."},
		"a field missing":           {none, &wrong, "Fill in the region, the bucket and the key first."},
		"an empty key":              {cfg, &empty, "Fill in the region, the bucket and the key first."},
	} {
		if _, err := e.svc.TestConfig(ctx, tc.cfg, tc.secret); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := s3.SetMode(fakes.S3BadSecret); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TestConfig(ctx, cfg, &wrong); err == nil || !strings.Contains(err.Error(), "does not belong") {
		t.Errorf("a typed key: %v", err)
	}
	if err := e.svc.Secrets.Remove(ctx, secrets.SESSecretKey); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TestConfig(ctx, cfg, nil); err == nil || err.Error() != "Fill in the region, the bucket and the key first." {
		t.Errorf("no key at all: %v", err)
	}
}

func TestAmazonIsReachedThroughTheProxy(t *testing.T) {
	e, s3 := newSESEnv(t)
	cert, roots := testCert(t)
	srv := httptest.NewUnstartedServer(s3)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	p := startProxy(t, &fakeProxy{backend: srv.Listener.Addr().String(), status: "200 Connection established"}, nil)
	e.through(p)
	e.svc.roots, e.svc.sesBase = roots, "https://s3.example.com"
	s3.Put("inbox/x", passes("alex@example.org", plain("alex@example.org", "x1@example.org", pdfAtt("a.pdf", "a"))))
	e.poll()
	if target, _ := p.got(); target != "s3.example.com:443" || e.n(`SELECT count(*) FROM documents`) != 1 {
		t.Errorf("CONNECT to %q", target)
	}
}

func TestABucketSavedWithoutItsKeyIDIsStillRemembered(t *testing.T) {
	e, s3 := newSESEnv(t)
	// Held, so it stays in the bucket: forgotten, it would be read again.
	s3.Put("inbox/s", passes("sam@example.net", plain("sam@example.net", "r1@example.net", pdfAtt("a.pdf", "a"))))
	e.poll()
	box := mailboxKey(e.config())
	e.save(func(c *settings.Mail) { c.SESAccessKeyID = "" })
	e.kind(settings.KindIMAP)
	e.later(limits.MailSeenRetention + 24*time.Hour)
	e.poll()
	if n := e.n(`SELECT count(*) FROM mail_seen WHERE mailbox = ?`, box); n != 1 {
		t.Errorf("records of the bucket = %d, want 1", n)
	}
}

func TestAnInboxNotSetUpLosesTheFaultOfTheOneBefore(t *testing.T) {
	ctx := context.Background()
	e, _ := newSESEnv(t)
	e.svc.Health = health.New()
	e.svc.Health.Set(health.Mail, false, "login: refused")
	e.save(func(c *settings.Mail) { c.SESRegion = "" })
	if err := e.svc.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.Health.Snapshot(); len(got) != 0 {
		t.Errorf("health = %+v", got)
	}
}

func TestAKeyThatMayNotReadOrDeleteIsSaidToBeRefused(t *testing.T) {
	ctx := context.Background()
	const refused = "Amazon doesn’t let this access key read or delete the mail in the bucket."
	for name, deny := range map[string]func(*amazon, bool){
		"no delete": func(a *amazon, on bool) {
			mode := fakes.S3OK
			if on {
				mode = fakes.S3NoDelete
			}
			_ = a.SetMode(mode)
		},
		"no read": func(a *amazon, on bool) {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.denied = ""
			if on {
				a.denied = "inbox/1"
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			deny(s3, true)
			s3.Put("inbox/1", passes("alex@example.org", plain("alex@example.org", "d1@example.org", pdfAtt("a.pdf", "a"))))
			said := func(when string, want, fault string) {
				t.Helper()
				st, err := e.svc.Status(ctx)
				if err != nil || st.Message != want || st.Fault != fault {
					t.Errorf("%s: status = %q, fault %q, %v", when, st.Message, st.Fault, err)
				}
			}
			_ = e.svc.Poll(ctx)
			said("refused", refused, refused)
			// The message waits its turn, and the key is no better for it.
			e.poll()
			said("backing off", refused, refused)
			deny(s3, false)
			e.later(time.Hour)
			e.poll()
			said("put right", "", "")
		})
	}
}

// What Archive sends is marked as a machine's and holds no file: answered, it would be answered for ever.
func TestAMachinesMessageWithNothingAttachedIsNotConfirmed(t *testing.T) {
	e, s3 := newSESEnv(t)
	e.confirmations()
	s3.Put("inbox/a", passes("alex@example.org", "Auto-Submitted: auto-generated\r\n"+plain("alex@example.org", "g1@example.org")))
	e.poll()
	if e.n(`SELECT count(*) FROM mail_seen WHERE outcome = 'imported 0'`) != 1 || e.n(`SELECT count(*) FROM confirmations`) != 0 {
		t.Errorf("confirmations = %d", e.n(`SELECT count(*) FROM confirmations`))
	}
}

func TestAConfirmationNamesAPartThatCouldNotBeOpened(t *testing.T) {
	e, s3 := newSESEnv(t)
	e.confirmations()
	deep := "Content-Type: text/plain\r\n\r\nhello"
	for range maxForwardDepth + 1 {
		deep = "Content-Type: message/rfc822\r\n\r\n" + deep
	}
	m := strings.TrimSuffix(plain("alex@example.org", "u1@example.org", pdfAtt("a.pdf", "u")), "--XX--\r\n") +
		"--XX\r\nContent-Type: message/rfc822\r\nContent-Disposition: attachment; filename=old.eml\r\n\r\nno header\r\n--XX\r\n" + deep + "\r\n--XX--\r\n"
	s3.Put("inbox/u", passes("alex@example.org", m))
	e.poll()

	var files []letter.File
	if err := json.Unmarshal([]byte(e.text(`SELECT files FROM confirmations`)), &files); err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || files[1] != (letter.File{Name: "old.eml", Was: letter.Damaged}) || files[2].Name == "" || files[2].Was != letter.Damaged {
		t.Errorf("files = %+v", files)
	}
}
