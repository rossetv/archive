package test

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/settings"
)

const (
	archiveAddr = "inbox@example.com"
	billRule    = "Title bills as 'Supplier bill — Month YYYY'."
)

// household names the install's default collection, as the owner would in Settings.
func household(t *testing.T, admin *client) int64 {
	t.Helper()
	var cols api.CollectionsResponse
	admin.get("/api/collections").want(t, 200).into(t, &cols)
	id := cols.DefaultID
	admin.send("PUT", "/api/collections", api.CollectionsRequest{
		Collections: []api.CollectionInput{{ID: id, Name: "Household"}}, DefaultID: id}).want(t, 200)
	return id
}

// connectMailbox points the app at the in-process IMAP server and allows the
// given addresses, each filed under a user, through the settings screen.
func (r *rig) connectMailbox(t *testing.T, admin *client, m *mailbox, senders map[string]int64) {
	t.Helper()
	// The screen has no plain-text choice; a test server speaks no TLS.
	must(t, r.app.Settings.Put(context.Background(), settings.KeyMail, settings.Mail{Host: m.host, Port: m.port, Security: "none"}))
	var in []api.AllowedSenderInput
	for addr, uid := range senders {
		in = append(in, api.AllowedSenderInput{Address: addr, UserID: uid})
	}
	admin.send("PUT", "/api/settings/mail", map[string]any{
		"server": m.host, "port": m.port, "login": "bot", "password": "hunter2-example",
		"accept_for": archiveAddr, "read_folder": "INBOX", "processed_folder": "Processed",
		"require_authenticated_sender": true, "trusted_authserv_id": "mx.example.com", "senders": in,
	}).want(t, 200)
}

func (c *client) documents(t *testing.T, query string) api.DocumentsResponse {
	t.Helper()
	var out api.DocumentsResponse
	c.get("/api/documents"+query).want(t, 200).into(t, &out)
	return out
}

func (c *client) document(t *testing.T, id int64) api.DocumentResponse {
	t.Helper()
	var out api.DocumentResponse
	c.get("/api/documents/"+itoa(id)).want(t, 200).into(t, &out)
	return out
}

// settled waits for a document to leave processing and returns it.
func (c *client) settled(t *testing.T, id int64) api.DocumentResponse {
	t.Helper()
	var d api.DocumentResponse
	poll(t, "document leaves processing", func() bool {
		d = c.document(t, id)
		return d.Status != "processing"
	})
	return d
}

func TestEmailedBillIsFiledByTheOwnersRuleAndAResendIsRecognised(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	hh := household(t, web)
	var rules api.RulesResponse
	web.send("GET", "/api/rules", nil).into(t, &rules)
	web.send("PUT", "/api/rules", api.RulesRequest{Version: rules.Version,
		Rules: append(rules.Rules, api.FilingRule{Text: billRule})}).want(t, 200)
	r.ai.set(func() {
		r.ai.gate = make(chan struct{})
		r.ai.filing = func(input string) map[string]any {
			f := defaultFiling()
			if contains(input, "Supplier bill") {
				f["title"] = "Acme Energy bill — March 2026"
			}
			return f
		}
	})
	mb := newMailbox(t)
	r.connectMailbox(t, web, mb, map[string]int64{"alex@example.org": alex.ID})

	bill := pdfOf("Electricity bill from Acme Energy for March 2026. Amount due on receipt of this statement.")
	mb.deliver(forward("alex@example.org", archiveAddr, "bill-1@example.org", "Fwd: your bill", map[string][]byte{"bill.pdf": bill}))
	must(t, r.app.Mail.Poll(context.Background()))

	// The classifier is held back: the document is in the Library, still being worked on.
	lib := web.documents(t, "")
	if lib.Total != 1 || lib.Documents[0].Status != "processing" {
		t.Fatalf("library right after the mailbox check = %+v", lib)
	}
	id := lib.Documents[0].ID
	if v := lib.Documents[0].Via; v.How != "email" || v.From != "alex@example.org" {
		t.Errorf("document says it came %+v", v)
	}
	r.ai.set(func() { close(r.ai.gate); r.ai.gate = nil })

	d := web.settled(t, id)
	if d.Status != "ready" || d.Title != "Acme Energy bill — March 2026" {
		t.Errorf("status %q, title %q: the rule added to the list was not applied", d.Status, d.Title)
	}
	if d.Date != "2026-03-01" || d.Sender == nil || d.Sender.Name != "Acme Energy" || d.Collection.ID != hh || d.Collection.Name != "Household" {
		t.Errorf("filed as date %q sender %v collection %+v", d.Date, d.Sender, d.Collection)
	}
	if len(d.Tags) != 1 || d.Tags[0].Name != "utilities" {
		t.Errorf("tags = %v", d.Tags)
	}
	if ocr, _ := r.ai.counts(); ocr != 0 {
		t.Errorf("%d page images went to the AI although the PDF has a text layer", ocr)
	}
	if mb.count("INBOX") != 0 || mb.count("Processed") != 1 {
		t.Errorf("inbox holds %d, processed folder holds %d", mb.count("INBOX"), mb.count("Processed"))
	}

	// The same file forwarded again is the same document, not a second one.
	mb.deliver(forward("alex@example.org", archiveAddr, "bill-2@example.org", "Fwd: your bill again", map[string][]byte{"bill.pdf": bill}))
	must(t, r.app.Mail.Poll(context.Background()))
	if lib := web.documents(t, ""); lib.Total != 1 {
		t.Errorf("a resend made %d documents", lib.Total)
	}
	if mb.count("INBOX") != 0 || mb.count("Processed") != 2 {
		t.Errorf("after the resend: inbox %d, processed %d", mb.count("INBOX"), mb.count("Processed"))
	}
}

func TestMailFromAStrangerIsHeldUntilAnAdminDropsIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	mb := newMailbox(t)
	r.connectMailbox(t, web, mb, map[string]int64{"alex@example.org": alex.ID})

	mb.deliver(forward("stranger@example.net", archiveAddr, "spam-1@example.net", "Cheap pills", map[string][]byte{"offer.pdf": pdfOf("A stranger's offer")}))
	must(t, r.app.Mail.Poll(context.Background()))

	if lib := web.documents(t, ""); lib.Total != 0 {
		t.Fatalf("a stranger's mail made %d documents", lib.Total)
	}
	if reqs := func() int { r.ai.mu.Lock(); defer r.ai.mu.Unlock(); return r.ai.requests }(); reqs != 0 {
		t.Errorf("%d requests reached the AI provider", reqs)
	}
	var act api.ActivityResponse
	web.get("/api/activity").want(t, 200).into(t, &act)
	if len(act.Held) != 1 || act.Held[0].From != "stranger@example.net" || act.Held[0].Files != 1 {
		t.Fatalf("held mail = %+v", act.Held)
	}

	var dropped api.DropHeldResponse
	web.send("POST", "/api/held/"+itoa(act.Held[0].ID)+"/drop", nil).want(t, 200).into(t, &dropped)
	if !dropped.Undo {
		t.Error("the drop cannot be undone")
	}
	web.get("/api/activity").want(t, 200).into(t, &act)
	if len(act.Held) != 0 {
		t.Errorf("held mail after the drop = %+v", act.Held)
	}
	if lib := web.documents(t, ""); lib.Total != 0 {
		t.Errorf("dropping made %d documents", lib.Total)
	}
}

func TestEmailedFilesAreConfirmedInOneEmailAndHeldMailAcceptedByHandIsNot(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	web := r.signedIn(alex)
	mb := newMailbox(t)
	r.connectMailbox(t, web, mb, map[string]int64{"alex@example.org": alex.ID})
	smtp, err := fakes.NewSMTP("none", nil)
	must(t, err)
	t.Cleanup(smtp.Close)
	web.send("PUT", "/api/settings/confirmations", api.ConfirmationSettingsRequest{
		On: true, Server: "127.0.0.1", Port: smtp.Port(), Security: "none", From: "archive@example.com"}).want(t, 200)

	mb.deliver(forward("alex@example.org", archiveAddr, "three-1@example.org", "Your bill is ready", map[string][]byte{
		"bill.pdf":    pdfOf("Electricity bill from Acme Energy for March 2026. Amount due on receipt of this statement."),
		"policy.pdf":  pdfOf("Home insurance policy from Harbour Insurance, renewed for the year from April 2026."),
		"payslip.pdf": lockedPDF(),
	}))
	must(t, r.app.Mail.Poll(context.Background()))
	// The sender looks by itself every ten seconds; Retry has it look now.
	poll(t, "the confirmation is sent", func() bool {
		must(t, r.app.Confirm.Retry(context.Background()))
		return len(smtp.Sent()) > 0
	})
	sent := smtp.Sent()
	if len(sent) != 1 || !slices.Equal(sent[0].To, []string{"alex@example.com"}) || sent[0].Subject != "Filed 2 of 3: one file waits for its password" {
		t.Fatalf("sent = %+v", sent)
	}
	if !strings.Contains(sent[0].Text, "payslip.pdf") || !strings.Contains(sent[0].Text, "Locked with a password") {
		t.Errorf("the locked file is not named as locked:\n%s", sent[0].Text)
	}
	links := regexp.MustCompile(regexp.QuoteMeta(publicURL)+`/#/doc/(\d+)`).FindAllStringSubmatch(sent[0].Text, -1)
	if len(links) != 3 || links[0][1] == links[1][1] || links[2][1] == links[0][1] || links[2][1] == links[1][1] {
		t.Fatalf("links = %v:\n%s", links, sent[0].Text)
	}
	for _, l := range links {
		web.get("/api/documents/"+l[1]).want(t, 200)
	}

	mb.deliver(forward("stranger@example.net", archiveAddr, "held-1@example.net", "An offer", map[string][]byte{"offer.pdf": pdfOf("A stranger's offer")}))
	must(t, r.app.Mail.Poll(context.Background()))
	var act api.ActivityResponse
	web.get("/api/activity").want(t, 200).into(t, &act)
	if len(act.Held) != 1 {
		t.Fatalf("held mail = %+v", act.Held)
	}
	var accepted api.AcceptHeldResponse
	web.send("POST", "/api/held/"+itoa(act.Held[0].ID)+"/accept", api.AcceptHeldRequest{UserID: alex.ID}).want(t, 200).into(t, &accepted)
	if accepted.DocumentsFiled != 1 {
		t.Fatalf("accepted = %+v", accepted)
	}
	var waiting int
	must(t, r.app.DB.R.QueryRowContext(context.Background(), `SELECT count(*) FROM confirmations`).Scan(&waiting))
	if waiting != 0 || len(smtp.Sent()) != 1 {
		t.Errorf("%d confirmations wait after the accept, %d sent", waiting, len(smtp.Sent()))
	}
}
