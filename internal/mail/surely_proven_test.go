package mail

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/rossetv/archive/internal/settings"
)

const provenPapers = `SELECT coalesce(group_concat(filename || ' ' || mail_proven, ', '), '') FROM (SELECT * FROM documents ORDER BY filename)`

func TestAMailIsSurelyProvenOnlyByTheInboxsOwnProvider(t *testing.T) {
	const (
		pass    = "; dmarc=pass header.from=example.org"
		gmail   = "imap.gmail.com"
		another = "imap.example.com"
	)
	for name, tc := range map[string]struct {
		host, named, auth string
		want              bool
	}{
		"another server, not named":       {another, "", "mx.example.com" + pass, false},
		"another server, named":           {another, "mx.example.com", "mx.example.com" + pass, true},
		"another server, a second named":  {another, "mx.example.com", "mx.example.net" + pass, false},
		"another server, named, failed":   {another, "mx.example.com", "mx.example.com; dmarc=fail", false},
		"a server with a name like Gmail": {"imap.gmail.com.example.com", "", "mx.google.com" + pass, false},
		"iCloud":                          {"imap.mail.me.com", "", "dmarc.icloud.com" + pass, true},
		"Gmail":                           {gmail, "", "mx.google.com" + pass, true},
		"Gmail, another's verdict":        {gmail, "", "mx.example.com" + pass, false},
		"Gmail, no verdict":               {gmail, "", "", false},
		"Gmail by its other name":         {"imap.googlemail.com", "", "mx.google.com" + pass, true},
		"Fastmail":                        {"imap.fastmail.com", "", "mx1.messagingengine.com" + pass, true},
		"Fastmail, failed":                {"imap.fastmail.com", "", "mx1.messagingengine.com; dmarc=fail", false},
	} {
		m, err := readEntity(msg("alex@example.org", acceptAddr, "p1@example.org", tc.auth, pdfAtt("a.pdf", "a")))
		if err != nil {
			t.Fatal(err)
		}
		cfg := settings.Mail{Host: tc.host, TrustedAuthservID: tc.named, RequireAuthenticated: true}
		if got := surelyProven(cfg, m); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
		// With the check off, collection rules by sender believe no other verdict either.
		cfg.RequireAuthenticated = false
		if got := senderProven(cfg, m) != ""; got != tc.want {
			t.Errorf("%s, unchecked: a rule by sender sees it %v, want %v", name, got, tc.want)
		}
	}
}

func TestWhileSendersAreCheckedARuleBelievesAServerNobodyNamed(t *testing.T) {
	m, err := readEntity(msg("alex@example.org", acceptAddr, "p1@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	if err != nil {
		t.Fatal(err)
	}
	if got := senderProven(settings.Mail{Host: "imap.example.com", RequireAuthenticated: true}, m); got != "alex@example.org" {
		t.Errorf("a rule by sender sees %q", got)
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

func TestHeldMailKeepsTheAnswerOfTheServerItCameFrom(t *testing.T) {
	ctx := context.Background()
	for name, file := range map[string]func(e *env, id int64) error{
		"filed by itself":         func(e *env, id int64) error { _, _, err := e.svc.AcceptHeld(ctx, id, 1); return err },
		"filed with its sender's": func(e *env, id int64) error { _, err := e.svc.AllowHeld(ctx, id, 1); return err },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			named := func(server string) { e.save(func(c *settings.Mail) { c.TrustedAuthservID = server }) }
			hold := func(from, id, file string) {
				e.deliver(msg(from, acceptAddr, id+"@example.net", netAuth, pdfAtt(file, file)))
				e.poll()
			}
			named("")
			hold("robin@example.net", "k1", "a.pdf")
			hold("robin@example.net", "k2", "b.pdf")
			named("mx.example.com")
			hold("sam@example.net", "k3", "c.pdf")
			hold("sam@example.net", "k4", "d.pdf")
			for from, server := range map[string]string{"robin@example.net": "mx.example.com", "sam@example.net": ""} {
				named(server)
				for {
					var id int64
					err := e.d.R.QueryRow(`SELECT id FROM held_mail WHERE from_addr = ? LIMIT 1`, from).Scan(&id)
					if errors.Is(err, sql.ErrNoRows) {
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					if err := file(e, id); err != nil {
						t.Fatal(err)
					}
				}
			}
			if got := e.text(provenPapers); got != "a.pdf 0, b.pdf 0, c.pdf 1, d.pdf 1" {
				t.Errorf("papers: %s", got)
			}
		})
	}
}

func TestHeldMailKeepsTheSenderRulesMayActOnAsItCame(t *testing.T) {
	e := newEnv(t)
	set := func(checked bool, server string) {
		e.save(func(c *settings.Mail) { c.RequireAuthenticated, c.TrustedAuthservID = checked, server })
	}
	hold := func(file string) {
		e.deliver(msg("robin@example.net", acceptAddr, file+"@example.net", netAuth, pdfAtt(file, file)))
		e.poll()
	}
	file := func(names ...string) {
		for _, name := range names {
			id := e.n(`SELECT id FROM held_mail WHERE attachments LIKE '%' || ? || '%'`, name)
			if _, _, err := e.svc.AcceptHeld(context.Background(), int64(id), 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	set(false, "")
	hold("unproven.pdf")
	set(true, "")
	hold("proven.pdf")
	hold("before.pdf")
	if _, err := e.d.W.Exec(`UPDATE held_mail SET verified_from = NULL WHERE attachments LIKE '%before.pdf%'`); err != nil {
		t.Fatal(err)
	}
	set(false, "mx.example.com")
	file("unproven.pdf", "before.pdf")
	set(false, "")
	file("proven.pdf")
	const want = "before.pdf robin@example.net, proven.pdf robin@example.net, unproven.pdf "
	if got := e.text(`SELECT group_concat(filename || ' ' || verified_from, ', ') FROM (SELECT * FROM documents ORDER BY filename)`); got != want {
		t.Errorf("papers: %q, want %q", got, want)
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
