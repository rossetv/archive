// Package cleantext makes text from outside safe to keep as a name or a short
// line.
package cleantext

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// The joiners that Persian and Indic spelling and joined emoji are written with.
const (
	nonJoiner = '\u200c'
	joiner    = '\u200d'
)

// The only RGI emoji written with tag characters: the flags of England,
// Scotland and Wales. Any other tags would be text nobody sees.
var tagFlags = []string{
	"\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F",
	"\U0001F3F4\U000E0067\U000E0062\U000E0073\U000E0063\U000E0074\U000E007F",
	"\U0001F3F4\U000E0067\U000E0062\U000E0077\U000E006C\U000E0073\U000E007F",
}

// Line returns s as one trimmed line of at most max runes, each run of spaces
// and line breaks written as one space. Control, format and broken characters
// are left out, except a zero-width joiner or non-joiner directly after a virama,
// which older spellings end a word with, one directly between two
// visible characters (the first of a run of them) that are not both Latin, Greek
// or Cyrillic letters, digits or common punctuation, one variation selector
// (U+FE00 to U+FE0F, U+E0100 to U+E01EF) directly after a visible character and
// the tag characters of the England, Scotland and Wales flags.
func Line(s string, max int) string {
	line, _ := Cut(s, max)
	return line
}

var quotes = strings.NewReplacer("‘", "'", "’", "'", "‚", "'", "‛", "'", "ʻ", "'", "ʼ", "'", "❛", "'", "❜", "'", "＇", "'",
	"′", "'", "‵", "'", "´", "'", "`", "'", "ʹ", "'", "ꞌ", "'",
	"\u02bd", "'", "\u02be", "'", "\u02bf", "'", "\u02c8", "'", "\u02ca", "'", "\u02cb", "'", "\u0374", "'", "\u0384", "'",
	"\u055a", "'", "\u05f3", "'", "\u07f4", "'", "\u07f5", "'", "\u1fbd", "'", "\u1fbf", "'", "\u1fef", "'", "\u1ffd", "'",
	"\u1ffe", "'", "\u275f", "'", "\ua78b", "'", "\uff40", "'")

// Blanks writes as a space each character that draws nothing but that Line
// keeps, so that a run of them cannot push what follows out of sight. Some are
// used in writing, so it is not for text that is only kept.
func Blanks(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r), r >= 0x180b && r <= 0x180f,
			r == 0x2800, r == 0x16fe4, r == 0x1d159:
			return ' '
		}
		return r
	}, s)
}

// PlainQuotes writes every single quotation mark, and each letter that looks
// like one, as the plain apostrophe, so that a name shown between ‘ and ’
// cannot seem to end early.
func PlainQuotes(s string) string { return quotes.Replace(s) }

// Cut is Line, and also reports whether the limit left out anything that Line
// would otherwise have kept.
func Cut(s string, max int) (line string, cut bool) {
	var b strings.Builder
	n, space, join := 0, false, rune(0)
	bare := false                  // the last rune written is visible and has no selector yet
	plain := false                 // the last letter or other base written has no use for joiners
	virama, joined := false, false // the last rune written is one, or the joiner after one
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		unit := s[i : i+size]
		for _, flag := range tagFlags {
			if strings.HasPrefix(s[i:], flag) {
				unit = flag
			}
		}
		i += len(unit)
		switch {
		case unicode.IsSpace(r):
			space, join = n > 0, 0
			virama, joined = false, false
			continue
		case r == nonJoiner || r == joiner:
			switch {
			case n == 0 || space || join != 0 || joined:
			case virama && !plain:
				if n == max {
					return b.String(), true
				}
				b.WriteRune(r)
				n, bare, virama, joined = n+1, false, false, true
			default:
				join = r
			}
			continue
		case r >= 0xFE00 && r <= 0xFE0F || r >= 0xE0100 && r <= 0xE01EF:
			if bare && !space && join == 0 {
				if n == max {
					return b.String(), true
				}
				b.WriteRune(r)
				n, bare, virama, joined = n+1, false, false, false
			}
			continue
		case r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf):
			continue
		}
		// A combining mark is part of the character before it.
		mark := unicode.IsMark(r)
		if plain && (mark || joinless(r)) {
			join = 0
		}
		need := utf8.RuneCountInString(unit)
		if space || join != 0 {
			need++
		}
		if n+need > max {
			return b.String(), true
		}
		if space {
			b.WriteByte(' ')
		} else if join != 0 {
			b.WriteRune(join)
		}
		b.WriteString(unit)
		n, space, join, bare = n+need, false, 0, true
		last, _ := utf8.DecodeLastRuneInString(unit)
		virama, joined = isVirama(last), false
		if !mark {
			plain = joinless(r)
		}
	}
	return b.String(), false
}

// isVirama reports whether r is a sign that takes the vowel off a consonant.
func isVirama(r rune) bool { return norm.NFD.PropertiesString(string(r)).CCC() == 9 }

// WithoutEndJoiners returns s without the joiners that follow a virama at the
// end of a word, so that both spellings of a name compare as one.
func WithoutEndJoiners(s string) string {
	words := strings.Split(s, " ")
	for i, w := range words {
		t := strings.TrimRight(w, string([]rune{nonJoiner, joiner}))
		if last, _ := utf8.DecodeLastRuneInString(t); isVirama(last) {
			words[i] = t
		}
	}
	return strings.Join(words, " ")
}

// joinless reports whether no spelling puts a joiner between r and another such
// rune. Emoji are symbols, so they are not among them.
func joinless(r rune) bool {
	if unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic) {
		return true
	}
	return unicode.Is(unicode.Common, r) && (unicode.IsDigit(r) || unicode.IsPunct(r))
}
