package test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/devtools/fakes"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/pdf/pdftest"
	"github.com/rossetv/archive/internal/settings"
)

// Made-up papers: each is its own file, filed by its own words.
var (
	january  = pdftest.Locked("heron", "Payslip from Acme Ltd for January 2026.", "Deductions for January 2026.")
	february = pdftest.Locked("heron", "Payslip from Acme Ltd for February 2026.")
	march    = pdftest.Locked("heron", "Payslip from Acme Ltd for March 2026.")
	current  = pdftest.Locked("tide", "Current account statement from Harbour Bank, spring 2026.")
	savings  = pdftest.Locked("tide", "Savings account statement from Harbour Bank, autumn 2025.")
)

// lockedRig is an archive with Alex signed in, whose AI tells the papers apart.
func lockedRig(t *testing.T) (*rig, person, *client) {
	t.Helper()
	r := newRig(t)
	alex := r.person("Alex", "alex@example.com", admin, true)
	heading := regexp.MustCompile(`(Payslip|statement) from [^.]*`)
	r.ai.set(func() {
		r.ai.filing = func(input string) map[string]any {
			f := defaultFiling()
			if words := heading.FindString(input); words != "" {
				f["title"] = words
				f["sender"] = "Acme Ltd"
				if strings.HasPrefix(words, "statement") {
					f["sender"] = "Harbour Bank"
				}
			}
			return f
		}
	})
	return r, alex, r.signedIn(alex)
}

// add uploads one file and waits until Archive is done with it.
func (c *client) add(t *testing.T, name string, data []byte) api.DocumentResponse {
	t.Helper()
	return c.settled(t, c.upload(t, map[string][]byte{name: data})[0])
}

func wantLocked(t *testing.T, d api.DocumentResponse) {
	t.Helper()
	if d.Status != "needs" || d.Cause != "locked" {
		t.Errorf("%s is %s (%s), want it locked", d.File.Name, d.Status, d.Cause)
	}
}

func wantFiled(t *testing.T, d api.DocumentResponse) {
	t.Helper()
	if d.Status != "ready" || d.Sender == nil {
		t.Errorf("%s is %s (%s), want it read and filed", d.File.Name, d.Status, d.Cause)
	}
}

// unlock types password on the paper, and waits for the try to end.
func (c *client) unlock(t *testing.T, id int64, password string) api.UnlockResponse {
	t.Helper()
	var out api.UnlockResponse
	c.send("POST", "/api/documents/"+itoa(id)+"/unlock", api.UnlockRequest{Password: password}).want(t, 200).into(t, &out)
	for out.Try != "" {
		next := api.UnlockResponse{}
		c.get("/api/unlocks/"+out.Try).want(t, 200).into(t, &next)
		out = next
	}
	return out
}

func wantUnlock(t *testing.T, got api.UnlockResponse, unlocked bool, opened []int64, left int) {
	t.Helper()
	slices.Sort(got.Opened)
	if got.Unlocked != unlocked || !slices.Equal(got.Opened, opened) || got.Left != left || got.Stuck != 0 {
		t.Errorf("answer %+v, want unlocked %v, opened %v, left %d", got, unlocked, opened, left)
	}
}

func (c *client) passwords(t *testing.T) []api.PDFPassword {
	t.Helper()
	var out api.PDFPasswordsResponse
	c.get("/api/me/pdf-passwords").want(t, 200).into(t, &out)
	return out.Passwords
}

// lockedWaiting are the papers that need a look for their password, oldest first.
func (c *client) lockedWaiting(t *testing.T) []int64 {
	t.Helper()
	ids := []int64{}
	for _, d := range c.documents(t, "?status=needs").Documents {
		if d.Cause == "locked" {
			ids = append(ids, d.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

func (c *client) download(t *testing.T, id int64) []byte {
	t.Helper()
	return c.get("/api/documents/"+itoa(id)+"/download").want(t, 200).Body
}

// wantSameFile checks that the paper still has the very file that was added.
func wantSameFile(t *testing.T, c *client, id int64, added []byte) {
	t.Helper()
	if !bytes.Equal(c.download(t, id), added) {
		t.Errorf("paper %d no longer has the file that was added", id)
	}
}

func TestUnlockTwoPasswordsClearAPileOfPapers(t *testing.T) {
	t.Parallel()
	_, _, web := lockedRig(t)
	var ids []int64
	for i, data := range [][]byte{january, february, march, current, savings} {
		d := web.add(t, "paper-"+itoa(int64(i))+".pdf", data)
		wantLocked(t, d)
		ids = append(ids, d.ID)
	}
	if got := web.lockedWaiting(t); !slices.Equal(got, ids) {
		t.Errorf("locked papers waiting = %v, want %v", got, ids)
	}

	wantUnlock(t, web.unlock(t, ids[0], "heron"), true, ids[:3], 2)
	for _, id := range ids[:3] {
		wantFiled(t, web.settled(t, id))
	}
	if got := web.lockedWaiting(t); !slices.Equal(got, ids[3:]) {
		t.Errorf("locked papers still waiting = %v, want %v", got, ids[3:])
	}
	wantUnlock(t, web.unlock(t, ids[3], "tide"), true, ids[3:], 0)
	for _, id := range ids[3:] {
		wantFiled(t, web.settled(t, id))
	}
}

func TestUnlockWithAWrongPasswordChangesNothing(t *testing.T) {
	t.Parallel()
	_, _, web := lockedRig(t)
	a := web.add(t, "january.pdf", january)
	b := web.add(t, "current.pdf", current)

	wantUnlock(t, web.unlock(t, a.ID, "crane"), false, []int64{}, 2)
	wantLocked(t, web.document(t, a.ID))
	wantLocked(t, web.document(t, b.ID))
	wantSameFile(t, web, a.ID, january)
	wantSameFile(t, web, b.ID, current)
	if list := web.passwords(t); len(list) != 0 {
		t.Errorf("a password that opened nothing is remembered: %+v", list)
	}
}

func TestUnlockOpensTheOthersWhenThePasswordIsNotThisPapers(t *testing.T) {
	t.Parallel()
	_, _, web := lockedRig(t)
	slip := web.add(t, "january.pdf", january)
	a := web.add(t, "current.pdf", current)
	b := web.add(t, "savings.pdf", savings)

	wantUnlock(t, web.unlock(t, slip.ID, "tide"), false, []int64{a.ID, b.ID}, 1)
	wantFiled(t, web.settled(t, a.ID))
	wantFiled(t, web.settled(t, b.ID))
	wantLocked(t, web.document(t, slip.ID))
}

func TestUnlockedPasswordOpensTheNextUpload(t *testing.T) {
	t.Parallel()
	_, _, web := lockedRig(t)
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)

	wantFiled(t, web.add(t, "february.pdf", february))
	if list := web.passwords(t); len(list) != 1 || list[0].Opened != 2 || list[0].From != "Acme Ltd" {
		t.Errorf("remembered passwords = %+v", list)
	}
}

// emailed delivers one attachment and returns the paper it became.
func (r *rig) emailed(t *testing.T, web *client, m *mailbox, raw []byte) api.DocumentResponse {
	t.Helper()
	before := map[int64]bool{}
	for _, d := range web.documents(t, "").Documents {
		before[d.ID] = true
	}
	m.deliver(raw)
	must(t, r.app.Mail.Poll(context.Background()))
	for _, d := range web.documents(t, "").Documents {
		if !before[d.ID] {
			return web.settled(t, d.ID)
		}
	}
	t.Fatal("the mail made no paper")
	return api.DocumentResponse{}
}

func TestUnlockedPasswordOpensTheNextEmailedFile(t *testing.T) {
	t.Parallel()
	r, alex, web := lockedRig(t)
	mb := newMailbox(t)
	r.connectMailbox(t, web, mb, map[string]int64{"alex@example.org": alex.ID})
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)

	d := r.emailed(t, web, mb, forward("alex@example.org", archiveAddr, "slip-1@example.org", "Fwd: your payslip", map[string][]byte{"february.pdf": february}))
	wantFiled(t, d)
}

func TestUnlockedPasswordLeavesAPaperWithAnotherPasswordLocked(t *testing.T) {
	t.Parallel()
	_, _, web := lockedRig(t)
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)

	d := web.add(t, "current.pdf", current)
	wantLocked(t, d)
	wantSameFile(t, web, d.ID, current)
}

func TestUnlockPasswordOfOnePersonOpensNothingAnotherAdds(t *testing.T) {
	t.Parallel()
	r, _, web := lockedRig(t)
	sam := r.signedIn(r.person("Sam", "sam@example.com", everyday, true))
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)

	d := sam.add(t, "february.pdf", february)
	wantLocked(t, d)
	wantSameFile(t, sam, d.ID, february)
}

func TestUnlockIsForThoseWhoMayEditAndOnlyOnWhatTheySee(t *testing.T) {
	t.Parallel()
	r, _, web := lockedRig(t)
	hh := household(t, web)
	alexOnly := r.collection("Alex's papers")
	robin := r.signedIn(r.person("Robin", "robin@example.com", authz.View|authz.Download|authz.Upload, true))
	sam := r.signedIn(r.person("Sam", "sam@example.com", everyday, false, hh))

	hidden := web.add(t, "january.pdf", january)
	web.send("PATCH", "/api/documents/"+itoa(hidden.ID), api.PatchRequest{Collection: &alexOnly}).want(t, 200)

	seen := robin.add(t, "current.pdf", current)
	wantLocked(t, seen)
	if slices.Contains(seen.Actions, "edit") {
		t.Errorf("Robin is offered the field: actions %v", seen.Actions)
	}
	robin.send("POST", "/api/documents/"+itoa(seen.ID)+"/unlock", api.UnlockRequest{Password: "tide"}).want(t, 403)
	wantSameFile(t, robin, seen.ID, current)

	own := sam.add(t, "february.pdf", february)
	// Robin's is in the folder Sam sees, and Alex's is not.
	if got, want := sam.lockedWaiting(t), []int64{seen.ID, own.ID}; !slices.Equal(got, want) {
		t.Errorf("Sam has %v waiting locked, want %v", got, want)
	}
	sam.send("POST", "/api/documents/"+itoa(hidden.ID)+"/unlock", api.UnlockRequest{Password: "heron"}).want(t, 404)
	wantUnlock(t, sam.unlock(t, own.ID, "heron"), true, []int64{own.ID}, 1)
	wantLocked(t, web.document(t, hidden.ID))
	wantSameFile(t, web, hidden.ID, january)
}

// looks is what each page of data shows.
func (r *rig) looks(t *testing.T, data []byte, password string) []pdf.Look {
	t.Helper()
	path := filepath.Join(t.TempDir(), "paper.pdf")
	must(t, os.WriteFile(path, data, 0o600))
	looks, err := r.app.PDF.Looks(context.Background(), path, password)
	must(t, err)
	return looks
}

func TestUnlockedDownloadOpensWithoutAPasswordAndHasAllItsPages(t *testing.T) {
	t.Parallel()
	r, _, web := lockedRig(t)
	d := web.add(t, "january.pdf", january)
	web.unlock(t, d.ID, "heron")
	web.settled(t, d.ID)

	locked, got := r.looks(t, january, "heron"), r.looks(t, web.download(t, d.ID), "")
	if len(got) != 2 || !pdf.SameLooks(locked, got) {
		t.Errorf("the downloaded file has %d pages, or shows something else than the locked one", len(got))
	}
}

func TestUnlockedPapersStayWhenThePasswordIsRemoved(t *testing.T) {
	t.Parallel()
	_, _, web := lockedRig(t)
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)
	list := web.passwords(t)
	if len(list) != 1 {
		t.Fatalf("remembered passwords = %+v", list)
	}

	web.send("DELETE", "/api/me/pdf-passwords/"+itoa(list[0].ID), nil).want(t, 204)
	if left := web.passwords(t); len(left) != 0 {
		t.Errorf("still listed: %+v", left)
	}
	wantFiled(t, web.document(t, first.ID))
	wantLocked(t, web.add(t, "february.pdf", february))
}

func TestUnlockLeavesAPaperFiledAsItIsAlone(t *testing.T) {
	t.Parallel()
	_, _, web := lockedRig(t)
	kept := web.add(t, "january.pdf", january)
	other := web.add(t, "february.pdf", february)

	web.send("POST", "/api/documents/"+itoa(kept.ID)+"/confirm", nil).want(t, 200)
	if d := web.document(t, kept.ID); d.Status != "ready" {
		t.Errorf("filed as it is, the paper is %s", d.Status)
	}
	wantUnlock(t, web.unlock(t, other.ID, "heron"), true, []int64{other.ID}, 0)
	wantSameFile(t, web, kept.ID, january)
}

func TestAPaperFiledAsItIsIsShownAsLockedAndWaitsForNothing(t *testing.T) {
	t.Parallel()
	r, _, web := lockedRig(t)
	kept := web.add(t, "january.pdf", january).ID
	damaged := web.add(t, "damaged.pdf", []byte("%PDF-1.7\nno more came")).ID
	path := "/api/documents/" + itoa(kept)
	shown := func(after, status, cause string) {
		t.Helper()
		if d := web.settled(t, kept); d.Status != status || d.Cause != cause {
			t.Errorf("after %s the paper is %s (%s), want %s (%s)", after, d.Status, d.Cause, status, cause)
		}
	}
	// A paper is marked just before the job that read it ends, and is not filed until then.
	file := func(id int64) {
		t.Helper()
		poll(t, "the paper is filed as it is", func() bool {
			return web.send("POST", "/api/documents/"+itoa(id)+"/confirm", nil).Code == 200
		})
	}
	rerun := func(what string) {
		t.Helper()
		web.send("POST", path+"/rerun", api.RerunRequest{What: what}).want(t, 200)
	}

	file(damaged)
	file(kept)
	shown("filing it as it is", "ready", "locked")
	for _, d := range web.documents(t, "").Documents {
		if want := map[int64]string{kept: "locked"}[d.ID]; d.Cause != want {
			t.Errorf("the list gives paper %d the cause %q, want %q", d.ID, d.Cause, want)
		}
	}

	var arrivals api.ArrivalsResponse
	web.get("/api/arrivals").want(t, 200).into(t, &arrivals)
	var activity api.ActivityResponse
	web.get("/api/activity").want(t, 200).into(t, &activity)
	if arrivals.NeedsLookTotal+arrivals.ActivityCount+activity.NeedsLookTotal+len(arrivals.NeedsLook)+len(activity.NeedsLook)+
		len(arrivals.NeedsLookCauses)+len(activity.NeedsLookCauses) != 0 {
		t.Errorf("it is counted as waiting: %+v, %+v", arrivals, activity)
	}
	if got := web.lockedWaiting(t); len(got) != 0 {
		t.Errorf("papers waiting for a password = %v", got)
	}
	var review api.ReviewResponse
	web.get(path+"/review").want(t, 200).into(t, &review)
	if review.Cause != "" || len(review.Doubts) != 0 {
		t.Errorf("it is asked about: %+v", review)
	}
	web.send("POST", path+"/unlock", api.UnlockRequest{Password: "heron"}).want(t, 400)
	claude := r.connectClaude(web)
	toClaude := func(tool string, args map[string]any) {
		t.Helper()
		if said := claude.call(tool, args); said.IsError || !strings.Contains(string(said.Data), `"id":`+itoa(kept)) || strings.Contains(string(said.Data), `"cause"`) {
			t.Errorf("Claude is told %s", said.Data)
		}
	}
	toClaude("get_documents", map[string]any{"ids": []int64{kept}})

	web.send("POST", path+"/trash", nil).want(t, 204)
	shown("a move to the Trash", "ready", "locked")
	var bin api.TrashResponse
	web.get("/api/trash").want(t, 200).into(t, &bin)
	if len(bin.Documents) != 1 || bin.Documents[0].Cause != "locked" {
		t.Errorf("the Trash lists %+v", bin.Documents)
	}
	toClaude("list_documents", map[string]any{"trash": true})
	web.send("POST", path+"/restore", nil).want(t, 204)
	shown("putting it back", "ready", "locked")

	// With no page to file from, filing it again reads it, which does not open it.
	rerun("classify")
	shown("filing it again", "needs", "locked")
	file(kept)
	shown("filing that as it is", "ready", "locked")

	rerun("text")
	shown("reading it again", "needs", "locked")
	file(kept)
	web.send("POST", "/api/history/"+itoa(latestEdit(web.document(t, kept), "confirmed").ID)+"/undo", nil).want(t, 200)
	shown("undoing that", "needs", "locked")
	wantUnlock(t, web.unlock(t, kept, "heron"), true, []int64{kept}, 0)
	shown("unlocking it", "ready", "")
}

func TestUnlockOpensHeldMailFiledByAnAdminOnlyIfItsSenderWasProven(t *testing.T) {
	t.Parallel()
	r, alex, web := lockedRig(t)
	mb := newMailbox(t)
	r.connectMailbox(t, web, mb, map[string]int64{"alex@example.org": alex.ID})
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)

	// The mail server vouches for example.org only.
	mb.deliver(forward("robin@example.org", archiveAddr, "held-1@example.org", "A payslip", map[string][]byte{"february.pdf": february}))
	mb.deliver(forward("robin@example.net", archiveAddr, "held-2@example.net", "A payslip", map[string][]byte{"march.pdf": march}))
	must(t, r.app.Mail.Poll(context.Background()))
	var act api.ActivityResponse
	web.get("/api/activity").want(t, 200).into(t, &act)
	if len(act.Held) != 2 {
		t.Fatalf("held mail = %+v", act.Held)
	}
	for _, held := range act.Held {
		web.send("POST", "/api/held/"+itoa(held.ID)+"/accept", api.AcceptHeldRequest{UserID: alex.ID}).want(t, 200)
	}
	lib := web.documents(t, "")
	if lib.Total != 3 {
		t.Fatalf("library holds %d papers", lib.Total)
	}
	for _, d := range lib.Documents {
		if got := web.settled(t, d.ID); got.File.Name == "march.pdf" {
			wantLocked(t, got)
		} else {
			wantFiled(t, got)
		}
	}
}

func TestUnlockedPasswordIsNotTriedOnEmailWhileSendersAreNotChecked(t *testing.T) {
	t.Parallel()
	r, alex, web := lockedRig(t)
	mb := newMailbox(t)
	r.connectMailbox(t, web, mb, map[string]int64{"alex@example.org": alex.ID})
	cfg, err := r.app.Settings.Mail(context.Background())
	must(t, err)
	cfg.RequireAuthenticated = false
	must(t, r.app.Settings.Put(context.Background(), settings.KeyMail, cfg))
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)

	withResults := forward("alex@example.org", archiveAddr, "slip-2@example.org", "A payslip", map[string][]byte{"february.pdf": february})
	_, without, _ := bytes.Cut(forward("alex@example.org", archiveAddr, "slip-3@example.org", "A payslip", map[string][]byte{"march.pdf": march}), []byte("\r\n"))
	d := r.emailed(t, web, mb, withResults)
	wantLocked(t, d)
	wantSameFile(t, web, d.ID, february)
	d = r.emailed(t, web, mb, without)
	wantLocked(t, d)
	wantSameFile(t, web, d.ID, march)
}

func TestUnlockedPasswordIsTriedOnEmailOnceItsServerIsNamed(t *testing.T) {
	t.Parallel()
	r, alex, web := lockedRig(t)
	mb := newMailbox(t)
	r.connectMailbox(t, web, mb, map[string]int64{"alex@example.org": alex.ID})
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)
	named := func(server string) {
		t.Helper()
		cfg, err := r.app.Settings.Mail(context.Background())
		must(t, err)
		cfg.TrustedAuthservID = server
		must(t, r.app.Settings.Put(context.Background(), settings.KeyMail, cfg))
	}

	named("")
	d := r.emailed(t, web, mb, forward("alex@example.org", archiveAddr, "slip-4@example.org", "A payslip", map[string][]byte{"february.pdf": february}))
	wantLocked(t, d)
	wantSameFile(t, web, d.ID, february)
	named("mx.example.com")
	wantFiled(t, r.emailed(t, web, mb, forward("alex@example.org", archiveAddr, "slip-5@example.org", "A payslip", map[string][]byte{"march.pdf": march})))
}

func TestUnlockedEmailedFileIsConfirmedAsFiledAndALockedOneAsWaiting(t *testing.T) {
	t.Parallel()
	r, alex, web := lockedRig(t)
	mb := newMailbox(t)
	r.connectMailbox(t, web, mb, map[string]int64{"alex@example.org": alex.ID})
	smtp, err := fakes.NewSMTP("none", nil)
	must(t, err)
	t.Cleanup(smtp.Close)
	web.send("PUT", "/api/settings/confirmations", api.ConfirmationSettingsRequest{
		On: true, Server: "127.0.0.1", Port: smtp.Port(), Security: "none", From: "archive@example.com"}).want(t, 200)
	first := web.add(t, "january.pdf", january)
	web.unlock(t, first.ID, "heron")
	web.settled(t, first.ID)

	mb.deliver(forward("alex@example.org", archiveAddr, "two-1@example.org", "Two papers", map[string][]byte{
		"february.pdf": february, "current.pdf": current}))
	must(t, r.app.Mail.Poll(context.Background()))
	poll(t, "the confirmation is sent", func() bool {
		must(t, r.app.Confirm.Retry(context.Background()))
		return len(smtp.Sent()) > 0
	})
	text := smtp.Sent()[0].Text
	links := regexp.MustCompile(regexp.QuoteMeta(publicURL)+`/#/doc/(\d+)`).FindAllStringSubmatch(text, -1)
	if subject := smtp.Sent()[0].Subject; !strings.HasPrefix(subject, "Filed 1 of 2") || len(links) != 2 {
		t.Fatalf("subject %q, links %v:\n%s", subject, links, text)
	}
	var linked api.DocumentResponse
	web.get("/api/documents/"+links[0][1]).want(t, 200).into(t, &linked)
	if linked.File.Name != "february.pdf" {
		t.Errorf("listed as filed: %s", linked.File.Name)
	}
	if !strings.Contains(text, "current.pdf") || strings.Count(text, "once the password is typed in Archive") != 1 {
		t.Errorf("the locked file is not listed as waiting for its password:\n%s", text)
	}
}

func TestUnlockPasswordsGoWithAPersonWhoIsRemoved(t *testing.T) {
	t.Parallel()
	r, _, web := lockedRig(t)
	who := r.person("Sam", "sam@example.com", everyday, true)
	sam := r.signedIn(who)
	// Sam owns a paper, so Sam is retired and the row for Sam stays.
	d := sam.add(t, "january.pdf", january)
	sam.unlock(t, d.ID, "heron")
	sam.settled(t, d.ID)
	other := web.add(t, "current.pdf", current)
	web.unlock(t, other.ID, "tide")
	web.settled(t, other.ID)

	web.send("DELETE", "/api/users/"+itoa(who.ID), nil).want(t, 204)

	var sams, all int
	must(t, r.app.DB.R.QueryRowContext(context.Background(),
		`SELECT count(*) FILTER (WHERE user_id = ?), count(*) FROM pdf_passwords`, who.ID).Scan(&sams, &all))
	if sams != 0 || all != 1 {
		t.Errorf("%d passwords of the removed person are kept, %d in all", sams, all)
	}
}

func TestUnlockedPapersLockedFileIsSetAsideAndLaterDeleted(t *testing.T) {
	t.Parallel()
	r, _, web := lockedRig(t)
	d := web.add(t, "january.pdf", january)
	sum := sha256.Sum256(january)
	sha := hex.EncodeToString(sum[:])
	blob := filepath.Join(r.data, "files", "files", sha[:2], sha)
	aside := filepath.Join(r.data, "orphans", sha[:2], sha)
	web.unlock(t, d.ID, "heron")
	web.settled(t, d.ID)
	unlocked := web.download(t, d.ID)

	cleanUp := func(after time.Duration) {
		t.Helper()
		res, err := r.maintenanceAt(time.Now().Add(after)).RunOnce(context.Background())
		must(t, err)
		if !res.OK || res.Unknown != 0 {
			t.Errorf("after %v: the clean-up answered %+v", after, res)
		}
	}
	exists := func(path string) bool {
		t.Helper()
		_, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return false
		}
		must(t, err)
		return true
	}
	cleanUp(48 * time.Hour)
	if exists(blob) || !exists(aside) {
		t.Errorf("the locked file was not set aside: in place %v, aside %v", exists(blob), exists(aside))
	}
	cleanUp(40 * 24 * time.Hour)
	if exists(blob) || exists(aside) {
		t.Errorf("the locked file is still there: in place %v, aside %v", exists(blob), exists(aside))
	}
	wantSameFile(t, web, d.ID, unlocked)
}

func TestUnlockedPaperIsRecognisedWhenItsLockedFileIsAddedAgain(t *testing.T) {
	t.Parallel()
	_, _, web := lockedRig(t)
	d := web.add(t, "january.pdf", january)
	web.unlock(t, d.ID, "heron")
	web.settled(t, d.ID)

	if again := web.upload(t, map[string][]byte{"january-again.pdf": january}); !slices.Equal(again, []int64{d.ID}) {
		t.Errorf("added again it is %v, want %d", again, d.ID)
	}
	if lib := web.documents(t, ""); lib.Total != 1 {
		t.Errorf("library holds %d papers", lib.Total)
	}
}
