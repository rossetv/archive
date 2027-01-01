// Package letter words the email that tells a user what became of a message
// they sent to the inbox.
package letter

import (
	"html/template"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/cleantext"
)

// What became of a file.
const (
	Filed   = "filed"
	Already = "already" // Archive had it before
	Locked  = "locked"
	Large   = "large"
	Size    = "size" // over the size limit at the door; worded as Large
	Damaged = "damaged"
	Kind    = "kind" // not a kind Archive takes
	Over    = "over" // past the most files filed of one message at a time
	// Kept is no file: not all of the message was read or filed, and Name says
	// where the original is.
	Kept = "kept"
	// Virus is a file, or with no name the whole message, not taken because the
	// message holds a virus.
	Virus = "virus"
)

// File is what is known about one attachment when its message is filed.
type File struct {
	Name     string `json:"name"`
	Document int64  `json:"document"` // 0 when no document was made
	Was      string `json:"was"`      // Filed, Already, Kind, Size, Damaged, Over, Kept or Virus
}

// Entry is one file as the email lists it.
type Entry struct {
	What       string
	Name       string // the document's title, or the file's name
	Date       string // YYYY-MM-DD, or empty
	Collection string
	Document   int64
	NeedsLook  bool
}

// Letter is one email, the same words in both formats. The subject is one
// line, still to be encoded for a header.
type Letter struct {
	Subject, Text, HTML string
}

// Fault says why a document that needs a look for this reason could not be
// read: Locked, Large, Damaged, or "" when it was read.
func Fault(reason string) string {
	switch {
	case reason == "Password protected":
		return Locked
	case reason == "Too many pages",
		strings.HasPrefix(reason, "This picture is too large"),
		strings.HasPrefix(reason, "This picture takes too much memory to open"),
		strings.HasPrefix(reason, "Reading this picture took too long"):
		return Large
	case reason == "Could not be read as a PDF",
		strings.HasPrefix(reason, "This picture could not be read"),
		reason == "This kind of image is not supported",
		reason == "This file could not be read",
		reason == "This file stopped Archive while processing; it was set aside":
		return Damaged
	}
	return ""
}

// Longest a value from outside is shown, in runes.
const (
	nameLength    = 200
	subjectLength = 120
	shortLength   = 80
)

type item struct {
	Name, Line, Link string
}

// Compose writes the email about one message: what became of its files, the
// message's subject, the inbox's address it came to and Archive's public
// address. No entries means the message had no file to list.
func Compose(entries []Entry, subject, inbox, base string) Letter {
	subject = oneLine(subject, subjectLength)

	var filed, already, locked, unread, kinds, over int
	var read, rest []Entry
	var original string
	var virus bool
	for _, e := range entries {
		switch e.What {
		case Filed:
			filed++
			read = append(read, e)
		case Already:
			already++
			read = append(read, e)
		case Locked:
			locked++
			rest = append(rest, e)
		case Kind:
			kinds++
			rest = append(rest, e)
		case Over:
			over++
			rest = append(rest, e)
		case Kept:
			original = oneLine(e.Name, nameLength)
		case Virus:
			virus = true
			if e.Name != "" {
				rest = append(rest, e)
			}
		default:
			unread++
			rest = append(rest, e)
		}
	}
	entries = slices.Concat(read, rest)

	items := make([]item, 0, len(entries))
	for _, e := range entries {
		items = append(items, itemOf(e, base))
	}
	var kept string
	if original != "" {
		kept = "Not all of your message was read or filed. The original is " + original + ". Send what is missing in another message."
	}
	if len(items) == 0 && kept == "" && !virus {
		items = []item{{Line: "Attach a PDF or a photo (JPEG, PNG or HEIC) and send it again."}}
	}

	foot := "About your message "
	if subject != "" {
		foot += "“" + subject + "” "
	}
	foot += "to " + oneLine(inbox, nameLength) + "."

	l := Letter{Subject: subjectFor(entries, filed, already, locked, unread, kinds, over, kept != "", subject)}
	lead := leadFor(len(entries), filed, already, locked, unread, kinds, over, kept != "")
	if virus {
		lead = "Your files were not taken: Amazon’s virus check found a virus in your message."
	}

	parts := []string{lead}
	for _, it := range items {
		var lines []string
		for _, s := range []string{it.Name, it.Line, it.Link} {
			if s != "" {
				lines = append(lines, s)
			}
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}
	if kept != "" {
		parts = append(parts, kept)
	}
	l.Text = strings.Join(append(parts, foot), "\n\n") + "\n"

	var b strings.Builder
	// A strings.Builder takes every write and the data fits the template, so
	// this cannot fail.
	_ = page.Execute(&b, struct {
		Lead, Kept, Foot string
		Items            []item
	}{lead, kept, foot, items})
	l.HTML = b.String()
	return l
}

func itemOf(e Entry, base string) item {
	it := item{Name: oneLine(e.Name, nameLength)}
	if it.Name == "" {
		it.Name = "Untitled"
	}
	switch e.What {
	case Virus: // the lead says why
	case Filed:
		var about []string
		if d, err := time.Parse(time.DateOnly, e.Date); err == nil {
			about = append(about, d.Format("2 January 2006"))
		}
		if c := oneLine(e.Collection, shortLength); c != "" {
			about = append(about, c)
		}
		if e.NeedsLook {
			look := "needs a look"
			if len(about) == 0 {
				look = "Needs a look"
			}
			about = append(about, look)
		}
		it.Line = strings.Join(about, " · ")
	case Already:
		it.Line = "Already in Archive, so not filed again."
	case Locked:
		it.Line = "Locked with a password. It is filed once the password is typed in Archive."
	case Large, Size:
		it.Line = "Not read: it is too large. Send it in smaller parts."
	case Kind:
		it.Line = "Archive takes PDFs and photos (JPEG, PNG or HEIC). Save it as a PDF and send it again."
	case Over:
		it.Line = "Not filed: the message held too many files. Send it in another message."
	default:
		it.Line = "Not read: the file may be damaged, or locked in a way Archive cannot open."
	}
	if (e.What == Filed || e.What == Already || e.What == Locked) && e.Document > 0 {
		it.Link = strings.TrimRight(base, "/") + "/#/doc/" + strconv.FormatInt(e.Document, 10)
	}
	return it
}

// How the subjects subjectFor makes begin.
const (
	filedSubject   = "Filed: "
	partSubject    = "Filed in part: "
	alreadySubject = "Already in Archive: "
	nothingSubject = "Nothing filed: "
	waitsSubject   = "Waiting for its password: "
	waitSubject    = "Waiting for their password: "
)

var ownSubject = regexp.MustCompile(`Filed \d+ of \d+: |` + filedSubject + `|` + partSubject + `|` + alreadySubject + `|` + nothingSubject + `|` + waitsSubject + `|` + waitSubject)

// OwnSubject reports a subject that holds one Compose made, such as a
// confirmation's own when it is forwarded.
func OwnSubject(subject string) bool { return ownSubject.MatchString(subject) }

func subjectFor(entries []Entry, filed, already, locked, unread, kinds, over int, kept bool, subject string) string {
	if subject == "" {
		subject = "a message with no subject"
	}
	switch failed := unread + kinds + over; {
	case filed > 0 && kept:
		return partSubject + oneOrMany(entries, Filed, filed)
	case filed > 0 && failed+locked > 0:
		why := count(failed, "file") + " could not be read"
		switch {
		case failed == 0:
			why = waiting(locked)
		case over > 0 || locked > 0:
			why = notFiled(failed + locked)
		case unread == 0:
			why = notTaken(kinds)
		}
		return "Filed " + strconv.Itoa(filed) + " of " + strconv.Itoa(len(entries)) + ": " + strings.ToLower(why[:1]) + why[1:]
	case filed > 0:
		return filedSubject + oneOrMany(entries, Filed, filed)
	case already > 0 && failed+locked == 0 && !kept:
		return alreadySubject + oneOrMany(entries, Already, already)
	case locked > 0 && locked == len(entries) && !kept:
		return are(locked, waitsSubject, waitSubject) + subject
	}
	return nothingSubject + subject
}

// oneOrMany names the only document of its sort, or says how many there are.
func oneOrMany(entries []Entry, what string, n int) string {
	if n > 1 {
		return strconv.Itoa(n) + " documents"
	}
	i := slices.IndexFunc(entries, func(e Entry) bool { return e.What == what })
	if name := oneLine(entries[i].Name, subjectLength); name != "" {
		return name
	}
	return "Untitled"
}

func leadFor(n, filed, already, locked, unread, kinds, over int, kept bool) string {
	switch {
	case kept && n == 0:
		return "Nothing in your message was filed."
	case kinds == n && kept:
		return notTaken(kinds) + "."
	case kinds == n:
		return "Your message held nothing Archive can file."
	}
	if n == 1 {
		switch {
		case filed == 1:
			return "Your document is filed."
		case already == 1:
			return "Your document was already in Archive."
		case locked == 1:
			return "Your file waits for its password."
		case over == 1:
			return "Your file was not filed: the message held too many."
		}
		return "Your file could not be read."
	}
	var says []string
	if filed > 0 {
		says = append(says, count(filed, "document")+are(filed, " is", " are")+" filed.")
	}
	if already > 0 {
		who := count(already, "document")
		if len(says) > 0 {
			who = number(already)
		}
		says = append(says, who+are(already, " was", " were")+" already in Archive.")
	}
	if locked > 0 {
		says = append(says, waiting(locked)+".")
	}
	if unread > 0 {
		says = append(says, count(unread, "file")+" could not be read.")
	}
	if kinds > 0 {
		says = append(says, notTaken(kinds)+".")
	}
	if over > 0 {
		says = append(says, notFiled(over)+": the message held too many.")
	}
	return strings.Join(says, " ")
}

func notTaken(n int) string {
	return count(n, "file") + are(n, " is not a PDF or photo", " are not PDFs or photos")
}

func waiting(n int) string {
	return count(n, "file") + are(n, " waits for its password", " wait for their password")
}

func notFiled(n int) string {
	return count(n, "file") + are(n, " was", " were") + " not filed"
}

// count is "One file", "Two files", "10 files".
func count(n int, noun string) string {
	return number(n) + " " + noun + are(n, "", "s")
}

func are(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// number writes a number as a word up to nine.
func number(n int) string {
	words := [...]string{"One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine"}
	if n >= 1 && n <= len(words) {
		return words[n-1]
	}
	return strconv.Itoa(n)
}

// oneLine makes text from a stranger one visible line of at most max runes.
func oneLine(s string, max int) string {
	s = cleantext.Blanks(s)
	line, cut := cleantext.Cut(s, max)
	if cut {
		return cleantext.Line(s, max-1) + "…"
	}
	return line
}

// No background and no colour on the main text, so that a mail app's dark mode
// can turn it.
var page = template.Must(template.New("letter").Parse(`<!doctype html>
<html lang="en-GB">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body>
<div style="max-width:520px;font-family:-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:16px;line-height:1.5;overflow-wrap:anywhere">
<p style="margin:0 0 20px">{{.Lead}}</p>
{{range .Items}}<div style="padding:14px 0;border-top:1px solid #e2e2e6">
{{if .Link}}<a href="{{.Link}}" style="font-weight:600;color:#8a5300;text-decoration:underline;text-underline-offset:3px">{{.Name}}</a>
{{else if .Name}}<b style="font-weight:600">{{.Name}}</b>
{{end}}{{if .Line}}<p style="margin:0;font-size:14px;color:#5c5c63">{{.Line}}</p>
{{end}}</div>
{{end}}{{if .Kept}}<p style="margin:0;padding:14px 0;border-top:1px solid #e2e2e6">{{.Kept}}</p>
{{end}}<p style="margin:0;padding-top:14px;border-top:1px solid #e2e2e6;font-size:13px;color:#5c5c63">{{.Foot}}</p>
</div>
</body>
</html>
`))
