package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/settings"
)

// scanned is a message from from as Amazon saves it, with its virus verdict.
func scanned(from, virus, message string) []byte {
	return fakes.AmazonMail(from, acceptAddr, fakes.Verdict{Result: fakes.Pass, Virus: virus}, []byte(message))
}

// nothingTaken fails unless the check left no document, no held mail and no
// stored message, and took the message out of the bucket.
func (e *env) nothingTaken(t *testing.T, s3 *amazon, raw []byte) {
	t.Helper()
	if d, h := e.n(`SELECT count(*) FROM documents`), e.n(`SELECT count(*) FROM held_mail`); d != 0 || h != 0 || e.stored(raw) {
		t.Errorf("%d documents, %d held, stored %v", d, h, e.stored(raw))
	}
	if len(s3.Names()) != 0 {
		t.Errorf("left in the bucket: %v", s3.Names())
	}
	if got := e.outcomes(); len(got) != 1 || !strings.Contains(got[0], "found a virus") {
		t.Errorf("shown: %q", got)
	}
}

func TestAVirusFromAListedSenderIsRefusedAndTheOwnerTold(t *testing.T) {
	t.Parallel()
	e, s3 := newSESEnv(t)
	e.confirmations()
	raw := scanned("alex@example.org", "FAIL", plain("alex@example.org", "v@example.org", pdfAtt("a.pdf", "a"), pdfAtt("b.pdf", "b")))
	s3.Put("inbox/v", raw)
	e.poll()
	e.poll()
	e.nothingTaken(t, s3, raw)
	want := []letter.File{{Name: "a.pdf", Was: letter.Virus}, {Name: "b.pdf", Was: letter.Virus}}
	if n := e.n(`SELECT count(*) FROM confirmations WHERE user_id = 1 AND subject = 'Water bill'`); n != 1 {
		t.Fatalf("%d letters", n)
	}
	if told := e.toldOf(t); !slices.Equal(told, want) {
		t.Errorf("told of %+v", told)
	}
	// The same message saved again is not told of again.
	s3.Put("inbox/again", raw)
	e.poll()
	if n := e.n(`SELECT count(*) FROM confirmations`); n != 1 || len(s3.Names()) != 0 {
		t.Errorf("%d letters, left %v", n, s3.Names())
	}
}

func TestAVirusNobodyIsToldOfIsStillShown(t *testing.T) {
	t.Parallel()
	bill := func(from string) string { return plain(from, "v@example.net", pdfAtt("a.pdf", "a")) }
	for name, raw := range map[string][]byte{
		"a stranger": scanned("sam@example.net", "FAIL", bill("sam@example.net")),
		"a forged listed sender": fakes.AmazonMail("alex@example.org", acceptAddr, fakes.Verdict{Result: fakes.Fail, Virus: "FAIL"},
			[]byte(bill("alex@example.org"))),
		"an automatic reply": scanned("alex@example.org", "FAIL", "Auto-Submitted: auto-replied\r\n"+bill("alex@example.org")),
		"a bounce": bytes.Replace(scanned("alex@example.org", "FAIL", bill("alex@example.org")),
			[]byte("Return-Path: <alex@example.org>"), []byte("Return-Path: <>"), 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			e.confirmations()
			s3.Put("inbox/v", raw)
			e.poll()
			e.nothingTaken(t, s3, raw)
			if n := e.n(`SELECT count(*) FROM confirmations`); n != 0 {
				t.Errorf("%d letters", n)
			}
		})
	}
}

func TestAVirusInAMessageTooLargeToFileIsRefused(t *testing.T) {
	t.Parallel()
	e, s3 := newSESEnv(t)
	e.confirmations()
	raw := scanned("alex@example.org", "FAIL", plain("alex@example.org", "v@example.org", pdfAtt("a.pdf", "a")))
	raw = append(raw, bytes.Repeat([]byte("x"), limits.MaxUploadBytes)...)
	s3.Put("inbox/v", raw)
	e.poll()
	if len(s3.Names()) != 0 || e.n(`SELECT count(*) FROM confirmations`) != 1 {
		t.Fatalf("left %v", s3.Names())
	}
	// Only the head was read, so no names are given.
	if told := e.toldOf(t); !slices.Equal(told, []letter.File{{Was: letter.Virus}}) {
		t.Errorf("told of %+v", told)
	}
}

func TestAVirusThatKeptFailingIsNotHeld(t *testing.T) {
	t.Parallel()
	e, s3 := newSESEnv(t)
	raw := scanned("sam@example.net", "FAIL", plain("sam@example.net", "v@example.net", pdfAtt("a.pdf", "a")))
	s3.Put("inbox/v", raw)
	e.giveUpOn(t)
	e.nothingTaken(t, s3, raw)
}

// giveUpOn gives up on the one message in the bucket, as after a day of failing.
func (e *env) giveUpOn(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	in, _, err := e.svc.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.close() }()
	uids, err := in.list(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.attempt(ctx, in.box, in.uv, uids[0], errors.New("no"))
	if err := e.svc.giveUp(ctx, in, uids[0], headerOf(nil)); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyAmazonsVirusVerdictCounts(t *testing.T) {
	t.Parallel()
	bill := plain("alex@example.org", "v@example.org", pdfAtt("a.pdf", "a"))
	for name, tc := range map[string]struct {
		raw   []byte
		filed int
	}{
		"typed by the sender":   {scanned("alex@example.org", "PASS", "X-SES-Virus-Verdict: FAIL\r\n"+bill), 1},
		"passed by the sender":  {scanned("alex@example.org", "FAIL", "X-SES-Virus-Verdict: PASS\r\n"+bill), 0},
		"no scan asked for":     {scanned("alex@example.org", "DISABLED", bill), 1},
		"no line":               {bytes.Replace(scanned("alex@example.org", "PASS", bill), []byte("X-SES-Virus-Verdict: PASS\r\n"), nil, 1), 1},
		"a word nobody defined": {scanned("alex@example.org", "MAYBE", bill), 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			s3.Put("inbox/v", tc.raw)
			e.poll()
			if n := e.n(`SELECT count(*) FROM documents`); n != tc.filed {
				t.Errorf("%d documents, want %d", n, tc.filed)
			}
		})
	}
}

func TestAMailboxHasNoVirusVerdict(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.deliver(append([]byte("X-SES-Virus-Verdict: FAIL\r\nX-SES-RECEIPT: a\r\n"), msg("alex@example.org", acceptAddr, "v@example.org", goodAuth, pdfAtt("a.pdf", "a"))...))
	e.poll()
	if n := e.n(`SELECT count(*) FROM documents`); n != 1 {
		t.Errorf("%d documents", n)
	}
}

func TestMailTheVirusCheckCouldNotTellAboutWaitsForTheUser(t *testing.T) {
	t.Parallel()
	for _, verdict := range []string{"GRAY", "PROCESSING_FAILED"} {
		t.Run(verdict, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			e, s3 := newSESEnv(t)
			e.confirmations()
			s3.Put("inbox/v", scanned("alex@example.org", verdict, plain("alex@example.org", "v@example.org", pdfAtt("a.pdf", "a"))))
			e.poll()
			held, err := e.svc.ListHeld(ctx)
			if err != nil || len(held) != 1 || held[0].Reason != reasonUnscanned || !held[0].CanAllow {
				t.Fatalf("held = %+v, %v", held, err)
			}
			if e.n(`SELECT count(*) FROM documents`) != 0 || e.n(`SELECT count(*) FROM confirmations`) != 0 {
				t.Fatal("filed or told of")
			}
			if n, kept, err := e.svc.AcceptHeld(ctx, held[0].ID, 1); err != nil || n != 1 || kept {
				t.Errorf("accept = %d, %v, %v", n, kept, err)
			}
		})
	}
}

// Allowing a sender files their other held mail, but not what the virus check
// did not pass.
func TestAllowingASenderLeavesWhatTheVirusCheckDidNotPass(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, s3 := newSESEnv(t)
	from := "sam@example.net"
	s3.Put("inbox/1", scanned(from, "PASS", plain(from, "1@example.net", pdfAtt("a.pdf", "a"))))
	e.poll()
	s3.Put("inbox/2", scanned(from, "GRAY", plain(from, "2@example.net", pdfAtt("b.pdf", "b"))))
	e.poll()
	held, err := e.svc.ListHeld(ctx)
	if err != nil || len(held) != 2 {
		t.Fatalf("held = %+v, %v", held, err)
	}
	clean := held[slices.IndexFunc(held, func(h Held) bool { return h.Reason == reasonUnknown })]
	a, err := e.svc.AllowHeld(ctx, clean.ID, 1)
	if err != nil || a.Documents != 1 || a.Kept != 1 {
		t.Fatalf("allowed = %+v, %v", a, err)
	}
}

// holdAsOld holds raw as a version that did not read the virus verdict did.
func (e *env) holdAsOld(t *testing.T, s3 *amazon, key, reason string, raw []byte) int64 {
	t.Helper()
	ctx := context.Background()
	s3.Put(key, raw)
	in, _, err := e.svc.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.close() }()
	m, err := readEntity(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.hold(ctx, raw, fromAddress(m.Header), m, reason, in, objectUID(key)); err != nil {
		t.Fatal(err)
	}
	return int64(e.n(`SELECT max(id) FROM held_mail`))
}

// Mail held before the verdict was read may hold a virus.
func TestAHeldVirusIsNeitherShownNorFiledNorItsSenderAllowed(t *testing.T) {
	t.Parallel()
	const from = "sam@example.net"
	bill := func(id string) string { return plain(from, id+"@example.net", pdfAtt(id+".pdf", id)) }
	for name, tc := range map[string]struct {
		result, held string
		check        bool
	}{
		"passed the sender check": {fakes.Pass, reasonUnknown, true},
		"failed the sender check": {fakes.Fail, reasonAuth, true},
		"no sender check":         {fakes.Pass, reasonUnknown, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			e, s3 := newSESEnv(t)
			e.save(func(c *settings.Mail) { c.RequireAuthenticated = tc.check })
			id := e.holdAsOld(t, s3, "inbox/v", tc.held,
				fakes.AmazonMail(from, acceptAddr, fakes.Verdict{Result: tc.result, Virus: "FAIL"}, []byte(bill("v"))))
			other := e.holdAsOld(t, s3, "inbox/c", reasonUnknown, scanned(from, "PASS", bill("c")))

			held, err := e.svc.ListHeld(ctx)
			if err != nil || len(held) != 2 {
				t.Fatalf("held = %+v, %v", held, err)
			}
			for _, h := range held {
				if h.ID == id && (h.Reason != reasonVirus || h.CanAllow) || h.ID == other && h.Reason == reasonVirus {
					t.Errorf("listed as %+v", h)
				}
			}
			if _, _, err := e.svc.HeldText(ctx, id); !errors.Is(err, ErrNotFound) {
				t.Errorf("words: %v", err)
			}
			if _, err := e.svc.HeldAttachment(ctx, id, 0); !errors.Is(err, ErrNotFound) {
				t.Errorf("attachment: %v", err)
			}
			if _, err := e.svc.AllowHeld(ctx, id, 1); !errors.Is(err, ErrInfected) {
				t.Errorf("allow: %v", err)
			}
			if n := e.n(`SELECT count(*) FROM mail_senders WHERE address = ?`, from); n != 0 {
				t.Error("the sender is on the list")
			}
			if n, kept, err := e.svc.AcceptHeld(ctx, id, 1); err != nil || n != 0 || !kept {
				t.Errorf("accept = %d, %v, %v", n, kept, err)
			}
			if e.n(`SELECT count(*) FROM documents`) != 0 || e.n(`SELECT count(*) FROM held_mail`) != 2 {
				t.Error("something was filed")
			}
			// The clean one beside it opens as before.
			if _, _, err := e.svc.HeldText(ctx, other); err != nil {
				t.Errorf("the clean one's words: %v", err)
			}
		})
	}
}

// Mail held before the verdict was read may be what the virus check could not
// tell about.
func TestOldHeldMailTheVirusCheckCouldNotTellAboutSaysSo(t *testing.T) {
	t.Parallel()
	const from = "sam@example.net"
	for name, tc := range map[string]struct {
		held, want string
		check      bool
	}{
		"a stranger's":       {reasonUnknown, reasonUnscanned, true},
		"no sender check":    {reasonUnknown, reasonUnscanned, false},
		"one that failed":    {reasonFailed, reasonUnscanned, true},
		"nothing to file in": {reasonNoDocument, reasonNoDocument, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			e.save(func(c *settings.Mail) { c.RequireAuthenticated = tc.check })
			e.holdAsOld(t, s3, "inbox/v", tc.held, scanned(from, "GRAY", plain(from, "v@example.net", pdfAtt("a.pdf", "a"))))
			held, err := e.svc.ListHeld(context.Background())
			if err != nil || len(held) != 1 || held[0].Reason != tc.want {
				t.Errorf("held = %+v, %v", held, err)
			}
		})
	}
}

// Anyone can write a listed sender's domain in a From, and so use up its share.
func TestAFullShareDoesNotKeepOutAListedSenderWhoPassed(t *testing.T) {
	t.Parallel()
	fill := func(e *env) {
		for i := range limits.HeldMailDomainMaxCount {
			if _, err := e.d.W.Exec(`INSERT INTO held_mail (from_addr, received_at, blob_sha256, size, expires_at) VALUES ('x@example.org', 1, ?, 1, ?)`,
				fmt.Sprintf("%064d", i), e.svc.Now().Add(time.Hour).Unix()); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	for name, tc := range map[string]struct {
		from, result, virus string
		held                int
		note                string
	}{
		"listed, unsure":           {"alex@example.org", fakes.Pass, "GRAY", 1, ""},
		"listed, forged":           {"alex@example.org", fakes.Fail, "PASS", 0, "share of held mail for this sender’s domain is full"},
		"a stranger at the domain": {"sam@example.org", fakes.Pass, "PASS", 0, "domain has used up its share"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			fill(e)
			s3.Put("inbox/s", fakes.AmazonMail(tc.from, acceptAddr, fakes.Verdict{Result: tc.result, Virus: tc.virus},
				[]byte(plain(tc.from, "s@example.org", pdfAtt("a.pdf", "a")))))
			e.poll()
			if n := e.n(`SELECT count(*) FROM held_mail`) - limits.HeldMailDomainMaxCount; n != tc.held {
				t.Errorf("%d held", n)
			}
			got := strings.Join(e.outcomes(), "\n")
			if !strings.Contains(got, tc.note) || tc.note == "" && got != "" || strings.Contains(got, "held mail is full") {
				t.Errorf("notes = %q", got)
			}
		})
	}
}

// broken puts a line no header may hold below Amazon's block.
func broken(t *testing.T, raw []byte) []byte {
	t.Helper()
	out := bytes.Replace(raw, []byte("\r\nFrom: "), []byte("\r\nno colon here\r\nFrom: "), 1)
	if _, err := readEntity(out); err == nil {
		t.Fatal("the header can still be read")
	}
	return out
}

func TestAVirusBelowAHeaderThatCannotBeReadIsRefused(t *testing.T) {
	t.Parallel()
	raw := func(t *testing.T, virus string) []byte {
		return broken(t, scanned("alex@example.org", virus, plain("alex@example.org", "v@example.org", pdfAtt("a.pdf", "a"))))
	}
	check := func(t *testing.T, e *env, s3 *amazon, raw []byte) {
		e.nothingTaken(t, s3, raw)
		if n := e.n(`SELECT count(*) FROM confirmations`); n != 0 {
			t.Errorf("%d letters with no sender to read", n)
		}
	}
	t.Run("read", func(t *testing.T) {
		t.Parallel()
		e, s3 := newSESEnv(t)
		e.confirmations()
		m := raw(t, "FAIL")
		s3.Put("inbox/v", m)
		e.poll()
		check(t, e, s3, m)
	})
	t.Run("too large", func(t *testing.T) {
		t.Parallel()
		e, s3 := newSESEnv(t)
		m := append(raw(t, "FAIL"), bytes.Repeat([]byte("x"), limits.MaxUploadBytes)...)
		s3.Put("inbox/v", m)
		e.poll()
		if len(s3.Names()) != 0 {
			t.Errorf("left %v", s3.Names())
		}
	})
	t.Run("kept failing", func(t *testing.T) {
		t.Parallel()
		e, s3 := newSESEnv(t)
		m := raw(t, "FAIL")
		s3.Put("inbox/v", m)
		e.giveUpOn(t)
		check(t, e, s3, m)
	})
	t.Run("put away", func(t *testing.T) {
		t.Parallel()
		e, s3 := newSESEnv(t)
		m := raw(t, "FAIL")
		s3.Put("inbox/v", m)
		e.triedTwice(t, "inbox/v")
		e.poll()
		check(t, e, s3, m)
	})
	t.Run("no virus", func(t *testing.T) {
		t.Parallel()
		e, s3 := newSESEnv(t)
		s3.Put("inbox/v", raw(t, "PASS"))
		e.poll()
		if len(s3.Names()) != 1 {
			t.Error("an unreadable message left the bucket")
		}
	})
}

// triedTwice marks the object as one two checks did not outlive.
func (e *env) triedTwice(t *testing.T, key string) {
	t.Helper()
	in, _, err := e.svc.connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.close() }()
	if _, err := e.d.W.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`,
		"mail.trying/"+messageRef(in.box, in.uv, objectUID(key)), maxTries); err != nil {
		t.Fatal(err)
	}
}

func TestAVirusPutAwayUnopenedIsRefused(t *testing.T) {
	t.Parallel()
	e, s3 := newSESEnv(t)
	e.confirmations()
	raw := scanned("alex@example.org", "FAIL", plain("alex@example.org", "v@example.org", pdfAtt("a.pdf", "a")))
	s3.Put("inbox/v", raw)
	e.triedTwice(t, "inbox/v")
	e.poll()
	e.poll()
	e.nothingTaken(t, s3, raw)
	if n := e.n(`SELECT count(*) FROM confirmations`); n != 1 {
		t.Fatalf("%d letters", n)
	}
	// No part of it was read, so no names are given.
	if told := e.toldOf(t); !slices.Equal(told, []letter.File{{Was: letter.Virus}}) {
		t.Errorf("told of %+v", told)
	}
}
