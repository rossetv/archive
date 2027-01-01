package letter

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	base  = "https://archive.example.com"
	inbox = "docs@inbox.example.com"
)

var tags = regexp.MustCompile(`<[^>]*>`)

// shown is the words of the HTML body, a line for each, without the tags.
func shown(h string) []string {
	_, body, _ := strings.Cut(h, "<body>")
	var out []string
	for _, line := range strings.Split(tags.ReplaceAllString(body, "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, html.UnescapeString(line))
		}
	}
	return out
}

func links(s string) []string {
	return regexp.MustCompile(`https://[^\s"<]+`).FindAllString(s, -1)
}

func TestTheEmailsAreWordedAsApproved(t *testing.T) {
	doc := func(what, name, date string, id int64) Entry {
		e := Entry{What: what, Name: name, Date: date, Document: id}
		if date != "" {
			e.Collection = "Household"
		}
		return e
	}
	for _, c := range []struct {
		entries       []Entry
		message       string
		subject, text string
	}{
		{
			[]Entry{doc(Filed, "Electricity bill, November", "2026-12-03", 412)},
			"Your bill is ready",
			"Filed: Electricity bill, November",
			`Your document is filed.

Electricity bill, November
3 December 2026 · Household
https://archive.example.com/#/doc/412

About your message “Your bill is ready” to docs@inbox.example.com.
`,
		},
		{
			// The locked file came first in the message and is listed last.
			[]Entry{
				{What: Locked, Name: "payslip.pdf", Document: 411},
				doc(Filed, "Home insurance renewal", "2026-12-01", 409),
				doc(Filed, "Boiler service report", "2026-11-27", 410),
			},
			"Papers for the house",
			"Filed 2 of 3: one file waits for its password",
			`Two documents are filed. One file waits for its password.

Home insurance renewal
1 December 2026 · Household
https://archive.example.com/#/doc/409

Boiler service report
27 November 2026 · Household
https://archive.example.com/#/doc/410

payslip.pdf
Locked with a password. It is filed once the password is typed in Archive.
https://archive.example.com/#/doc/411

About your message “Papers for the house” to docs@inbox.example.com.
`,
		},
		{
			[]Entry{{What: Kind, Name: "Rental agreement.docx"}},
			"Rental agreement",
			"Nothing filed: Rental agreement",
			`Your message held nothing Archive can file.

Rental agreement.docx
Archive takes PDFs and photos (JPEG, PNG or HEIC). Save it as a PDF and send it again.

About your message “Rental agreement” to docs@inbox.example.com.
`,
		},
		{
			[]Entry{
				doc(Filed, "Water bill, October", "2026-11-02", 398),
				doc(Already, "Home insurance renewal", "", 371),
			},
			"Water and insurance",
			"Filed: Water bill, October",
			`One document is filed. One was already in Archive.

Water bill, October
2 November 2026 · Household
https://archive.example.com/#/doc/398

Home insurance renewal
Already in Archive, so not filed again.
https://archive.example.com/#/doc/371

About your message “Water and insurance” to docs@inbox.example.com.
`,
		},
		{
			[]Entry{doc(Filed, "Water bill, October", "2026-11-02", 398), {What: Over, Name: "page 51.pdf"}, {What: Kept, Name: "in the Processed folder"}},
			"Many pages",
			"Filed in part: Water bill, October",
			`One document is filed. One file was not filed: the message held too many.

Water bill, October
2 November 2026 · Household
https://archive.example.com/#/doc/398

page 51.pdf
Not filed: the message held too many files. Send it in another message.

Not all of your message was read or filed. The original is in the Processed folder. Send what is missing in another message.

About your message “Many pages” to docs@inbox.example.com.
`,
		},
		{
			[]Entry{{What: Kept, Name: "in the Processed folder"}},
			"Many pages",
			"Nothing filed: Many pages",
			`Nothing in your message was filed.

Not all of your message was read or filed. The original is in the Processed folder. Send what is missing in another message.

About your message “Many pages” to docs@inbox.example.com.
`,
		},
	} {
		got := Compose(c.entries, c.message, inbox, base+"/")
		if got.Subject != c.subject {
			t.Errorf("subject %q, want %q", got.Subject, c.subject)
		}
		if got.Text != c.text {
			t.Errorf("%s: text\n%s\nwant\n%s", c.subject, got.Text, c.text)
		}
		// The HTML says the same, with each link behind its title.
		var words []string
		for _, line := range strings.Split(c.text, "\n") {
			if line != "" && !strings.HasPrefix(line, "https://") {
				words = append(words, line)
			}
		}
		if h := shown(got.HTML); !slices.Equal(h, words) {
			t.Errorf("%s: HTML says %q, want %q", c.subject, h, words)
		}
		if h, want := links(got.HTML), links(c.text); !slices.Equal(h, want) {
			t.Errorf("%s: HTML links %v, want %v", c.subject, h, want)
		}
	}
}

func TestSubjectAndOpeningLineForTheStatesNotDrawn(t *testing.T) {
	entries := func(what ...string) []Entry {
		var out []Entry
		for _, w := range what {
			out = append(out, Entry{What: w, Name: "A"})
		}
		return out
	}
	for _, c := range []struct {
		entries       []Entry
		subject, lead string
	}{
		{entries(Filed, Filed), "Filed: 2 documents", "Two documents are filed."},
		{entries(Already), "Already in Archive: A", "Your document was already in Archive."},
		{entries(Already, Already), "Already in Archive: 2 documents", "Two documents were already in Archive."},
		{entries(Damaged), "Nothing filed: Post", "Your file could not be read."},
		{entries(Already, Large), "Nothing filed: Post", "One document was already in Archive. One file could not be read."},
		{entries(Filed, Already, Already, Size, Damaged), "Filed 1 of 5: two files could not be read",
			"One document is filed. Two were already in Archive. Two files could not be read."},
		{entries(Filed, Kind), "Filed 1 of 2: one file is not a PDF or photo", "One document is filed. One file is not a PDF or photo."},
		{entries(Filed, Kind, Kind), "Filed 1 of 3: two files are not PDFs or photos", "One document is filed. Two files are not PDFs or photos."},
		{entries(Locked), "Waiting for its password: Post", "Your file waits for its password."},
		{entries(Locked, Locked), "Waiting for their password: Post", "Two files wait for their password."},
		{entries(Filed, Locked), "Filed 1 of 2: one file waits for its password", "One document is filed. One file waits for its password."},
		{entries(Filed, Locked, Locked), "Filed 1 of 3: two files wait for their password", "One document is filed. Two files wait for their password."},
		{entries(Filed, Locked, Damaged), "Filed 1 of 3: two files were not filed",
			"One document is filed. One file waits for its password. One file could not be read."},
		{entries(Filed, Locked, Kind), "Filed 1 of 3: two files were not filed",
			"One document is filed. One file waits for its password. One file is not a PDF or photo."},
		{entries(Locked, Damaged), "Nothing filed: Post", "One file waits for its password. One file could not be read."},
		{entries(Already, Locked), "Nothing filed: Post", "One document was already in Archive. One file waits for its password."},
		{entries(Locked, Kept), "Nothing filed: Post", "Your file waits for its password."},
		{entries(Filed, Over, Over), "Filed 1 of 3: two files were not filed", "One document is filed. Two files were not filed: the message held too many."},
		{entries(Filed, Kind, Over), "Filed 1 of 3: two files were not filed",
			"One document is filed. One file is not a PDF or photo. One file was not filed: the message held too many."},
		{entries(Over), "Nothing filed: Post", "Your file was not filed: the message held too many."},
		{entries(Kind, Kind), "Nothing filed: Post", "Your message held nothing Archive can file."},
		{entries(slices.Repeat([]string{Filed}, 10)...), "Filed: 10 documents", "10 documents are filed."},
		{nil, "Nothing filed: Post", "Your message held nothing Archive can file."},
	} {
		got := Compose(c.entries, "Post", inbox, base)
		lead, _, _ := strings.Cut(got.Text, "\n")
		if got.Subject != c.subject || lead != c.lead {
			t.Errorf("got %q / %q, want %q / %q", got.Subject, lead, c.subject, c.lead)
		}
	}
}

func TestAMessageWithNoSubjectAndNoAttachment(t *testing.T) {
	got := Compose(nil, " \r\n", inbox, base)
	want := `Your message held nothing Archive can file.

Attach a PDF or a photo (JPEG, PNG or HEIC) and send it again.

About your message to docs@inbox.example.com.
`
	if got.Subject != "Nothing filed: a message with no subject" || got.Text != want {
		t.Errorf("subject %q, text\n%s", got.Subject, got.Text)
	}
}

func TestTheSecondLineSaysWhatIsKnown(t *testing.T) {
	for _, c := range []struct {
		entry Entry
		want  string
	}{
		{Entry{What: Filed, Date: "2026-12-03", Collection: "Household", NeedsLook: true}, "3 December 2026 · Household · needs a look"},
		{Entry{What: Filed, Collection: "Household"}, "Household"},
		{Entry{What: Filed, Date: "2026-12-03"}, "3 December 2026"},
		{Entry{What: Filed, NeedsLook: true}, "Needs a look"},
		{Entry{What: Large}, "Not read: it is too large. Send it in smaller parts."},
		{Entry{What: Size}, "Not read: it is too large. Send it in smaller parts."},
		{Entry{What: Damaged}, "Not read: the file may be damaged, or locked in a way Archive cannot open."},
		{Entry{What: Over}, "Not filed: the message held too many files. Send it in another message."},
	} {
		c.entry.Name = "A"
		got := Compose([]Entry{c.entry}, "", inbox, base)
		if lines := strings.Split(got.Text, "\n"); lines[3] != c.want {
			t.Errorf("%+v: %q, want %q", c.entry, lines[3], c.want)
		}
	}
}

func TestNothingFromAStrangerAddsMarkupOrALine(t *testing.T) {
	const evil = "<a href=\"https://evil.example.net\">x</a>\r\nBcc: sam@example.org\u2028\u202e"
	got := Compose([]Entry{
		{What: Filed, Name: evil, Collection: evil, Document: 1},
		{What: Kind, Name: evil},
	}, evil, inbox, base)
	if strings.ContainsAny(got.Subject, "\r\n\u2028\u202e") {
		t.Errorf("subject %q", got.Subject)
	}
	if n := strings.Count(got.HTML, "<a "); n != 1 {
		t.Errorf("%d links in the HTML:\n%s", n, got.HTML)
	}
	for _, line := range strings.Split(got.Text, "\n") {
		if strings.HasPrefix(line, "Bcc:") || strings.ContainsAny(line, "\r\u2028\u202e") {
			t.Errorf("line %q", line)
		}
	}
}

func TestLongValuesAreShortened(t *testing.T) {
	long := strings.Repeat("é", 5000)
	got := Compose([]Entry{{What: Filed, Name: long, Collection: long}}, long, long, base)
	if len(got.Text) > 3000 || !strings.Contains(got.Text, "é…\n") {
		t.Errorf("%d bytes of text", len(got.Text))
	}
	if got = Compose(nil, long, inbox, base); len(got.Subject) > 300 || !strings.HasSuffix(got.Subject, "é…") {
		t.Errorf("subject of %d bytes", len(got.Subject))
	}
}

func TestOnlyTheReasonsForAFileNotReadAreFaults(t *testing.T) {
	for reason, want := range map[string]string{
		"Password protected": Locked,
		"Too many pages":     Large,
		"This picture is too large. Take or save it under 25 megapixels and add it again.":                                    Large,
		"This picture takes too much memory to open. Save it as an ordinary JPEG (not progressive or CMYK) and add it again.": Large,
		"Reading this picture took too long. Try again, or add a smaller copy of it.":                                         Large,
		"This picture could not be read. Save it as a JPEG and add it again.":                                                 Damaged,
		"Could not be read as a PDF":                                   Damaged,
		"This kind of image is not supported":                          Damaged,
		"This file could not be read":                                  Damaged,
		"This file stopped Archive while processing; it was set aside": Damaged,
		"Page 2 could not be read":                                     "",
		"":                                                             "",
	} {
		if got := Fault(reason); got != want {
			t.Errorf("Fault(%q) = %q, want %q", reason, got, want)
		}
	}
}

func TestAnInvisibleTitleStillLeavesSomethingToClick(t *testing.T) {
	got := Compose([]Entry{{What: Filed, Name: "\u200b\u202e", Document: 1}}, "", inbox, base)
	if got.Subject != "Filed: Untitled" || !slices.Contains(shown(got.HTML), "Untitled") {
		t.Errorf("subject %q, HTML %q", got.Subject, shown(got.HTML))
	}
}

func TestEverySubjectIsKnownAgainWhenForwarded(t *testing.T) {
	for _, what := range [][]string{
		{Filed},
		append(slices.Repeat([]string{Filed}, 10), Damaged),
		{Already},
		{Damaged},
		{Locked},
		{Locked, Locked},
		nil,
	} {
		var entries []Entry
		for _, w := range what {
			entries = append(entries, Entry{What: w, Name: "A"})
		}
		subject := "Fwd: " + Compose(entries, "Post", inbox, base).Subject
		if !OwnSubject(subject) {
			t.Errorf("%q is not recognised", subject)
		}
	}
	for _, subject := range []string{"", "Water bill", "Fwd: Filed accounts for May", "Filed 2 of the forms: here"} {
		if OwnSubject(subject) {
			t.Errorf("%q is taken for a confirmation", subject)
		}
	}
}

func TestAVirusIsSaidPlainly(t *testing.T) {
	const why = "Your files were not taken: Amazon’s virus check found a virus in your message."
	foot := "About your message “Post” to " + inbox + ".\n"
	for name, c := range map[string]struct {
		entries []Entry
		names   string
	}{
		"with names":    {[]Entry{{What: Virus, Name: "a.pdf"}, {What: Virus, Name: "b.pdf"}}, "a.pdf\n\nb.pdf\n\n"},
		"with no names": {[]Entry{{What: Virus}}, ""},
	} {
		got := Compose(c.entries, "Post", inbox, base)
		if got.Subject != "Nothing filed: Post" || got.Text != why+"\n\n"+c.names+foot {
			t.Errorf("%s: %q\n%s", name, got.Subject, got.Text)
		}
	}
}
