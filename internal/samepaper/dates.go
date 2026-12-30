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

const space = `[ \x{a0}\x{202f}]`

var (
	digitRun = regexp.MustCompile(`[0-9]+`)
	dateGap  = regexp.MustCompile(`^(?:` + space + `?[/.-]` + space + `?|` + space + `)$`)

	monthName = `(?:` + strings.Join(slices.Concat(slices.Collect(maps.Keys(months)), slices.Collect(maps.Keys(shortMonths))), "|") + `)\b`
	ordinal   = `(?:st|nd|rd|th|er|º)?`
	between   = `[ \x{a0}\x{202f},.-]*(?:(?:de|del|di|of)` + space + `+)?`
	// The day or year before a month's name, and those after it.
	beforeMonth = regexp.MustCompile(`\b([0-9]{1,4})` + ordinal + between + monthName)
	afterMonth  = regexp.MustCompile(`\b` + monthName + between + `([0-9]{1,4})` + ordinal + `(?:[ ,]+(?:de +)?([0-9]{4}))?`)
)

// datesIn are the stretches of a folded text that hold a date's digits.
func datesIn(text string) (out [][2]int) {
	runs := digitRun.FindAllStringIndex(text, -1)
	part := func(i int) string { return text[runs[i][0]:runs[i][1]] }
	gap := func(i int) string { return text[runs[i][1]:runs[i+1][0]] }
	for i := 0; i+1 < len(runs); i++ {
		if !dateGap.MatchString(gap(i)) {
			continue
		}
		// A month and a year, only with a mark between them.
		a, b := part(i), part(i+1)
		if strings.ContainsAny(gap(i), "/.-") && (isMonth(a) && isLongYear(b) || isLongYear(a) && isMonth(b)) {
			out = append(out, [2]int{runs[i][0], runs[i+1][1]})
		}
		if i+2 < len(runs) && dateGap.MatchString(gap(i+1)) && isDate(a, b, part(i+2)) {
			out = append(out, [2]int{runs[i][0], runs[i+2][1]})
		}
	}
	for _, re := range []*regexp.Regexp{beforeMonth, afterMonth} {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			for g := 2; g < len(m); g += 2 {
				if m[g] >= 0 && (isDay(text[m[g]:m[g+1]]) || isLongYear(text[m[g]:m[g+1]])) {
					out = append(out, [2]int{m[g], m[g+1]})
				}
			}
		}
	}
	return out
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
