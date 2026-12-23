// Package cleantext makes text from outside safe to keep as a name or a short
// line.
package cleantext

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Line returns s as one trimmed line of at most max runes: each run of spaces
// and line breaks is one space, and control, format (bidi marks, zero-width
// characters) and broken characters are left out.
func Line(s string, max int) string {
	var b strings.Builder
	n, space := 0, false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = n > 0
			continue
		case r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf):
			continue
		}
		need := 1
		if space {
			need = 2
		}
		if n+need > max {
			break
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
		n += need
	}
	return b.String()
}
