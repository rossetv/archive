package ses

import (
	"regexp"
	"strings"

	"github.com/emersion/go-message"
)

// Amazon writes its own block of fields at the top of each message, ending in a
// receipt. A sender can type the same fields, which stay below it, so nothing
// from the first receipt down is read.

// Verdict is what Amazon found about a message's sender. Domains are lower-cased.
type Verdict struct {
	// DMARC is Amazon's word, such as "pass" or "none", and "" when it gave none.
	DMARC string
	// From is the domain the DMARC result is about.
	From string
	// DKIM holds the domains of the signatures that passed.
	DKIM []string
}

const (
	receipt      = "X-SES-RECEIPT"
	resultsField = "Authentication-Results"
	virusField   = "X-SES-Virus-Verdict"
	// value is a domain, or anything before its last @ and a domain after it.
	value = `(?:[^ ;"]*@)?([A-Za-z0-9.-]+)`
)

var (
	dkimLine  = regexp.MustCompile(`^ dkim=([a-z]+)(?: header\.i=` + value + `)?;$`)
	dmarcLine = regexp.MustCompile(`^ dmarc=([a-z]+)(?: header\.from=` + value + `)?;$`)
	forLine   = regexp.MustCompile(`^ for ([!#-:=?-~]+@[A-Za-z0-9.-]+);$`)
)

type field struct{ key, raw string }

// block gives the fields above the first receipt, and false when there is no
// receipt as Amazon writes it.
func block(h message.Header) ([]field, bool) {
	var out []field
	for f := h.Fields(); f.Next(); {
		raw, err := f.Raw()
		if err != nil {
			return nil, false
		}
		if strings.EqualFold(f.Key(), receipt) {
			return out, strings.HasPrefix(string(raw), receipt+":")
		}
		out = append(out, field{f.Key(), string(raw)})
	}
	return nil, false
}

// lines splits a field on LF alone, so that a bare CR stays inside its line.
func lines(raw string) []string {
	out := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	for i := range out {
		out[i] = strings.TrimSuffix(out[i], "\r")
	}
	return out
}

// ReadVerdict gives Amazon's verdict on the sender, and false when it is missing
// or unclear. The sender chooses parts of the field, so anything that departs
// from the shape Amazon writes makes all of it unclear.
func ReadVerdict(h message.Header) (Verdict, bool) {
	fields, ok := block(h)
	if !ok {
		return Verdict{}, false
	}
	var found []string
	for _, f := range fields {
		if strings.EqualFold(f.key, resultsField) {
			found = append(found, f.raw)
		}
	}
	if len(found) != 1 {
		return Verdict{}, false
	}
	l := lines(found[0])
	if len(l) < 2 || l[0] != resultsField+": amazonses.com;" {
		return Verdict{}, false
	}
	for _, line := range l {
		for i := 0; i < len(line); i++ {
			if line[i] < ' ' || line[i] > '~' {
				return Verdict{}, false
			}
		}
	}
	// The spf line holds what the sender typed, and is not read.
	if !strings.HasPrefix(l[1], " spf=") || !strings.HasSuffix(l[1], ";") {
		return Verdict{}, false
	}
	var v Verdict
	for _, line := range l[2:] {
		if m := dkimLine.FindStringSubmatch(line); m != nil && (m[2] != "" || m[1] != "pass") {
			if m[1] == "pass" {
				v.DKIM = append(v.DKIM, strings.ToLower(m[2]))
			}
			continue
		}
		if m := dmarcLine.FindStringSubmatch(line); m != nil && v.DMARC == "" && (m[2] != "" || m[1] != "pass") {
			v.DMARC, v.From = m[1], strings.ToLower(m[2])
			continue
		}
		return Verdict{}, false
	}
	return v, true
}

// Virus is what Amazon's virus scan found.
type Virus int

const (
	// VirusNone: the message passed, or no scan was asked for.
	VirusNone Virus = iota
	// VirusFound: the message holds a virus.
	VirusFound
	// VirusUnsure: Amazon could not tell.
	VirusUnsure
)

// ReadVirus gives Amazon's virus verdict. A block that says nothing of a virus
// is VirusNone; one that says it in any way but Amazon's one line with one of
// its words is VirusUnsure.
func ReadVirus(h message.Header) Virus {
	fields, ok := block(h)
	if !ok {
		return VirusNone
	}
	var found []string
	for _, f := range fields {
		if strings.EqualFold(f.key, virusField) {
			found = append(found, f.raw)
		}
	}
	switch {
	case len(found) == 0:
		return VirusNone
	case len(found) > 1:
		return VirusUnsure
	}
	l := lines(found[0])
	if len(l) != 1 {
		return VirusUnsure
	}
	switch l[0] {
	case virusField + ": PASS", virusField + ": DISABLED":
		return VirusNone
	case virusField + ": FAIL":
		return VirusFound
	}
	// GRAY, PROCESSING_FAILED, and any word not known.
	return VirusUnsure
}

// SentFor gives the address Amazon says it took the message in for, lower-cased,
// or "" when its block does not say.
func SentFor(h message.Header) string {
	fields, ok := block(h)
	if !ok {
		return ""
	}
	for _, f := range fields {
		if !strings.EqualFold(f.key, "Received") {
			continue
		}
		// Only a line of its own counts: the first holds the server's name, which the sender chooses.
		var found []string
		for _, line := range lines(f.raw) {
			if m := forLine.FindStringSubmatch(line); m != nil {
				found = append(found, strings.ToLower(m[1]))
			}
		}
		if len(found) != 1 {
			return ""
		}
		return found[0]
	}
	return ""
}
