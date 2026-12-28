// Package textcheck decides whether the text layer of a PDF can be trusted,
// or whether the document should be read from page images instead.
package textcheck

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// minCharsPerPage: below this average a PDF is a scan or nearly blank.
	minCharsPerPage = 20
	// maxBadRatio: replacement, private-use and control characters in a
	// healthy text layer are essentially absent.
	maxBadRatio = 0.02
	// minWordCharRatio: prose, tables and invoices are mostly letters and digits.
	minWordCharRatio = 0.6
	// maxLetterRun: a run of letters this long means spaces were lost.
	maxLetterRun = 40
	// maxLongRuns: tolerates one stray long token such as a pasted hash.
	maxLongRuns = 1
	// minTokensForSpread and maxSingleCharRatio catch text split into single
	// letters, which is how scrambled glyph order shows up.
	minTokensForSpread = 20
	maxSingleCharRatio = 0.5
	// maxStampChars: a page under a picture with fewer characters than this may
	// be a scan that carries only a stamp or a typed footer.
	maxStampChars = 300
)

// A semicolon between two lowercase letters does not occur in prose; it is how
// macOS Quartz mangles the "ti" ligature ("mee;ng") when it writes the text
// layer. Mangling hits many words, whereas a delimiter in a few table rows
// ("Qty;Price") hits few, so only a share of the tokens counts.
var mangledLigature = regexp.MustCompile(`[a-z];[a-z]`)

// maxLigatureRatio is the share of tokens with a mangled ligature above which
// the text layer is rejected.
const maxLigatureRatio = 0.02

const reasonShort = "almost no text"

// NeedsReading says, for each page, whether its text layer should be replaced
// by a read of the page image. A page with a good layer keeps it. A page with
// a bad layer is read. A page with almost no text ("Page 3 of 3", a blank
// sheet) is read when the document is not born-digital, that is when fewer
// than half its pages have a good layer, as in a scan, or when scanned says
// the page holds a picture: a scan stapled to a typed letter. A page with a
// good but very short layer is read when it holds a picture, since the layer
// may be only a stamp on a scan. scanned is asked only about these two kinds
// of page, and may be nil.
func NeedsReading(pages []string, scanned func(i int) bool) []bool {
	good, short := make([]bool, len(pages)), make([]bool, len(pages))
	nGood := 0
	for i, p := range pages {
		ok, reason := Usable([]string{p})
		good[i], short[i] = ok, !ok && reason == reasonShort
		if ok {
			nGood++
		}
	}
	born := nGood*2 >= len(pages)
	need := make([]bool, len(pages))
	picture := func(i int) bool { return scanned != nil && scanned(i) }
	for i, p := range pages {
		if good[i] {
			need[i] = utf8.RuneCountInString(strings.Join(strings.Fields(p), "")) < maxStampChars && picture(i)
		} else {
			need[i] = !short[i] || !born || picture(i)
		}
	}
	return need
}

// Cut is the first size bytes of s, less a character the cut goes through.
func Cut(s string, size int) string {
	if len(s) <= size {
		return s
	}
	return strings.ToValidUTF8(s[:max(size, 0)], "")
}

// Typed reports whether the page holds typed text worth keeping: any that is
// not garbled, however short.
func Typed(page string) bool {
	ok, reason := Usable([]string{page})
	return strings.TrimSpace(page) != "" && (ok || reason == reasonShort)
}

// Usable reports whether the page texts can stand as the document's text.
// When not, reason says why.
func Usable(pages []string) (ok bool, reason string) {
	if len(pages) == 0 {
		return false, "no pages"
	}
	var nonSpace, bad, wordChars, letterRun, longRuns, tokens, single, mangled int
	var firstMangled string
	endRun := func() {
		if letterRun > maxLetterRun {
			longRuns++
		}
		letterRun = 0
	}
	for _, p := range pages {
		for _, r := range p {
			switch {
			case unicode.IsSpace(r):
				endRun()
				continue
			case r == unicode.ReplacementChar || unicode.Is(unicode.Co, r) || unicode.IsControl(r):
				bad++
			case unicode.IsLetter(r) || unicode.IsDigit(r):
				wordChars++
			}
			nonSpace++
			if unicode.IsLetter(r) {
				letterRun++
			} else {
				endRun()
			}
		}
		endRun()
		for _, w := range strings.Fields(p) {
			tokens++
			if len([]rune(w)) == 1 {
				single++
			}
			if mangledLigature.MatchString(w) {
				mangled++
				if firstMangled == "" {
					firstMangled = w
				}
			}
		}
	}
	if nonSpace < minCharsPerPage*len(pages) {
		return false, reasonShort
	}
	if float64(bad)/float64(nonSpace) > maxBadRatio {
		return false, "garbled characters"
	}
	if float64(wordChars)/float64(nonSpace) < minWordCharRatio {
		return false, "mostly symbols"
	}
	if longRuns > maxLongRuns {
		return false, "words run together"
	}
	if tokens >= minTokensForSpread && float64(single)/float64(tokens) > maxSingleCharRatio {
		return false, "letters out of order"
	}
	if float64(mangled)/float64(tokens) > maxLigatureRatio {
		return false, fmt.Sprintf("mangled ligatures (%q)", firstMangled)
	}
	return true, ""
}
