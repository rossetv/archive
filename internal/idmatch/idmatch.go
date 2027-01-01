// Package idmatch finds IDs, such as account numbers, in a document's text. Two
// IDs are the same when they differ only in spaces, dashes, dots or capitals.
package idmatch

import (
	"regexp"
	"slices"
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
	return t.scan(text, false)
}

// Printed reports whether text prints id, however short it is.
func Printed(text, id string) bool {
	var t trie
	t.add(id)
	return len(t.scan(text, false)) > 0
}

// PrintedApart is Printed for an ID that is not merely the end of an IBAN.
func PrintedApart(text, id string) bool {
	var t trie
	t.add(id)
	return len(t.scan(text, true)) > 0
}

// Matcher is Find for many texts, and for IDs too short to be Searchable.
type Matcher struct{ t trie }

func NewMatcher(ids []string) *Matcher {
	var m Matcher
	for _, id := range ids {
		m.t.add(id)
	}
	return &m
}

// Find returns the IDs that text prints, each once, spelled as it first does.
func (m *Matcher) Find(text string) []string { return m.t.scan(text, false) }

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
// at a word's edge, and is no mere part of a payment card's number or of an IBAN,
// but for the account number that ends one, unless apart is set. It holds several
// joiners together only where it was written with one.
func (t *trie) scan(text string, apart bool) []string {
	var found []string
	var ibans []group
	looked := false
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
			if !node.end || seen[node] || wordRune(r) && wordRune(after) {
				continue
			}
			if !looked {
				ibans, looked = printedIBANs(text), true
			}
			if !partOfCard(text, start, end) && !partOfIBAN(text, ibans, group{start, end}, apart) {
				seen[node] = true
				found = append(found, text[start:end])
			}
		}
	}
	return found
}

var ibanStart = regexp.MustCompile(`(?i)[A-Z]{2}[0-9]{2}`)

// printedIBANs finds the IBANs in text whose check digits add up.
func printedIBANs(text string) (out []group) {
	for _, at := range ibanStart.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:at[0]])
		left := ibanLength[strings.ToUpper(text[at[0]:at[0]+2])]
		if left == 0 || wordRune(before) {
			continue
		}
		end, run := at[0], 0
		for i, r := range text[at[0]:] {
			if joiner(r) && run < maxRun {
				run++
				continue
			}
			if left == 0 || !wordRune(r) {
				break
			}
			left, run, end = left-1, 0, at[0]+i+utf8.RuneLen(r)
		}
		after, _ := utf8.DecodeRuneInString(text[end:])
		if left == 0 && !wordRune(after) && !BadIBAN(text[at[0]:end]) {
			out = append(out, group{at[0], end})
		}
	}
	return out
}

// afterNumber matches the country of an IBAN and what follows the account's number
// in it, where that is not its end: zeros, the holder's own ID or a currency.
var afterNumber = regexp.MustCompile(`^(?:HU0{8}|IS.{10}|MU.{6}|SC.{3})$`)

// partOfIBAN reports whether g is some of the characters of one of the IBANs. The
// end of one is the account's number, unless it is so short that it is only the
// last of its groups; with apart set it counts as a part too.
func partOfIBAN(text string, ibans []group, g group, apart bool) bool {
	return slices.ContainsFunc(ibans, func(i group) bool {
		inside := g.start >= i.start && g.end <= i.end && g != i
		if inside && afterNumber.MatchString(Norm(text[i.start:i.start+2]+text[g.end:i.end])) {
			return false
		}
		return inside && (apart || g.end != i.end || utf8.RuneCountInString(Norm(text[g.start:g.end])) <= 6)
	})
}

// cards are the groups a payment card's number is printed in, the last two with
// no gap: an ID stands in one of those only where the rest is masked.
var cards = [][]int{{4, 4, 4, 4}, {4, 4, 4, 4, 3}, {4, 6, 5}, {4, 6, 4}, {16}, {15}}

// ibanBefore finds, right before a number, the start of the IBAN it ends.
var ibanBefore = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])([A-Z]{2})[0-9]{2}(?:.[A-Z0-9]{4})*.$`)

// group is a run of digits, some of them masked, in a text.
type group struct{ start, end int }

// partOfCard reports whether text[start:end] is some of the digits of a payment
// card's number. An account's number too has others beside it, so the whole run
// must have a card's groups, all parted alike, and pass as a card's number.
func partOfCard(text string, start, end int) bool {
	digits := 0
	for _, r := range text[start:end] {
		if !cardRune(r) && !joiner(r) {
			return false
		}
		if unicode.IsDigit(r) {
			digits++
		}
	}
	// The few digits that a masked card shows are what it is known by.
	if digits < 6 {
		return false
	}
	before, _ := previousGroup(text, start)
	after, _ := nextGroup(text, end)
	for _, gap := range []string{before, after, ""} {
		if inCardParted(text, start, end, gap) {
			return true
		}
	}
	return false
}

// inCardParted is partOfCard for a number whose groups have this gap.
func inCardParted(text string, start, end int, gap string) bool {
	own := group{len(strings.TrimRightFunc(text[:start], cardRune)), start}
	own.end = own.start + groupLength(text[own.start:])
	run := []group{own}
	for run[len(run)-1].end < end {
		between, g := nextGroup(text, run[len(run)-1].end)
		if between != gap {
			return false
		}
		run = append(run, g)
	}
	if cardShaped(text, run) && run[0].start == start && run[len(run)-1].end == end {
		return false // the ID is the whole number
	}
	first, last := 0, len(run)
	// A few more than a card has are enough to see that it is none.
	for range 6 {
		between, g := nextGroup(text, run[len(run)-1].end)
		if gap == "" || between != gap || g.start == g.end || carriesOn(text, g, gap) {
			break
		}
		run = append(run, g)
	}
	for range 6 {
		between, g := previousGroup(text, run[0].start)
		if gap == "" || between != gap || g.start == g.end || carriesOn(text, g, gap) {
			break
		}
		run = slices.Insert(run, 0, g)
		first, last = first+1, last+1
	}
	// A year may stand beside a number of twelve digits.
	if len(run) == last-first+1 && (first == 1 && year(text, run[0]) || first == 0 && year(text, run[last])) {
		return false
	}
	if loc := ibanBefore.FindStringSubmatch(text[max(0, run[0].start-maxIBANPrint):run[0].start]); loc != nil && ibanLength[strings.ToUpper(loc[1])] > 0 {
		return false
	}
	// What stands beside a card's number may be parted from it as its groups are.
	beside := func(g group) bool { return runes(text, g) < 4 || year(text, g) }
	for from := 0; ; from++ {
		for to := len(run); ; to-- {
			if isCard(text, run[from:to]) {
				return true
			}
			if to == last || !beside(run[to-1]) {
				break
			}
		}
		if from == first || !beside(run[from]) {
			return false
		}
	}
}

// maxIBANPrint is how many bytes before a number an IBAN that it ends can start.
const maxIBANPrint = 40

func cardRune(r rune) bool { return unicode.IsDigit(r) || strings.ContainsRune("*•●xX", r) }

func runes(text string, g group) int { return utf8.RuneCountInString(text[g.start:g.end]) }

// isCard reports whether run is a payment card's number. Two numbers side by side
// may have a card's groups, so what is not masked must start as cards do, with 2
// to 6, and have a right check digit, by ISO/IEC 7812.
func isCard(text string, run []group) bool {
	if !cardShaped(text, run) {
		return false
	}
	var digits []byte
	for _, g := range run {
		for _, r := range text[g.start:g.end] {
			if !unicode.IsDigit(r) {
				return true
			}
			if r > '9' {
				return false
			}
			digits = append(digits, byte(r-'0'))
		}
	}
	sum := 0
	for i, d := range digits {
		if (len(digits)-i)%2 == 0 {
			d = d*2/10 + d*2%10
		}
		sum += int(d)
	}
	return digits[0] >= 2 && digits[0] <= 6 && sum%10 == 0
}

func cardShaped(text string, run []group) bool {
	return slices.ContainsFunc(cards, func(card []int) bool {
		return slices.EqualFunc(card, run, func(n int, g group) bool { return n == runes(text, g) })
	})
}

func year(text string, g group) bool {
	s := text[g.start:g.end]
	return len(s) == 4 && (s[:2] == "19" || s[:2] == "20")
}

func groupLength(text string) int { return len(text) - len(strings.TrimLeftFunc(text, cardRune)) }

// nextGroup returns the group after text[:at] and the gap before it.
func nextGroup(text string, at int) (gap string, g group) {
	for i, r := range text[at:] {
		if !joiner(r) || utf8.RuneCountInString(gap) == maxRun {
			start := at + i
			return gap, group{start, start + groupLength(text[start:])}
		}
		gap += plainJoiner(r)
	}
	return gap, group{len(text), len(text)}
}

// previousGroup returns the group before text[at:] and the gap after it.
func previousGroup(text string, at int) (gap string, g group) {
	for at > 0 && utf8.RuneCountInString(gap) < maxRun {
		r, width := utf8.DecodeLastRuneInString(text[:at])
		if !joiner(r) {
			break
		}
		gap, at = plainJoiner(r)+gap, at-width
	}
	return gap, group{len(strings.TrimRightFunc(text[:at], cardRune)), at}
}

// plainJoiner writes every space and every dash in one way.
func plainJoiner(r rune) string {
	switch {
	case r == '.' || r == '\t':
		return string(r)
	case dashOrDot(r):
		return "-"
	}
	return " "
}

// carriesOn reports whether g is only part of a word, an amount, a date or a
// time. The gap between a number's groups does not make it so.
func carriesOn(text string, g group, gap string) bool {
	mark := func(r rune) bool {
		return strings.ContainsRune(".,/:'’", r) || dashOrDot(r)
	}
	joined := func(near, far rune) bool {
		return wordRune(near) || unicode.Is(unicode.Sc, near) || mark(near) && unicode.IsDigit(far) && (!joiner(near) || plainJoiner(near) != gap)
	}
	near, width := utf8.DecodeRuneInString(text[g.end:])
	far, _ := utf8.DecodeRuneInString(text[g.end+width:])
	if joined(near, far) {
		return true
	}
	near, width = utf8.DecodeLastRuneInString(text[:g.start])
	far, _ = utf8.DecodeLastRuneInString(text[:g.start-width])
	return joined(near, far)
}
