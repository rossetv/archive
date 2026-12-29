package query

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Phrases is where q holds words in quotes, straight or curly, to be found side
// by side: byte spans, quotes included. A quote inside a word (19") or one still
// open makes none.
func Phrases(q string) [][2]int {
	var out [][2]int
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
	open, before := -1, ' '
	for i, r := range q {
		if strings.ContainsRune(`"“”„«»`, r) {
			end := i + utf8.RuneLen(r)
			after, _ := utf8.DecodeRuneInString(q[end:])
			switch {
			case open >= 0 && strings.ContainsRune(`"“”»`, r) && !inWord(after) && strings.ContainsFunc(q[open:i], inWord):
				out = append(out, [2]int{open, end})
				open = -1
			case strings.ContainsRune(`"“„«`, r) && !inWord(before):
				open = i
			default:
				open = -1
			}
		}
		before = r
	}
	return out
}
