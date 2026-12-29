// Package wholeword finds a value where a text prints it whole, never as part of
// a longer word or number.
package wholeword

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	amounts "github.com/rossetv/archive/internal/money"
)

// lineHyphen stands in folded text for a hyphen that ends a line, which may or
// may not be part of the value.
const lineHyphen = '\ue000'

// digitSpace stands in a folded value for a space between digits, which a line
// break in a text is not.
const digitSpace = '\ue001'

// Text is a text in the form it is compared in: lower case, without accents,
// with one kind of space, line break, quote and dash.
type Text struct {
	folded     []rune
	start, end []int32 // of each rune in the text it was folded from
}

// Letters that do not decompose into a plain letter and a mark, and the
// ligatures of printed pages.
var plain = map[rune]string{
	'ø': "o", 'ł': "l", 'ß': "ss", 'æ': "ae", 'đ': "d", 'œ': "oe", 'ð': "d", 'þ': "th", 'ħ': "h", 'ı': "i",
	'ﬀ': "ff", 'ﬁ': "fi", 'ﬂ': "fl", 'ﬃ': "ffi", 'ﬄ': "ffl",
}

// New folds s.
func New(s string) Text {
	t := Text{make([]rune, 0, len(s)), make([]int32, 0, len(s)), make([]int32, 0, len(s))}
	add := func(r rune, from, to int) {
		t.folded, t.start, t.end = append(t.folded, r), append(t.start, int32(from)), append(t.end, int32(to)) //nolint:gosec // a page's text is far under 2 GB
	}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		from, to := i, i+size
		i = to
		switch {
		case unicode.IsSpace(r):
			space := ' '
			if strings.ContainsRune("\n\v\f\r\u0085\u2028\u2029", r) {
				space = '\n'
			}
			switch n := len(t.folded); {
			case n == 0 || t.folded[n-1] == lineHyphen:
			case !isSpace(t.folded[n-1]):
				add(space, from, to)
			case space == '\n':
				t.folded[n-1] = space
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
		// Nothing to take apart, so it is added without the work of doing so.
		case r < utf8.RuneSelf:
			add(unicode.ToLower(r), from, to)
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
	if n := len(t.folded); n > 0 && isSpace(t.folded[n-1]) {
		t.folded, t.start, t.end = t.folded[:n-1], t.start[:n-1], t.end[:n-1]
	}
	return t
}

// Wants are values folded once, to be looked for together.
type Wants struct {
	byFirst map[rune][][]rune
}

// Prepare folds each of wants.
func Prepare(wants []string) Wants {
	w := Wants{map[rune][][]rune{}}
	for _, s := range wants {
		if f := New(s).folded; len(f) > 0 {
			for i := 1; i < len(f)-1; i++ {
				if f[i] == ' ' && unicode.IsDigit(f[i-1]) && unicode.IsDigit(f[i+1]) {
					f[i] = digitSpace
				}
			}
			w.byFirst[key(f[0])] = append(w.byFirst[key(f[0])], f)
		}
	}
	return w
}

// key is the rune under which a value that starts with r is kept.
func key(r rune) rune {
	if r == lineHyphen {
		return '-'
	}
	return r
}

// Find returns the bytes of the first place where want stands whole in the text.
func (t Text) Find(want string) (from, to int, ok bool) {
	return t.FindAny(Prepare([]string{want}))
}

// FindAny returns the bytes of the first place where one of wants stands whole
// in the text, reading it once: the longest of those that start there.
func (t Text) FindAny(wants Wants) (from, to int, ok bool) {
	for i, r := range t.folded {
		// Most places are inside a word, where nothing whole can start.
		if i > 0 && wordRune(r) && wordRune(t.folded[i-1]) {
			continue
		}
		end := 0
		for _, w := range wants.byFirst[key(r)] {
			// A match does not begin on the dash that ends the line before it.
			if r == lineHyphen && w[0] != lineHyphen {
				continue
			}
			if j, ok := t.match(i, w); ok && j > end && t.whole(i, j, w) {
				end = j
			}
		}
		if end > 0 {
			return int(t.start[i]), int(t.end[end-1]), true
		}
	}
	return 0, 0, false
}

// money reports whether head ends in a currency's sign or code.
func money(head []rune) bool {
	if head[len(head)-1] == ' ' {
		head = head[:len(head)-1]
	}
	if len(head) > 0 && unicode.Is(unicode.Sc, head[len(head)-1]) {
		return true
	}
	from := len(head)
	for from > 0 && unicode.IsLetter(head[from-1]) {
		from--
	}
	_, _, err := amounts.Parse("1", string(head[from:]))
	return len(head)-from == 3 && err == nil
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
	switch {
	case r == c || hyphen(r) && hyphen(c) || isSpace(r) && isSpace(c) || r == ' ' && c == digitSpace:
		return t.match(i+1, w[1:])
	case r == lineHyphen:
		return t.match(i+1, w)
	case c == lineHyphen:
		return t.match(i, w[1:])
	}
	return 0, false
}

func hyphen(r rune) bool { return r == '-' || r == lineHyphen }

// isSpace reports whether r is one of the two spaces of folded text.
func isSpace(r rune) bool { return r == ' ' || r == '\n' }

// A whole date, as folded text writes one, at the end or the start of a text.
var dateBefore, dateAfter = func() (*regexp.Regexp, *regexp.Regexp) {
	const month = `(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]{0,6}\.?`
	const date = `(?:\d{4}[-/.]\d{1,2}[-/.]\d{1,2}|\d{1,2}[-/.]\d{1,2}[-/.](?:\d{4}|\d{2})|` +
		`\d{1,2}(?:st|nd|rd|th)?(?:[ \n]of)?[- \n]` + month + `,?[- \n](?:\d{4}|\d{2})|` +
		month + `[ \n]\d{1,2}(?:st|nd|rd|th)?,?[ \n]\d{4})`
	return regexp.MustCompile(`(?:^|\D)` + date + `$`), regexp.MustCompile(`^` + date + `(?:\D|$)`)
}()

// maxDate is how many runes a date and the one beside it take at most.
const maxDate = 32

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
	// A dash does part a value from a date on its other side, as in a range.
	within := func(r rune) bool { return r == lineHyphen || strings.ContainsRune(".,/-'", r) }
	if unicode.IsDigit(first) && within(at(i-1)) && unicode.IsDigit(at(i-2)) &&
		(!hyphen(at(i-1)) || !dateBefore.MatchString(string(t.folded[max(0, i-1-maxDate):i-1]))) {
		return false
	}
	if unicode.IsDigit(last) && within(at(j)) && unicode.IsDigit(at(j+1)) &&
		(!hyphen(at(j)) || !dateAfter.MatchString(string(t.folded[j+1:min(len(t.folded), j+1+maxDate)]))) {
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
	// Digits before the space that end another number are no thousands.
	n := digits(i-2, -1)
	ends := strings.ContainsRune(".,/-", at(i-2-n)) && unicode.IsDigit(at(i-3-n))
	if lead == 3 && at(i-1) == ' ' && n >= 1 && n <= 3 && !ends {
		return false
	}
	trail := 0
	for trail < len(w) && unicode.IsDigit(w[len(w)-1-trail]) {
		trail++
	}
	// Three more digits after a space carry on a number that can head thousands:
	// bare digits, money, or one already grouped.
	if trail == 0 || trail > 3 || at(j) != ' ' || digits(j+1, 1) != 3 {
		return true
	}
	head := w[:len(w)-trail]
	grouped := trail == 3 && len(head) > 0 && head[len(head)-1] == digitSpace
	return !grouped && len(head) > 0 && !money(head)
}
