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
			t.add(Norm(id))
		}
	}
	return t.scan(text)
}

// Printed reports whether text prints id, however short it is.
func Printed(text, id string) bool {
	var t trie
	t.add(Norm(id))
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

// BadIBAN reports whether id has the form and length of an IBAN and its check
// digits are wrong.
func BadIBAN(id string) bool {
	s := Norm(id)
	if len(s) < 15 || len(s) > 34 || !letter(s[0]) || !letter(s[1]) || !digit(s[2]) || !digit(s[3]) {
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

// trie holds normalised IDs, so that the text is read once however many there are.
type trie struct {
	next map[rune]*trie
	end  bool
}

func (t *trie) add(norm string) {
	if norm == "" {
		return
	}
	for _, r := range norm {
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
	t.end = true
}

// scan returns how text prints each ID in the trie. A printed ID starts and ends
// at a word's edge and holds no two joiners together.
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
		node, joined := t, false
		for i, r := range text[start:] {
			if joiner(r) {
				if joined {
					break
				}
				joined = true
				continue
			}
			joined = false
			if node = node.next[unicode.ToUpper(r)]; node == nil {
				break
			}
			end := start + i + utf8.RuneLen(r)
			after, _ := utf8.DecodeRuneInString(text[end:])
			if node.end && !seen[node] && (!wordRune(r) || !wordRune(after)) {
				seen[node] = true
				found = append(found, text[start:end])
			}
		}
	}
	return found
}
