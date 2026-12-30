// Package samepaper tells whether two readings are of the very same paper, such
// as one letter scanned twice. It errs towards saying they are not: a pair that
// is missed costs little, two different papers taken for one a lot.
package samepaper

import (
	"encoding/binary"
	"hash/fnv"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/rossetv/archive/internal/db"
)

const (
	minWords     = 40
	runWords     = 3
	sketchSize   = 256
	printVersion = 1

	// Near is looser than Same, since it only estimates from a print.
	nearRuns = 0.70
	sameRuns = 0.80
	// With no number to tell two forms apart, the wording must say more.
	sameRunsNoNumbers = 0.92
	// Among fewer numbers, one of its own on each side says too much.
	manyNumbers = 20
)

// Digit is one number the two readings give differently by a single digit: a
// misread, or a real difference that only looking at the pages can settle.
type Digit struct {
	A, B         string // as written
	PageA, PageB int    // counted from 1
}

type reading struct {
	words   []string
	runs    map[uint64]bool
	numbers []number
	digits  bool // some number is written in digits, not as a month's name
}

type number struct {
	key, written string // key is what is compared
	more         string // the digit that a letter right after it may be, as in "1000l"
	kinds        []kind // of each digit of key and more
	page         int
	month        bool
	first        bool   // it opens its page
	word         int    // which word of the reading it is, or is part of
	place        string // the last landmark before it, see setPlaces
}

// PrintOf is what Near compares, to be stored. ok is false for a text too short
// to be told from another.
func PrintOf(pages []string) (print []byte, ok bool) {
	r := read(pages)
	if len(r.words) < minWords {
		return nil, false
	}
	hashes := make([]uint64, 0, len(r.runs))
	for h := range r.runs {
		hashes = append(hashes, h)
	}
	slices.Sort(hashes)
	hashes = hashes[:min(len(hashes), sketchSize)]
	print = []byte{printVersion}
	for _, h := range hashes {
		print = binary.BigEndian.AppendUint64(print, h)
	}
	return print, true
}

// Near says from two prints whether Same is worth asking.
func Near(a, b []byte) bool {
	if !usable(a) || !usable(b) {
		return false
	}
	a, b = a[1:], b[1:]
	// The smallest hashes of both together are a sample of all their runs.
	taken, shared := 0, 0
	for ; taken < sketchSize && (len(a) > 0 || len(b) > 0); taken++ {
		switch {
		case len(b) == 0:
			a = a[8:]
		case len(a) == 0:
			b = b[8:]
		default:
			x, y := binary.BigEndian.Uint64(a), binary.BigEndian.Uint64(b)
			if x == y {
				shared++
			}
			if x <= y {
				a = a[8:]
			}
			if y <= x {
				b = b[8:]
			}
		}
	}
	return float64(shared) >= nearRuns*float64(taken)
}

func usable(print []byte) bool {
	return len(print) > 8 && print[0] == printVersion && len(print)%8 == 1
}

// Text is a paper's reading taken apart, to be compared with many others.
type Text struct{ r reading }

// Read takes the full text of a paper apart, page by page.
func Read(pages []string) Text { return Text{read(pages)} }

// Same compares the full texts of two papers, page by page. digits are the
// numbers taken for misreads, and only set with same.
func Same(a, b []string) (same bool, digits []Digit) { return Compare(Read(a), Read(b)) }

// Compare is Same for two papers already taken apart, which it leaves as they are.
func Compare(a, b Text) (same bool, digits []Digit) {
	x, y := a.r, b.r
	// setPlaces writes into the numbers.
	x.numbers, y.numbers = slices.Clone(x.numbers), slices.Clone(y.numbers)
	if len(x.words) < minWords || len(y.words) < minWords {
		return false, nil
	}
	least := sameRuns
	if !x.digits && !y.digits {
		least = sameRunsNoNumbers
	}
	if shareOfRuns(x, y) < least {
		return false, nil
	}
	setPlaces(x, y)
	restA, restB := unmatched(x.numbers, y.numbers)
	fewest := min(len(x.numbers), len(y.numbers))
	misreads := max(1, fewest*2/100)
	// All that the shorter rest holds would have to be misreads, but for one
	// number that each scan may have lost where the other did not.
	if min(len(restA), len(restB)) > misreads+1 {
		return false, nil
	}
	var onlyA []number
	for _, n := range restA {
		i := misreadOf(n, restB)
		if i < 0 {
			onlyA = append(onlyA, n)
			continue
		}
		digits = append(digits, Digit{A: n.written, B: restB[i].written, PageA: n.page, PageB: restB[i].page})
		restB = slices.Delete(restB, i, i+1)
	}
	if len(digits) > misreads {
		return false, nil
	}
	if len(onlyA) > 0 && len(restB) > 0 {
		if len(onlyA) > 1 || len(restB) > 1 || fewest < manyNumbers || !unrelated(onlyA[0], restB[0]) {
			return false, nil
		}
		if (replaced(onlyA[0], x, y) || replaced(restB[0], y, x)) && !cutAtEdge(onlyA[0], restB[0], x, y) {
			return false, nil
		}
	}
	// One side may have a few numbers more, as when a scan cut off the last line.
	if len(onlyA)*10 > len(x.numbers) || len(restB)*10 > len(y.numbers) {
		return false, nil
	}
	return true, digits
}

// Shares is how much of the two texts is in both, from 0 to 1: their runs of
// words and their numbers. It is for measuring, and decides nothing.
func Shares(a, b []string) (runs, numbers float64) {
	x, y := read(a), read(b)
	rest, _ := unmatched(x.numbers, y.numbers)
	both := len(x.numbers) - len(rest)
	numbers = 1
	if all := len(x.numbers) + len(y.numbers) - both; all > 0 {
		numbers = float64(both) / float64(all)
	}
	return shareOfRuns(x, y), numbers
}

func shareOfRuns(x, y reading) float64 {
	both := 0
	for h := range x.runs {
		if y.runs[h] {
			both++
		}
	}
	all := len(x.runs) + len(y.runs) - both
	if all == 0 {
		return 0
	}
	return float64(both) / float64(all)
}

// unmatched is what each list has that the other has not, counting repeats. A
// number is matched first with one that is as much of a date, and in its own place,
// so that what is left is the number that is really missing. Last, and only in its
// own place, a number with a letter after it is matched with one that has none.
func unmatched(a, b []number) (restA, restB []number) {
	type place struct {
		key, more, kinds, after string
		doubt                   bool
	}
	taken := make([]bool, len(b))
	take := func(from []number, placeOf, placeOfB func(number) place) (left []number) {
		if len(from) == 0 {
			return nil
		}
		free := map[place][]int{}
		for i, n := range b {
			if !taken[i] {
				free[placeOfB(n)] = append(free[placeOfB(n)], i)
			}
		}
		for _, n := range from {
			at := free[placeOf(n)]
			if len(at) == 0 {
				left = append(left, n)
				continue
			}
			taken[at[0]] = true
			free[placeOf(n)] = at[1:]
		}
		return left
	}
	inPlace := func(n number) place {
		return place{key: n.key, more: n.more, kinds: string(n.kinds), after: n.place}
	}
	ofKind := func(n number) place { return place{key: n.key, more: n.more, kinds: string(n.kinds)} }
	anywhere := func(n number) place { return place{key: n.key, more: n.more} }
	asDigit := func(n number) place { return place{key: n.key + n.more, after: n.place} }
	asLetter := func(n number) place { return place{key: n.key, after: n.place, doubt: n.more != ""} }
	noLetter := func(n number) place { return place{key: n.key, after: n.place, doubt: n.more == ""} }
	restA = take(a, inPlace, inPlace)
	restA = take(restA, ofKind, ofKind)
	restA = take(restA, anywhere, anywhere)
	restA = take(restA, asDigit, asDigit)
	restA = take(restA, asLetter, noLetter)
	for i, n := range b {
		if !taken[i] {
			restB = append(restB, n)
		}
	}
	return restA, restB
}

// misreadOf is the index in others of the number n may be a misreading of, or
// -1: one in the same place, a digit apart. Another month or date is another
// paper, never one digit read wrong.
func misreadOf(n number, others []number) int {
	return slices.IndexFunc(others, func(m number) bool {
		if n.month || m.month || n.place != m.place {
			return false
		}
		apart := func(a, b string) bool {
			at := onlyDigitApart(a, b)
			return at >= 0 && !n.kinds[at].inDate() && !m.kinds[at].inDate() && (n.kinds[at] != year || m.kinds[at] != year)
		}
		return apart(n.key+n.more, m.key+m.more) || (n.more == "") != (m.more == "") && apart(n.key, m.key)
	})
}

// unrelated says that neither number is a month, a year or a date in full, and that they
// are too unlike in length to be one field of a form filled in on another line.
func unrelated(a, b number) bool {
	dated := func(n number) bool {
		return n.month || slices.Contains(n.kinds, date) || slices.Contains(n.kinds, year)
	}
	apart := len(a.key) - len(b.key)
	return !dated(a) && !dated(b) && (apart >= 2 || apart <= -2)
}

// replaced says that where n stands in its own reading the other has a number
// that this one has not there: a changed amount, and no number lost in scanning.
func replaced(n number, own, other reading) bool {
	there := func(numbers []number) (in []number) {
		for _, m := range numbers {
			if m.place == n.place {
				in = append(in, m)
			}
		}
		return in
	}
	_, instead := unmatched(there(own.numbers), there(other.numbers))
	return len(instead) > 0
}

// cutAtEdge says that a and b are one number that opens the page, at the edge of
// which one scan caught a single figure of it. Unlike a changed number, it stands
// a second time in the text, where both have it, and the figure is no news either.
func cutAtEdge(a, b number, x, y reading) bool {
	has := func(r reading, key string) bool {
		return slices.ContainsFunc(r.numbers, func(m number) bool { return m.key == key })
	}
	// Of equal numbers in one place, any may be the one left over.
	opens := func(n number, r reading) bool {
		return slices.ContainsFunc(r.numbers, func(m number) bool { return m.first && m.key == n.key && m.place == n.place })
	}
	return a.place == b.place && opens(a, x) && opens(b, y) &&
		min(len(a.key), len(b.key)) == 1 && has(y, a.key) && has(x, b.key)
}

// setPlaces notes after which landmark each number stands: a word that both
// readings have exactly once, so that a misread word is none. Numbers are no
// landmarks, since in two alike papers one may stand elsewhere.
func setPlaces(x, y reading) {
	both := []reading{x, y}
	times := map[string][2]int{}
	for i, r := range both {
		for _, w := range r.words {
			n := times[w]
			n[i]++
			times[w] = n
		}
	}
	for _, r := range both {
		before := make([]string, len(r.words))
		last := ""
		for i, w := range r.words {
			before[i] = last
			if times[w] == [2]int{1, 1} && !strings.ContainsAny(w, "0123456789") {
				last = w
			}
		}
		for i, n := range r.numbers {
			r.numbers[i].place = before[n.word]
		}
	}
}

// onlyDigitApart is where two numbers differ if that is in one digit, or -1.
func onlyDigitApart(a, b string) int {
	if len(a) != len(b) {
		return -1
	}
	at := -1
	for i := range len(a) {
		if a[i] == b[i] {
			continue
		}
		if at >= 0 {
			return -1
		}
		at = i
	}
	return at
}

func read(pages []string) reading {
	r := reading{runs: map[uint64]bool{}}
	for i, page := range pages {
		sure, all := figuresRead(page)
		text, digits := db.Fold(sure), db.Fold(all)
		on := strings.FieldsFunc(text, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
		numbers := figuresIn(text, digits, on, i+1)
		r.digits = r.digits || len(numbers) > 0
		for _, n := range append(numbers, monthsIn(on, i+1)...) {
			n.first = n.word == 0
			n.word += len(r.words)
			r.numbers = append(r.numbers, n)
		}
		for _, w := range on {
			// One way to write "12º" and "12o", or "325000" and "32500O".
			if w[0] >= '0' && w[0] <= '9' {
				w = foldedDigits.Replace(w)
			}
			r.words = append(r.words, w)
		}
	}
	for i := 0; i+runWords <= len(r.words); i++ {
		h := fnv.New64a()
		_, _ = h.Write([]byte(strings.Join(r.words[i:i+runWords], " ")))
		r.runs[h.Sum64()] = true
	}
	return r
}

var (
	token = regexp.MustCompile(`[\p{L}\p{N}]+(?:[.,'’/-][\p{L}\p{N}]+)*`)
	// Digits, and the letters a text layer reads for 0, 1 and 5, an S only
	// after one of the others.
	lookalikes = regexp.MustCompile(`^(?:[0-9OolI]S*|[.,'’/-])+$`)
	asDigits   = strings.NewReplacer("O", "0", "o", "0", "l", "1", "I", "1", "S", "5")
	// The same for a word that db.Fold has been over.
	foldedDigits = strings.NewReplacer("o", "0", "º", "0", "l", "1", "i", "1", "s", "5")
)

// figuresRead puts back the digits of a number that has letters read for some,
// where most of it is digits. A letter at the end may be one after all, such as a
// unit, so only all has the digit for it; sure and all are equally long.
func figuresRead(text string) (sure, all string) {
	some, every := []byte(text), []byte(text)
	for _, at := range token.FindAllStringIndex(text, -1) {
		t := text[at[0]:at[1]]
		if !lookalikes.MatchString(t) {
			continue
		}
		digits, letters := 0, 0
		for _, c := range t {
			switch {
			case unicode.IsDigit(c):
				digits++
			case unicode.IsLetter(c):
				letters++
			}
		}
		if letters == 0 || digits <= letters {
			continue
		}
		t = asDigits.Replace(t)
		copy(every[at[0]:], t)
		copy(some[at[0]:], t[:len(t)-1])
	}
	return string(some), string(every)
}

var figure = regexp.MustCompile(`[0-9]+(?:[.,'’/-][0-9]+)*`)

// figuresIn are the numbers written in digits, those grouped by spaces in
// thousands taken whole. digits is the text with each letter that may be a digit
// read as one, and words are those of the text.
func figuresIn(text, digits string, words []string, page int) (out []number) {
	var spans [][2]int
	for _, at := range figure.FindAllStringIndex(text, -1) {
		if n := len(spans); n > 0 {
			before, gap := text[spans[n-1][0]:spans[n-1][1]], text[spans[n-1][1]:at[0]]
			// No unit is an O, so one that fills up a group of three is a nought.
			if to := at[1]; to < len(text) && text[to] == 'o' && digits[to] == '0' && thousands(before, gap, digits[at[0]:to+1]) {
				at[1]++
			}
			if thousands(before, gap, digits[at[0]:at[1]]) {
				spans[n-1][1] = at[1]
				continue
			}
		}
		spans = append(spans, [2]int{at[0], at[1]})
	}
	kinds := kindsIn(text)
	from := 0
	for line := range strings.Lines(digits) {
		// No date runs over a line, and finding them is slow.
		if text[from:from+len(line)] != line {
			for i, k := range kindsIn(line) {
				kinds[from+i] = max(kinds[from+i], k)
			}
		}
		from += len(line)
	}
	word, end := -1, 0 // the word the number is in, and where that ends
	for _, s := range spans {
		for end <= s[0] {
			word++
			end += strings.Index(text[end:], words[word]) + len(words[word])
		}
		n := number{written: text[s[0]:s[1]], page: page, word: word}
		var key []byte
		for i := s[0]; i < s[1]; i++ {
			if digits[i] >= '0' && digits[i] <= '9' {
				key, n.kinds = append(key, digits[i]), append(n.kinds, kinds[i])
			}
		}
		n.key = string(key)
		at := s[1]
		if at < len(text) && (text[at] == '.' || text[at] == ',') {
			at++
		}
		if at < len(text) && text[at] != digits[at] {
			n.more, n.written = digits[at:at+1], text[s[0]:at+1]
			n.kinds = append(n.kinds, kinds[at])
			// A letter that completes a date is a digit of it.
			if kinds[at].inDate() {
				n.key, n.more = n.key+n.more, ""
			}
		}
		out = append(out, n)
	}
	return out
}

// thousands says whether next goes on the number before it, as in "12 500".
func thousands(before, gap, next string) bool {
	if gap != " " && gap != "\u00a0" && gap != "\u202f" || strings.ContainsAny(before, ".,'’/-") {
		return false
	}
	groups := strings.Fields(before)
	first := len(next)
	if i := strings.IndexAny(next, ".,'’/-"); i >= 0 {
		first = i
	}
	return len(groups[len(groups)-1]) <= 3 && first == 3
}

// monthsIn counts a month's name as its number, so that one month against
// another is a differing number. A short form counts only next to a number,
// since many are words of their own.
func monthsIn(words []string, page int) (out []number) {
	figureAt := func(i int) bool { return i >= 0 && i < len(words) && words[i][0] >= '0' && words[i][0] <= '9' }
	for i, w := range words {
		m, ok := months[w]
		if !ok && (figureAt(i-1) || figureAt(i+1)) {
			m, ok = shortMonths[w]
		}
		if ok {
			out = append(out, number{key: "month " + m, written: w, page: page, month: true, word: i})
		}
	}
	return out
}

// Month names in English, Portuguese, Spanish, French, German and Italian, as
// db.Fold gives them.
var (
	months = byName(
		"january janeiro enero janvier januar janner gennaio",
		"february fevereiro febrero fevrier februar febbraio",
		"march marco marzo mars marz",
		"april abril avril aprile",
		"may maio mayo mai maggio",
		"june junho junio juin juni giugno",
		"july julho julio juillet juli luglio",
		"august agosto aout",
		"september setembro septiembre setiembre septembre settembre",
		"october outubro octubre octobre oktober ottobre",
		"november novembro noviembre novembre",
		"december dezembro diciembre decembre dezember dicembre", //nolint:misspell // French
	)
	shortMonths = byName(
		"jan janv ene gen",
		"feb fev fevr febr",
		"mar mrz",
		"apr abr avr",
		"mag",
		"jun giu",
		"jul juil lug",
		"aug ago",
		"sep sept set",
		"oct out okt ott",
		"nov",
		"dec dez dic",
	)
)

// byName takes the names of each month in turn, January first.
func byName(names ...string) map[string]string {
	m := map[string]string{}
	for i, all := range names {
		for _, name := range strings.Fields(all) {
			m[name] = strconv.Itoa(i + 1)
		}
	}
	return m
}
