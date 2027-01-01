package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message"

	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/secrets"
	"github.com/rossetv/archive/internal/settings"
)

func (e *env) skipped() []Skipped {
	e.t.Helper()
	got, err := e.svc.RecentSkipped(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func TestForwardedMessageAttachmentsAreFiled(t *testing.T) {
	e := newEnv(t)
	inner := fmt.Sprintf("From: Sam <sam@example.net>\r\nTo: x@example.net\r\nSubject: Original\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=IN\r\n\r\n"+
		"--IN\r\nContent-Type: text/plain\r\n\r\nbody\r\n--IN\r\nContent-Type: application/pdf; name=\"bill.pdf\"\r\nContent-Disposition: attachment; filename=\"bill.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n--IN--\r\n",
		base64.StdEncoding.EncodeToString(pdf("fwd")))
	raw := "Authentication-Results: " + goodAuth + "\r\nFrom: Alex <alex@example.org>\r\nTo: " + acceptAddr + "\r\nSubject: Fwd\r\nMessage-ID: <fwd1@example.org>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=XX\r\n\r\n--XX\r\nContent-Type: text/plain\r\n\r\nsee attached\r\n" +
		"--XX\r\nContent-Type: message/rfc822\r\nContent-Disposition: attachment\r\n\r\n" + inner + "\r\n--XX--\r\n"
	e.deliver([]byte(raw))
	e.poll()
	if e.n(`SELECT count(*) FROM documents WHERE filename = 'bill.pdf'`) != 1 {
		t.Fatal("the attachment of the forwarded message was not filed")
	}
}

func TestUnsupportedAttachmentIsListedAsSkipped(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("alex@example.org", acceptAddr, "u1@example.org", goodAuth,
		att{name: "notes.zip", mime: "application/zip", body: []byte("PK\x03\x04 nothing")},
		att{name: "a.pdf", mime: "application/pdf", body: pdf("u1")}))
	e.poll()
	got := e.skipped()
	if len(got) != 1 || !strings.Contains(got[0].Outcome, "notes.zip") || got[0].From != "alex@example.org" || got[0].Subject != "Water bill" {
		t.Fatalf("skipped = %+v", got)
	}
	e.poll() // the same message is not listed twice
	if len(e.skipped()) != 1 {
		t.Fatal("a repeat listed the attachment again")
	}
}

func TestHeldMailFullIsListedAsSkipped(t *testing.T) {
	e := newEnv(t)
	for i := range limits.HeldMailMaxCount {
		if _, err := e.d.W.Exec(`INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at) VALUES ('x@example.net', 1, ?, 1, ?)`,
			strings.Repeat("a", 64), e.svc.Now().Add(time.Hour).Unix()+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	e.deliver(msg("stranger@example.net", acceptAddr, "f1@example.net", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("f1")}))
	e.poll()
	got := e.skipped()
	if len(got) != 1 || got[0].From != "stranger@example.net" || !strings.Contains(got[0].Outcome, "full") {
		t.Fatalf("skipped = %+v", got)
	}
}

func TestSkippedListKeepsAWeekAndTwenty(t *testing.T) {
	e := newEnv(t)
	now := e.svc.Now()
	for i := range 25 {
		e.svc.noteSkippedFrom(context.Background(), fmt.Sprint("r", i), "a@example.net", "s", "x")
		_, _ = e.d.W.Exec(`UPDATE mail_skipped SET at = ? WHERE ref = ?`, now.Add(-time.Duration(i)*time.Minute).Unix(), fmt.Sprint("r", i))
	}
	e.svc.noteSkippedFrom(context.Background(), "old", "a@example.net", "s", "x")
	_, _ = e.d.W.Exec(`UPDATE mail_skipped SET at = ? WHERE ref = 'old'`, now.Add(-8*24*time.Hour).Unix())
	if got := e.skipped(); len(got) != 20 || !got[0].At.After(got[19].At) {
		t.Fatalf("got %d entries, newest first = %v", len(got), len(got) > 0 && got[0].At.After(got[len(got)-1].At))
	}
}

func TestExpiredHeldMailIsListedAndLogged(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("stranger@example.net", acceptAddr, "x1@example.net", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("x1")}))
	e.poll()
	later := e.svc.Now().Add(limits.HeldMailTTL + time.Hour)
	e.svc.Now = func() time.Time { return later }
	if err := e.svc.PruneHeld(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.n(`SELECT count(*) FROM held_mail`) != 0 {
		t.Fatal("expired mail was kept")
	}
	if got := e.skipped(); len(got) != 1 || !strings.Contains(got[0].Outcome, "expired") || got[0].From != "stranger@example.net" {
		t.Fatalf("skipped = %+v", got)
	}
	if e.n(`SELECT count(*) FROM security_log WHERE kind = 'held_dropped' AND detail LIKE '%expired%'`) != 1 {
		t.Fatal("expiry was not written to the security log")
	}
}

func TestSenderWithoutUploadPermissionIsHeld(t *testing.T) {
	e := newEnv(t)
	if _, err := e.d.W.Exec(`UPDATE groups SET perms = ?`, int64(1)); err != nil { // view only
		t.Fatal(err)
	}
	e.deliver(msg("alex@example.org", acceptAddr, "p1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("p1")}))
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 0 || e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatal("mail of a user who cannot upload was filed")
	}
}

func TestAllowHeldFilesAndAllowsTheSender(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("stranger@example.net", acceptAddr, "a1@example.net", netAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("a1")}))
	e.poll()
	ctx := context.Background()
	held, _ := e.svc.ListHeld(ctx)
	if len(held) != 1 {
		t.Fatalf("held = %+v", held)
	}
	if a, err := e.svc.AllowHeld(ctx, held[0].ID, 2); err != nil || a.Documents != 1 {
		t.Fatalf("allow = %+v, %v", a, err)
	}
	if e.n(`SELECT count(*) FROM mail_senders WHERE address = 'stranger@example.net' AND user_id = 2`) != 1 || e.n(`SELECT count(*) FROM held_mail`) != 0 {
		t.Fatal("sender not allowed or message still held")
	}
	e.deliver(msg("stranger@example.net", acceptAddr, "a2@example.net", "mx.example.com; dmarc=pass header.from=example.net", att{name: "y.pdf", mime: "application/pdf", body: pdf("a2")}))
	e.poll()
	if e.n(`SELECT count(*) FROM documents WHERE owner_id = 2`) != 2 || e.n(`SELECT count(*) FROM held_mail`) != 0 {
		t.Fatal("later mail from an allowed sender was held")
	}
}

func TestAllowingAForgedWildcardSenderDoesNotAllowItsDomain(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("*@example.net", acceptAddr, "f1@example.net", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("f1")}))
	e.poll()
	ctx := context.Background()
	held, _ := e.svc.ListHeld(ctx)
	if len(held) != 1 {
		t.Fatalf("held = %+v", held)
	}
	if a, err := e.svc.AllowHeld(ctx, held[0].ID, 2); !errors.Is(err, ErrCannotAllow) || held[0].CanAllow {
		t.Fatalf("allow = %+v, %v, can_allow %v", a, err, held[0].CanAllow)
	}
	if e.n(`SELECT count(*) FROM mail_senders WHERE address LIKE '*%'`) != 0 {
		t.Fatal("a whole domain was allowed from one message")
	}
}

func TestAllowHeldRefusesAUserWhoCannotUpload(t *testing.T) {
	e := newEnv(t)
	e.deliver(msg("stranger@example.net", acceptAddr, "n1@example.net", goodAuth, att{name: "x.pdf", mime: "application/pdf", body: pdf("n1")}))
	e.poll()
	if _, err := e.d.W.Exec(`UPDATE groups SET perms = 1`); err != nil {
		t.Fatal(err)
	}
	held, _ := e.svc.ListHeld(context.Background())
	if _, err := e.svc.AllowHeld(context.Background(), held[0].ID, 2); err == nil {
		t.Fatal("allowed for a user who cannot upload")
	}
	if e.n(`SELECT count(*) FROM mail_senders WHERE address = 'stranger@example.net'`) != 0 || e.n(`SELECT count(*) FROM held_mail`) != 1 {
		t.Fatal("a failed allow changed the allow-list or the held list")
	}
}

func TestStatusIsNotOKBeforeACheckAndRecordsFailures(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	st, err := e.svc.Status(ctx)
	if err != nil || st.State == "ok" || !st.CheckedAt.IsZero() {
		t.Fatalf("before any check: %+v, %v", st, err)
	}
	e.poll()
	if st, _ = e.svc.Status(ctx); st.State != "ok" || st.CheckedAt.IsZero() {
		t.Fatalf("after a good check: %+v", st)
	}
	if err := e.svc.Secrets.Remove(ctx, secrets.MailPassword); err != nil {
		t.Fatal(err)
	}
	e.svc.checked = time.Time{}
	if err := e.svc.Poll(ctx); err == nil {
		t.Fatal("poll without a password succeeded")
	}
	if st, _ = e.svc.Status(ctx); st.State != "error" || st.CheckedAt.IsZero() {
		t.Fatalf("after a failed check: %+v", st)
	}
}

func TestTestAnswersFriendlyMessages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.svc.Test(ctx); err != nil {
		t.Fatalf("good test: %v", err)
	}
	if err := e.svc.Secrets.Set(ctx, secrets.MailPassword, mailHost(e), "wrong"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Test(ctx); err == nil || !strings.Contains(err.Error(), "refused the login") || strings.Contains(err.Error(), "login:") {
		t.Fatalf("wrong password: %v", err)
	}
	if err := e.svc.Secrets.Remove(ctx, secrets.MailPassword); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Test(ctx); err == nil || err.Error() != "Enter the mail password again." {
		t.Fatalf("no password: %v", err)
	}
}

func mailHost(e *env) string {
	h, _, _ := strings.Cut(e.addr, ":")
	return h
}

func TestSkippedOutcomesAreListedForAnAdmin(t *testing.T) {
	ctx := context.Background()
	c := func(e *env) (*imapclient.Client, uint32) {
		cl := e.client()
		sel, err := cl.Select("INBOX", nil).Wait()
		if err != nil {
			t.Fatal(err)
		}
		return cl, sel.UIDValidity
	}
	cfg := func(e *env) settings.Mail {
		m, _ := e.svc.Settings.Mail(ctx)
		return m
	}
	// decide is what work calls for each message; noteOutcome is what it does with the answer.
	run := func(e *env, raw []byte, size int64) {
		e.deliver(raw)
		cl, uv := c(e)
		out, _, err := e.svc.decide(ctx, imapInbox(cl, cfg(e), uv, nil), size, 1)
		if err != nil {
			t.Fatal(err)
		}
		hdr, _ := readEntity(raw)
		e.svc.noteOutcome(ctx, "1/1", hdr.Header, out)
	}
	t.Run("a message over the size limit", func(t *testing.T) {
		e := newEnv(t)
		run(e, msg("alex@example.org", acceptAddr, "l1@example.org", goodAuth, att{name: "a.pdf", mime: "application/pdf", body: pdf("l1")}), limits.MaxUploadBytes+1)
		if got := e.skipped(); len(got) != 1 || got[0].Outcome != "Message too large (over 100 MB)" || got[0].From != "alex@example.org" {
			t.Fatalf("skipped = %+v", got)
		}
	})
	t.Run("a message that cannot be read", func(t *testing.T) {
		// The in-memory server will not store a malformed message, so only the listing is checked.
		e := newEnv(t)
		e.svc.noteOutcome(ctx, "1/1", message.Header{}, "skipped: unreadable message")
		if got := e.skipped(); len(got) != 1 || got[0].Outcome != "Message could not be read" {
			t.Fatalf("skipped = %+v", got)
		}
	})
	t.Run("a stranger's message too large to hold", func(t *testing.T) {
		e := newEnv(t)
		e.deliver(msg("stranger@example.net", acceptAddr, "h1@example.net", goodAuth,
			att{name: "a.pdf", mime: "application/pdf", body: append(pdf("h1"), make([]byte, limits.HeldMailMaxBytes)...)}))
		e.poll()
		got := e.skipped()
		if len(got) != 1 || got[0].From != "stranger@example.net" || !strings.Contains(got[0].Outcome, "too large to hold") {
			t.Fatalf("skipped = %+v", got)
		}
		if e.n(`SELECT count(*) FROM held_mail`) != 0 {
			t.Fatal("the oversize message was held")
		}
	})
}

func TestAnAttachmentOverTheFileLimitIsListedAndTheRestIsFiled(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	big := append(pdf("big"), make([]byte, limits.MaxUploadBytes)...)
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: Alex <alex@example.org>\r\nTo: %s\r\nSubject: Water bill\r\nMessage-ID: <big1@example.org>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=XX\r\n\r\n", acceptAddr)
	b.WriteString("--XX\r\nContent-Type: application/pdf; name=\"big.pdf\"\r\nContent-Disposition: attachment; filename=\"big.pdf\"\r\nContent-Transfer-Encoding: binary\r\n\r\n")
	b.Write(big)
	fmt.Fprintf(&b, "\r\n--XX\r\nContent-Type: application/pdf; name=\"ok.pdf\"\r\nContent-Disposition: attachment; filename=\"ok.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n--XX--\r\n",
		base64.StdEncoding.EncodeToString(pdf("ok")))
	p, err := e.svc.principal(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	entity, err := readEntity(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	_, listed, err := e.svc.file(ctx, p, entity, settings.Mail{AcceptAddresses: []string{acceptAddr}}, proof{}, "1/1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0] != (letter.File{Name: "big.pdf", Was: letter.Size}) {
		t.Errorf("files = %+v", listed)
	}
	got := e.skipped()
	if len(got) != 1 || !strings.Contains(got[0].Outcome, "Attachment too large") || !strings.Contains(got[0].Outcome, "big.pdf") {
		t.Fatalf("skipped = %+v", got)
	}
	if e.n(`SELECT count(*) FROM documents WHERE filename = 'ok.pdf'`) != 1 {
		t.Fatal("the other attachment was not filed")
	}
}

func TestMailForAnotherAddressIsNotCountedAsReadToday(t *testing.T) {
	e := newEnv(t)
	// A substring match for the server's search, but not the accepted address.
	e.deliver(msg("alex@example.org", "x"+acceptAddr, "c1@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	e.deliver(msg("alex@example.org", acceptAddr, "c2@example.org", goodAuth, pdfAtt("b.pdf", "b")))
	e.poll()
	if st, err := e.svc.Status(context.Background()); err != nil || st.MessagesToday != 1 {
		t.Fatalf("read today = %d, %v", st.MessagesToday, err)
	}
}
