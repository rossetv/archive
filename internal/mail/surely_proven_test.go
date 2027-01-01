package mail

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/settings"
)

const provenPapers = `SELECT coalesce(group_concat(filename || ' ' || mail_proven, ', '), '') FROM (SELECT * FROM documents ORDER BY filename)`

func TestAMailIsSurelyProvenOnlyByTheInboxsOwnProvider(t *testing.T) {
	e := newEnv(t)
	p := authz.Principal{UserID: 1, Perms: authz.View | authz.Upload, AllCollections: true}
	const (
		pass    = "; dmarc=pass header.from=example.org"
		gmail   = "imap.gmail.com"
		another = "imap.example.com"
	)
	for name, tc := range map[string]struct {
		host, named, auth string
		want              string
	}{
		"another server, not named":       {another, "", "mx.example.com" + pass, "a.pdf 0"},
		"another server, named":           {another, "mx.example.com", "mx.example.com" + pass, "a.pdf 1"},
		"another server, a second named":  {another, "mx.example.com", "mx.example.net" + pass, "a.pdf 0"},
		"another server, named, failed":   {another, "mx.example.com", "mx.example.com; dmarc=fail", "a.pdf 0"},
		"a server with a name like Gmail": {"imap.gmail.com.example.com", "", "mx.google.com" + pass, "a.pdf 0"},
		"iCloud":                          {"imap.mail.me.com", "", "dmarc.icloud.com" + pass, "a.pdf 1"},
		"Gmail":                           {gmail, "", "mx.google.com" + pass, "a.pdf 1"},
		"Gmail, another's verdict":        {gmail, "", "mx.example.com" + pass, "a.pdf 0"},
		"Gmail, no verdict":               {gmail, "", "", "a.pdf 0"},
		"Fastmail":                        {"imap.fastmail.com", "", "mx1.messagingengine.com" + pass, "a.pdf 1"},
		"Fastmail, failed":                {"imap.fastmail.com", "", "mx1.messagingengine.com; dmarc=fail", "a.pdf 0"},
	} {
		if _, err := e.d.W.Exec(`DELETE FROM documents`); err != nil {
			t.Fatal(err)
		}
		m, err := readEntity(msg("alex@example.org", acceptAddr, "p1@example.org", tc.auth, pdfAtt("a.pdf", "a")))
		if err != nil {
			t.Fatal(err)
		}
		cfg := settings.Mail{Host: tc.host, TrustedAuthservID: tc.named, RequireAuthenticated: true, AcceptAddresses: []string{acceptAddr}}
		if _, _, err := e.svc.file(context.Background(), p, m, cfg, "x", nil); err != nil {
			t.Fatal(err)
		}
		if got := e.text(provenPapers); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestAMailFiledWhileSendersAreNotCheckedStaysUnproven(t *testing.T) {
	e := newEnv(t)
	e.save(func(c *settings.Mail) { c.RequireAuthenticated = false })
	mail := msg("alex@example.org", acceptAddr, "p1@example.org", goodAuth, pdfAtt("a.pdf", "a"))
	e.deliver(mail)
	e.poll()
	e.save(func(c *settings.Mail) { c.RequireAuthenticated = true })
	e.deliver(mail)
	e.deliver(msg("alex@example.org", acceptAddr, "p2@example.org", goodAuth, pdfAtt("b.pdf", "b")))
	e.poll()
	if got := e.text(provenPapers); got != "a.pdf 0, b.pdf 1" {
		t.Errorf("papers: %s", got)
	}
}

func TestHeldMailFiledByHandIsProvenOnlyIfItsSenderPassed(t *testing.T) {
	e := newEnv(t)
	for _, h := range e.holdAll(
		msg("robin@example.net", acceptAddr, "h1@example.net", "mx.example.com; dmarc=fail", pdfAtt("failed.pdf", "f")),
		msg("robin@example.net", acceptAddr, "h2@example.net", netAuth, pdfAtt("passed.pdf", "p")),
	) {
		if _, _, err := e.svc.AcceptHeld(context.Background(), h.ID, 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.text(provenPapers); got != "failed.pdf 0, passed.pdf 1" {
		t.Errorf("papers: %s", got)
	}
}

func TestAmazonsVerdictProvesAMailWhileSendersAreChecked(t *testing.T) {
	e, s3 := newSESEnv(t)
	e.save(func(c *settings.Mail) { c.TrustedAuthservID = "" })
	put := func(id, name string) {
		s3.Put("inbox/"+id, passes("alex@example.org", plain("alex@example.org", id+"@example.org", pdfAtt(name, name))))
		e.poll()
	}
	put("s1", "a.pdf")
	e.save(func(c *settings.Mail) { c.RequireAuthenticated = false })
	put("s2", "b.pdf")
	if got := e.text(provenPapers); got != "a.pdf 1, b.pdf 0" {
		t.Errorf("papers: %s", got)
	}
}
