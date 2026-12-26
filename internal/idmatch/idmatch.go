// Package idmatch finds IDs, such as account numbers, in a document's text. Two
// IDs are the same when they differ only in spaces, dashes, dots or capitals.
package idmatch

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Norm is the form in which IDs are compared.
func Norm(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || dashOrDot(r) {
			return -1
		}
		return unicode.ToUpper(r)
	}, s)
}

// Searchable reports whether id is looked for in text: a shorter or word-like
// one turns up where nobody meant it.
func Searchable(id string) bool {
	var chars, digits int
	for _, r := range id {
		if unicode.IsDigit(r) {
			digits++
		}
		if unicode.IsDigit(r) || unicode.IsLetter(r) {
			chars++
		}
	}
	return chars >= 6 && digits >= 3
}

// Find returns those of the known IDs that are Searchable and that text prints,
// each once, spelled as text first prints it, in the order they start.
func Find(text string, known []string) []string {
	var t trie
	for _, id := range known {
		if Searchable(id) {
			t.add(id)
		}
	}
	return t.scan(text)
}

// Printed reports whether text prints id, however short it is.
func Printed(text, id string) bool {
	var t trie
	t.add(id)
	return len(t.scan(text)) > 0
}

// Near reports whether one character put in, left out or changed, or two
// neighbours swapped, turns a into b. Short IDs are never near each other.
func Near(a, b string) bool {
	x, y := []rune(Norm(a)), []rune(Norm(b))
	if len(x) > len(y) {
		x, y = y, x
	}
	if len(x) < 6 || len(y)-len(x) > 1 {
		return false
	}
	i := 0
	for i < len(x) && x[i] == y[i] {
		i++
	}
	if len(x) < len(y) {
		return string(x[i:]) == string(y[i+1:])
	}
	if i == len(x) {
		return false
	}
	if string(x[i+1:]) == string(y[i+1:]) {
		return true
	}
	return i+1 < len(x) && x[i] == y[i+1] && x[i+1] == y[i] && string(x[i+2:]) == string(y[i+2:])
}

// ibanLength is the length of an IBAN by country, from the ISO 13616 registry.
var ibanLength = map[string]int{
	"AD": 24, "AE": 23, "AL": 28, "AT": 20, "AZ": 28, "BA": 20, "BE": 16, "BG": 22, "BH": 22, "BI": 27,
	"BR": 29, "BY": 28, "CH": 21, "CR": 22, "CY": 28, "CZ": 24, "DE": 22, "DJ": 27, "DK": 18, "DO": 28,
	"EE": 20, "EG": 29, "ES": 24, "FI": 18, "FK": 18, "FO": 18, "FR": 27, "GB": 22, "GE": 22, "GI": 23,
	"GL": 18, "GR": 27, "GT": 28, "HN": 28, "HR": 21, "HU": 28, "IE": 22, "IL": 23, "IQ": 23, "IS": 26,
	"IT": 27, "JO": 30, "KW": 30, "KZ": 20, "LB": 28, "LC": 32, "LI": 21, "LT": 20, "LU": 20, "LV": 21,
	"LY": 25, "MC": 27, "MD": 24, "ME": 22, "MK": 19, "MN": 20, "MR": 27, "MT": 31, "MU": 30, "NI": 28,
	"NL": 18, "NO": 15, "OM": 23, "PK": 24, "PL": 28, "PS": 29, "PT": 25, "QA": 29, "RO": 24, "RS": 22,
	"RU": 33, "SA": 24, "SC": 31, "SD": 18, "SE": 24, "SI": 19, "SK": 24, "SM": 27, "SO": 23, "ST": 25,
	"SV": 28, "TL": 23, "TN": 24, "TR": 26, "UA": 29, "VA": 22, "VG": 24, "XK": 20, "YE": 30,
}

// BadIBAN reports whether id has the country, length and form of an IBAN and its
// check digits are wrong.
func BadIBAN(id string) bool {
	s := Norm(id)
	if len(s) < 4 || len(s) != ibanLength[s[:2]] || !digit(s[2]) || !digit(s[3]) {
		return false
	}
	// ISO 13616: the first four characters go to the end, a letter counts as
	// 10 to 35, and the number so written leaves 1 when divided by 97.
	mod := 0
	for _, c := range []byte(s[4:] + s[:4]) {
		switch {
		case digit(c):
			mod = (mod*10 + int(c-'0')) % 97
		case letter(c):
			mod = (mod*100 + int(c-'A') + 10) % 97
		default:
			return false
		}
	}
	return mod != 1
}

func letter(c byte) bool { return c >= 'A' && c <= 'Z' }

func digit(c byte) bool { return c >= '0' && c <= '9' }

func dashOrDot(r rune) bool { return r == '.' || r == '−' || unicode.Is(unicode.Pd, r) }

// joiner reports whether r may stand, alone, inside a printed ID. A line break
// may not, or numbers in a column would join.
func joiner(r rune) bool { return dashOrDot(r) || r == '\t' || unicode.Is(unicode.Zs, r) }

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) }

// wide reports whether r may stand with others between two parts of an ID. A tab
// or a dot may only stand alone: it ends a column or a sentence.
func wide(r rune) bool { return r != '.' && r != '\t' && joiner(r) }

// maxRun is how many joiners may stand together inside a printed ID.
const maxRun = 3

// partOfLonger reports whether one space or dash joins text[start:end] to more
// digits of the same number, such as a card's. An amount or a date beside it is
// not more of it. Before it only a group of four or more counts: a sort code or
// a page number often stands there.
func partOfLonger(text string, start, end int) bool {
	first, _ := utf8.DecodeRuneInString(text[start:end])
	last, _ := utf8.DecodeLastRuneInString(text[start:end])
	if r, width := utf8.DecodeRuneInString(text[end:]); unicode.IsDigit(last) && wide(r) {
		rest := text[end+width:]
		beyond := strings.TrimLeftFunc(rest, unicode.IsDigit)
		next, width := utf8.DecodeRuneInString(beyond)
		after, _ := utf8.DecodeRuneInString(beyond[min(width, len(beyond)):])
		if len(beyond) < len(rest) && !wordRune(next) && (!figureMark(next) || !unicode.IsDigit(after)) {
			return true
		}
	}
	if r, width := utf8.DecodeLastRuneInString(text[:start]); unicode.IsDigit(first) && wide(r) {
		rest := text[:start-width]
		beyond := strings.TrimRightFunc(rest, unicode.IsDigit)
		prev, width := utf8.DecodeLastRuneInString(beyond)
		before, _ := utf8.DecodeLastRuneInString(beyond[:max(len(beyond)-width, 0)])
		return utf8.RuneCountInString(rest[len(beyond):]) >= 4 && !wordRune(prev) && (!figureMark(prev) || !unicode.IsDigit(before))
	}
	return false
}

// figureMark reports whether r holds the parts of an amount or a date together.
func figureMark(r rune) bool { return strings.ContainsRune(".,/:", r) }

// trie holds normalised IDs, so that the text is read once however many there are.
type trie struct {
	next map[rune]*trie
	end  bool
	// parted says an ID was written with a joiner after this character, so it
	// may be printed with several there.
	parted bool
}

func (t *trie) add(id string) {
	root := t
	for _, r := range id {
		if unicode.IsSpace(r) || dashOrDot(r) {
			t.parted = t != root
			continue
		}
		r = unicode.ToUpper(r)
		if t.next == nil {
			t.next = map[rune]*trie{}
		}
		child := t.next[r]
		if child == nil {
			child = &trie{}
			t.next[r] = child
		}
		t = child
	}
	t.end = t != root
}

// scan returns how text prints each ID in the trie. A printed ID starts and ends
// at a word's edge. It holds several joiners together only where it was written
// with one.
func (t *trie) scan(text string) []string {
	var found []string
	seen := map[*trie]bool{}
	var prev rune
	for start, first := range text {
		inWord := wordRune(prev) && wordRune(first)
		prev = first
		if inWord || joiner(first) {
			continue
		}
		node, run, narrow := t, 0, false
		for i, r := range text[start:] {
			if joiner(r) {
				run++
				narrow = narrow || !wide(r)
				if run > 1 && (run > maxRun || narrow || !node.parted) {
					break
				}
				continue
			}
			run, narrow = 0, false
			if node = node.next[unicode.ToUpper(r)]; node == nil {
				break
			}
			// A bad byte reads as U+FFFD but is one byte wide, not three.
			_, width := utf8.DecodeRuneInString(text[start+i:])
			end := start + i + width
			after, _ := utf8.DecodeRuneInString(text[end:])
			if node.end && !seen[node] && (!wordRune(r) || !wordRune(after)) &&
				(!Searchable(text[start:end]) || !partOfLonger(text, start, end)) {
				seen[node] = true
				found = append(found, text[start:end])
			}
		}
	}
	return found
}
