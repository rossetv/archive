// Package wholeword finds a value where a text prints it whole, never as part of
// a longer word or number.
package wholeword

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// lineHyphen stands in folded text for a hyphen that ends a line, which may or
// may not be part of the value.
const lineHyphen = '\ue000'

// Text is a text in the form it is compared in: lower case, without accents,
// with one kind of space, quote and dash.
type Text struct {
	folded     []rune
	start, end []int // of each rune in the text it was folded from
}

// Letters that do not decompose into a plain letter and a mark, and the
// ligatures of printed pages.
var plain = map[rune]string{
	'ø': "o", 'ł': "l", 'ß': "ss", 'æ': "ae", 'đ': "d", 'œ': "oe", 'ð': "d", 'þ': "th", 'ħ': "h", 'ı': "i",
	'ﬀ': "ff", 'ﬁ': "fi", 'ﬂ': "fl", 'ﬃ': "ffi", 'ﬄ': "ffl",
}

// New folds s.
func New(s string) Text {
	var t Text
	add := func(r rune, from, to int) {
		t.folded, t.start, t.end = append(t.folded, r), append(t.start, from), append(t.end, to)
	}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		from, to := i, i+size
		i = to
		switch {
		case unicode.IsSpace(r):
			if n := len(t.folded); n > 0 && t.folded[n-1] != ' ' && t.folded[n-1] != lineHyphen {
				add(' ', from, to)
			}
		// The marks that may end a line's hyphen in a PDF's own text.
		case r == 2 || r == '\ufffe':
			add(lineHyphen, from, to)
		case r == '\u2212' || unicode.Is(unicode.Pd, r):
			rest := strings.TrimLeft(s[to:], " \t\u00a0")
			if rest != "" && (rest[0] == '\n' || rest[0] == '\r') {
				add(lineHyphen, from, to)
			} else {
				add('-', from, to)
			}
		case strings.ContainsRune("\u2019\u2018\u02bc\u201b\uff07", r):
			add('\'', from, to)
		case strings.ContainsRune("\u201c\u201d\u201e\u00ab\u00bb", r):
			add('"', from, to)
		// Soft hyphens, joiners and the like show nothing.
		case r == 0 || r == '\u00ad' || r >= '\u200b' && r <= '\u200d' || r == '\ufeff':
		default:
			for _, d := range norm.NFD.String(s[from:to]) {
				if d >= 0x300 && d <= 0x36f {
					continue
				}
				d = unicode.ToLower(d)
				if as, ok := plain[d]; ok {
					for _, p := range as {
						add(p, from, to)
					}
					continue
				}
				add(d, from, to)
			}
		}
	}
	if n := len(t.folded); n > 0 && t.folded[n-1] == ' ' {
		t.folded, t.start, t.end = t.folded[:n-1], t.start[:n-1], t.end[:n-1]
	}
	return t
}

// Find returns the bytes of the first place where want stands whole in the text.
func (t Text) Find(want string) (from, to int, ok bool) {
	w := New(want).folded
	if len(w) == 0 {
		return 0, 0, false
	}
	for i := range t.folded {
		if j, ok := t.match(i, w); ok && t.whole(i, j, w) {
			return t.start[i], t.end[j-1], true
		}
	}
	return 0, 0, false
}

// match reports where the text's runes from i stop reading as w.
func (t Text) match(i int, w []rune) (int, bool) {
	if len(w) == 0 {
		return i, true
	}
	if i >= len(t.folded) {
		return 0, false
	}
	r, c := t.folded[i], w[0]
	hyphen := func(r rune) bool { return r == '-' || r == lineHyphen }
	switch {
	case r == c || hyphen(r) && hyphen(c):
		return t.match(i+1, w[1:])
	case r == lineHyphen:
		return t.match(i+1, w)
	case c == lineHyphen:
		return t.match(i, w[1:])
	}
	return 0, false
}

func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

// whole reports whether the runes i to j, which read as w, are not part of a
// longer word or number.
func (t Text) whole(i, j int, w []rune) bool {
	at := func(k int) rune {
		if k < 0 || k >= len(t.folded) {
			return ' '
		}
		return t.folded[k]
	}
	first, last := w[0], w[len(w)-1]
	// Within a word broken at a line's end.
	if wordRune(first) && at(i-1) == lineHyphen && wordRune(at(i-2)) && unicode.IsLetter(first) ||
		wordRune(last) && at(j) == lineHyphen && wordRune(at(j+1)) {
		return false
	}
	if wordRune(first) && wordRune(at(i-1)) || wordRune(last) && wordRune(at(j)) {
		return false
	}
	// A point, comma, stroke, dash or apostrophe between digits does not end a number.
	within := func(r rune) bool { return r == lineHyphen || strings.ContainsRune(".,/-'", r) }
	if unicode.IsDigit(first) && within(at(i-1)) && unicode.IsDigit(at(i-2)) ||
		unicode.IsDigit(last) && within(at(j)) && unicode.IsDigit(at(j+1)) {
		return false
	}
	// Nor does a space between thousands.
	digits := func(k, step int) (n int) {
		for unicode.IsDigit(at(k + n*step)) {
			n++
		}
		return n
	}
	lead := 0
	for lead < len(w) && unicode.IsDigit(w[lead]) {
		lead++
	}
	if lead == 3 && at(i-1) == ' ' && digits(i-2, -1) >= 1 && digits(i-2, -1) <= 3 {
		return false
	}
	trail := 0
	for trail < len(w) && unicode.IsDigit(w[len(w)-1-trail]) {
		trail++
	}
	return trail != 3 || len(w) == trail || w[len(w)-1-trail] != ' ' || at(j) != ' ' || digits(j+1, 1) != 3
}
