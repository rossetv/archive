package classify

import (
	"strconv"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/wholeword"
)

// FigureDate is a date printed in figures alone, such as 04/02/2022 or 4.2.22.
type FigureDate struct {
	First, Second, Year int
	Short               bool // its year is printed in two digits
}

// Read is the date taken with its day, or else its month, printed first.
func (f FigureDate) Read(dayFirst bool) string {
	day, month := f.First, f.Second
	if !dayFirst {
		day, month = month, day
	}
	return time.Date(f.Year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

// Prints reports whether f is the date, or that with its day and month exchanged,
// in figures that can be read both ways.
func (f FigureDate) Prints(date, exchanged string) bool {
	is := f.Read(true)
	return f.First <= 12 && f.Second <= 12 && (is == date || is == exchanged)
}

// FigureDates finds the dates in figures on a line that keep wants, asked before
// the line is read more closely.
func FigureDates(line string, keep func(FigureDate) bool) (out []FigureDate) {
	var printed []string
	for i := range len(line) {
		if c := line[i]; c != '/' && c != '.' && c != '-' {
			continue
		}
		if f, as, ok := figuresAt(line, i); ok && keep(f) {
			out, printed = append(out, f), append(printed, as)
		}
	}
	if out == nil {
		return nil
	}
	whole := wholeword.New(line)
	kept := out[:0]
	for i, f := range out {
		if _, _, ok := whole.Find(printed[i]); ok {
			kept = append(kept, f)
		}
	}
	return kept
}

// figuresAt is the date in figures whose first separator is byte i of the line,
// and how it is printed.
func figuresAt(line string, i int) (f FigureDate, printed string, ok bool) {
	digits := func(from, most int) int {
		n := 0
		for n < most && from+n < len(line) && isDigit(line[from+n]) {
			n++
		}
		return n
	}
	start := i
	for start > 0 && start > i-2 && isDigit(line[start-1]) {
		start--
	}
	next := i + 1 + digits(i+1, 2)
	if start == i || next == i+1 || next == len(line) || line[next] != line[i] {
		return f, "", false
	}
	end := next + 1 + digits(next+1, 4)
	f.First, _ = strconv.Atoi(line[start:i])
	f.Second, _ = strconv.Atoi(line[i+1 : next])
	f.Year, _ = strconv.Atoi(line[next+1 : end])
	switch end - next - 1 {
	case 4:
	case 2:
		if joined(line, start, end) {
			return f, "", false
		}
		f.Short = true
		// As Go reads a year of two digits.
		if f.Year += 1900; f.Year < 1969 {
			f.Year += 100
		}
	default:
		return f, "", false
	}
	low, high := min(f.First, f.Second), max(f.First, f.Second)
	return f, line[start:end], low >= 1 && low <= 12 && high <= 31
}

// joined reports whether line[start:end] is a piece of a reference with letters in
// it. Three pairs of digits turn up in those, which a year in full does not, and
// wholeword tells only longer numbers.
func joined(line string, start, end int) bool {
	const joints = "./-_"
	if start > 0 && strings.IndexByte(joints, line[start-1]) >= 0 {
		return true
	}
	return end+1 < len(line) && strings.IndexByte(joints, line[end]) >= 0 && line[end+1]|0x20 >= 'a' && line[end+1]|0x20 <= 'z'
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// Exchanged is the date with its day and month exchanged, where that is another date.
func Exchanged(date string) (string, bool) {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil || t.Day() > 12 || t.Day() == int(t.Month()) {
		return "", false
	}
	return time.Date(t.Year(), time.Month(t.Day()), int(t.Month()), 0, 0, 0, 0, time.UTC).Format(time.DateOnly), true
}
