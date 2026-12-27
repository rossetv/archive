package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/letter"
	"github.com/rossetv/archive/internal/limits"
)

func pdfs(n int, name func(i int) string) []att {
	out := make([]att, n)
	for i := range out {
		out[i] = pdfAtt(name(i), fmt.Sprint(i))
	}
	return out
}

func TestWhatIsKeptOfAHeldMessageHasALimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	long := strings.Repeat("Rechnung für März ", 300)
	raw := msg("sam@example.net", acceptAddr, strings.Repeat("m", 5000)+"@example.net", netAuth,
		pdfs(limits.MaxMailAttachments+20, func(i int) string { return fmt.Sprintf("%d %s.pdf", i, strings.Repeat("a", 5000)) })...)
	raw = bytes.Replace(raw, []byte("Subject: Water bill"), []byte("Subject: "+long), 1)
	held := e.holdAll(raw)

	files, err := e.svc.HeldFiles(context.Background(), held[0].ID)
	if err != nil || len(files) != limits.MaxMailAttachments {
		t.Fatalf("%d files, %v", len(files), err)
	}
	for _, f := range files {
		if len(f.Name) > limits.MailNameBytes || !strings.HasSuffix(f.Name, "a.pdf") {
			t.Fatalf("name of %d bytes: %q", len(f.Name), f.Name)
		}
	}
	if s := held[0].Subject; len(s) > limits.MailLineBytes || !strings.HasPrefix(s, "Rechnung für März ") {
		t.Errorf("subject of %d bytes: %q", len(s), s)
	}
	if n := e.n(`SELECT length(CAST(message_id AS BLOB)) FROM mail_seen`); n == 0 || n > limits.MailLineBytes {
		t.Errorf("Message-ID of %d bytes", n)
	}
}

func TestTwoLongMessageIDsThatBeginAlikeStayTwo(t *testing.T) {
	t.Parallel()
	id := func(end string) string {
		e, err := readEntity([]byte("Message-ID: <" + strings.Repeat("m", limits.MailLineBytes) + end + ">\r\n\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		return messageID(e.Header)
	}
	if id("a") == id("b") {
		t.Errorf("both are %q", id("a"))
	}
}

func TestAPartWithAHugeHeaderEndsTheMessage(t *testing.T) {
	t.Parallel()
	raw := msg("sam@example.net", acceptAddr, "h@example.net", netAuth, pdfAtt("a.pdf", "a"), pdfAtt("b.pdf", "b"))
	raw = bytes.Replace(raw, []byte(`Content-Type: application/pdf; name="b.pdf"`),
		[]byte(strings.Repeat("X-Note: more\r\n", limits.MaxPartHeaderBytes/10)+`Content-Type: application/pdf; name="b.pdf"`), 1)
	e, err := readEntity(raw)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	w, err := eachAttachment(e, func(a attachment, _ io.Reader) error {
		names = append(names, a.Name)
		return nil
	})
	if err != nil || !w.partial || len(names) != 1 || names[0] != "a.pdf" {
		t.Errorf("read %v, in part %v, %v", names, w.partial, err)
	}
}

const filenames = `SELECT coalesce(group_concat(filename, ' '), '') FROM (SELECT filename FROM documents ORDER BY id)`

func (e *env) toldOf(t *testing.T) []letter.File {
	t.Helper()
	var told []letter.File
	if err := json.Unmarshal([]byte(e.text(`SELECT files FROM confirmations`)), &told); err != nil {
		t.Fatal(err)
	}
	return told
}

func page(i int) string { return fmt.Sprintf("page %d.pdf", i) }

func TestSmallPicturesOfTheLayoutTakeNoRoomFromTheFiles(t *testing.T) {
	t.Parallel()
	e, s3 := newSESEnv(t)
	atts := []att{pdfAtt("first.pdf", "a")}
	for range limits.MaxMailAttachments {
		atts = append(atts, att{name: "logo.png", mime: "image/png", body: []byte("logo"), inline: true})
	}
	s3.Put("inbox/p", passes("alex@example.org", plain("alex@example.org", "p@example.org", append(atts, pdfAtt("last.pdf", "b"))...)))
	e.poll()
	if got := e.text(filenames); got != "first.pdf last.pdf" || len(s3.Names()) != 0 || len(e.skipped()) != 0 {
		t.Errorf("filed %q, left %v, skipped %+v", got, s3.Names(), e.skipped())
	}
}

func TestAMessageNotFiledWholeStaysInTheBucket(t *testing.T) {
	t.Parallel()
	words := make([]att, limits.MaxMailAttachments)
	for i := range words {
		words[i] = att{name: "a.docx", mime: "application/msword", body: []byte("words")}
	}
	forwarded := "--XX\r\nContent-Type: message/rfc822\r\nContent-Disposition: attachment; filename=old.eml\r\n\r\nno header\r\n--XX--\r\n"
	for name, c := range map[string]struct {
		raw   string
		filed int
		note  string
	}{
		"more files than are filed": {plain("alex@example.org", "f@example.org", pdfs(limits.MaxMailFiles+2, page)...),
			limits.MaxMailFiles, "not filed: page 50.pdf, page 51.pdf"},
		"more attachments than are read": {plain("alex@example.org", "f@example.org", append(words, pdfAtt("last.pdf", "b"))...),
			0, "Not all of the message could be read"},
		"a forwarded message that does not open": {strings.TrimSuffix(plain("alex@example.org", "f@example.org", pdfAtt("a.pdf", "a")), "--XX--\r\n") + forwarded,
			1, "Not all of the message could be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s3 := newSESEnv(t)
			e.confirmations()
			s3.Put("inbox/f", passes("alex@example.org", c.raw))
			e.poll()
			e.later(time.Hour)
			e.poll()
			if n := e.n(`SELECT count(*) FROM documents`); n != c.filed {
				t.Errorf("%d documents, want %d", n, c.filed)
			}
			if len(s3.Names()) != 1 || s3.downloads("inbox/f") != 1 {
				t.Errorf("left %v, read %d times", s3.Names(), s3.downloads("inbox/f"))
			}
			if got := strings.Join(e.outcomes(), "\n"); !strings.Contains(got, c.note) || !strings.Contains(got, "bucket, which deletes it after 30 days") {
				t.Errorf("notes = %s", got)
			}
			told := e.toldOf(t)
			if last := told[len(told)-1]; last.Was != letter.Kept || !strings.Contains(last.Name, "bucket") {
				t.Errorf("told of %+v", told)
			}
		})
	}
}

func TestAHeldMessageOfManyFilesIsFiledFiftyAtATime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	held := e.holdAll(msg("sam@example.net", acceptAddr, "f@example.net", netAuth, pdfs(limits.MaxMailFiles+1, page)...))
	n, kept, err := e.svc.AcceptHeld(ctx, held[0].ID, 1)
	if err != nil || n != limits.MaxMailFiles || !kept {
		t.Fatalf("accept = %d, %v, %v", n, kept, err)
	}
	left, err := e.svc.ListHeld(ctx)
	if err != nil || len(left) != 1 || left[0].Reason != reasonInPart || left[0].Filed != limits.MaxMailFiles {
		t.Fatalf("held = %+v, %v", left, err)
	}
	if got := e.outcomes(); len(got) != 1 || !strings.Contains(got[0], "not filed: page 50.pdf. The message is under Activity") {
		t.Errorf("notes = %q", got)
	}

	if n, kept, err = e.svc.AcceptHeld(ctx, held[0].ID, 1); err != nil || n != limits.MaxMailFiles+1 || kept {
		t.Errorf("again = %d, %v, %v", n, kept, err)
	}
	if n := e.n(`SELECT count(*) FROM documents`); n != limits.MaxMailFiles+1 || e.n(`SELECT count(*) FROM held_mail`) != 0 || len(e.outcomes()) != 0 {
		t.Errorf("%d documents, notes %q", n, e.outcomes())
	}
}

func TestTheWordsOfAMessageOfManyPartsAreCut(t *testing.T) {
	t.Parallel()
	list := make([]string, limits.MaxMailParts+5)
	for i := range list {
		list[i] = fmt.Sprintf("Content-Type: text/plain\r\n\r\npart %d.", i)
	}
	text, cut := wordsOf(t, "Content-Type: multipart/mixed; boundary=XX", "--XX\r\n"+strings.Join(list, "\r\n--XX\r\n")+"\r\n--XX--")
	if !cut || !strings.Contains(text, "part 0.") || strings.Contains(text, fmt.Sprintf("part %d.", limits.MaxMailParts)) {
		t.Errorf("cut = %v, %q", cut, text)
	}
}
