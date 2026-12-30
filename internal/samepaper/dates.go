package samepaper

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A digit that differs inside a date makes another paper, such as next month's
// receipt, so dates are found to keep their digits from passing as misreadings.

type kind byte

// The later of two kinds holds where both fit.
const (
	_ kind = iota // part of no date
	// A day and a month, or a month and a short year. It may be a page count too,
	// which a scan loses with the foot of the page.
	shortDate
	// A year on its own may be any number of four digits, so it takes two of
	// them, one in each reading, to make another paper. One date is enough.
	year
	date
)

func (k kind) inDate() bool { return k == shortDate || k == date }

const (
	space  = `[ \x{a0}\x{202f}]`
	spaces = " \u00a0\u202f"
)

var (
	digitRun = regexp.MustCompile(`[0-9]+`)
	dateGap  = regexp.MustCompile(`^(?:` + space + `?[/.-]` + space + `?|` + space + `)$`)

	monthName = `(?:` + strings.Join(slices.Concat(slices.Collect(maps.Keys(months)), slices.Collect(maps.Keys(shortMonths))), "|") + `)\b`
	day       = `([0-9]{1,2})(?:st|nd|rd|th|er|º|o)?`
	until     = `\.?` + space + `?[/–-]` + space + `?`
	between   = `[ \x{a0}\x{202f},.-]*(?:(?:de|del|di|of)` + space + `+)?`

	besideMonth = []*regexp.Regexp{
		regexp.MustCompile(`\b(?:` + day + until + `)?` + day + between + monthName),
		regexp.MustCompile(`\b` + monthName + between + day + `\b(?:` + until + day + `\b)?`),
	}
	shortYear = regexp.MustCompile(`(?:^|[^0-9])['’‘]([0-9]{2})\b`)

	// Written as one figure with no year: a day and a month with a slash, or
	// with dots and a leading zero, which no amount has, and a month and a year
	// of two figures.
	noYear      = regexp.MustCompile(`^(?:([0-9]{1,2})/([0-9]{1,2})|0[1-9]\.(?:0[1-9]|1[0-2]))$`)
	monthOfYear = regexp.MustCompile(`^(?:0[1-9]|1[0-2])/[0-9]{2}$`)
	quarter     = regexp.MustCompile(`\bq([1-4])\b`)

	// What makes the digits before it the whole part of an amount, and those
	// after it the cents. A colon would make it a time.
	restOfAmount = regexp.MustCompile(`^[.,][0-9]{2,3}(?:[^0-9:]|$)`)
	centsAfter   = regexp.MustCompile(`[0-9][.,]$`)
)

// kindsIn gives the kind of each byte of a folded text.
func kindsIn(text string) []kind {
	kinds := make([]kind, len(text))
	mark := func(from, to int, k kind) {
		for i := from; i < to; i++ {
			kinds[i] = max(kinds[i], k)
		}
	}
	runs := digitRun.FindAllStringIndex(text, -1)
	for _, r := range runs {
		if isLongYear(text[r[0]:r[1]]) && !wholePart(text, r[1]) {
			mark(r[0], r[1], year)
		}
	}
	for i := range runs {
		if n := datedRuns(text, runs[i:]); n > 0 {
			mark(runs[i][0], runs[i+n-1][1], date)
		}
	}
	for _, re := range besideMonth {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			for g := 2; g < len(m); g += 2 {
				from, to := m[g], m[g+1]
				if from >= 0 && isDay(text[from:to]) && !cents(text, from, to) && !wholePart(text, to) {
					mark(from, to, date)
				}
			}
		}
	}
	for _, f := range figure.FindAllStringIndex(text, -1) {
		from := f[0]
		// Each end of a span of days stands for itself.
		for _, part := range strings.Split(text[f[0]:f[1]], "-") {
			if isShortDate(part) {
				mark(from, from+len(part), shortDate)
			}
			from += len(part) + 1
		}
	}
	for _, r := range runs {
		if to := r[1]; to-r[0] == 8 && isEightDigitDate(text[r[0]:to]) && !wholePart(text, to) {
			mark(r[0], to, date)
		}
	}
	for _, m := range quarter.FindAllStringSubmatchIndex(text, -1) {
		mark(m[2], m[3], date)
	}
	for _, m := range shortYear.FindAllStringSubmatchIndex(text, -1) {
		mark(m[2], m[3], date)
	}
	return kinds
}

// datedRuns is how many of the first runs of digits make a date: three, two for
// a month and a year, or none.
func datedRuns(text string, runs [][]int) int {
	part := func(i int) string { return text[runs[i][0]:runs[i][1]] }
	// The mark between a run and the next, and whether a space sets them apart.
	gap := func(i int) (mark string, spaced, ok bool) {
		if i+1 >= len(runs) {
			return "", false, false
		}
		between := text[runs[i][1]:runs[i+1][0]]
		mark = strings.Trim(between, spaces)
		return mark, mark != between, dateGap.MatchString(between)
	}
	mark, spaced, ok := gap(0)
	if !ok || spaced && cents(text, runs[0][0], runs[0][1]) {
		return 0
	}
	a, b := part(0), part(1)
	// An amount may stand a space away from a date or from other numbers.
	if next, apart, ok := gap(1); ok && (!apart || !wholePart(text, runs[2][1])) {
		if c := part(2); isDate(a, b, c) && (mark == next || isLongYear(c)) {
			return 3
		}
	}
	if mark != "" && (isMonth(a) && isLongYear(b) || isLongYear(a) && isMonth(b)) && (!spaced || !wholePart(text, runs[1][1])) {
		return 2
	}
	return 0
}

// wholePart says whether the digits that end at to are an amount's, before its
// cents or thousands.
func wholePart(text string, to int) bool { return restOfAmount.MatchString(text[to:]) }

func cents(text string, from, to int) bool {
	return to-from == 2 && centsAfter.MatchString(text[max(0, from-2):from])
}

// isDate says whether three runs of digits are a day, a month and a year, the
// year first or last.
func isDate(a, b, c string) bool {
	dayAndMonth := func(x, y string) bool { return isDay(x) && isDay(y) && (isMonth(x) || isMonth(y)) }
	isYear := func(s string) bool { return len(s) == 2 || isLongYear(s) }
	return isYear(c) && dayAndMonth(a, b) || isYear(a) && dayAndMonth(b, c)
}

func isDay(s string) bool { return upTo(s, 31) }

func isMonth(s string) bool { return upTo(s, 12) }

func upTo(s string, most int) bool {
	n, err := strconv.Atoi(s)
	return err == nil && len(s) <= 2 && n >= 1 && n <= most
}

func isLongYear(s string) bool {
	return len(s) == 4 && (strings.HasPrefix(s, "19") || strings.HasPrefix(s, "20"))
}

// isShortDate says whether a figure is a date written without a year, or a month
// with a short one.
func isShortDate(s string) bool {
	if monthOfYear.MatchString(s) {
		return true
	}
	m := noYear.FindStringSubmatch(s)
	if m == nil || m[1] == "" {
		return m != nil
	}
	return isDay(m[1]) && isDay(m[2]) && (isMonth(m[1]) || isMonth(m[2]))
}

// isEightDigitDate says whether eight digits make a date, the year first or last.
func isEightDigitDate(s string) bool {
	return isDate(s[:4], s[4:6], s[6:]) || isDate(s[:2], s[2:4], s[4:])
}
