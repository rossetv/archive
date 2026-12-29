package understand

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/rossetv/archive/internal/query"
)

// connectives only join other words, so on their own they name nothing.
const connectives = `a an the of for from to in on at by with about and or not
de la le les el los der die das fur und do da dos un una uma con com para por ein eine`

// filler are the words of a question that say nothing about which paper is meant.
var connective, filler = set(connectives), set(connectives + ` when if no me my i we our you your it its is are
was were be been do did does doing have has had will would can could should how much many what which where who why
show find get give all any some every there this that these those last latest recent newest month pay paid spend spent
cost costs need want look looking see please documents document papers paper files file`)

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// word is one word of what was typed, and the place it stands in.
type word struct {
	start, end int
	text       string // folded, without a possessive
}

// Some letters do not decompose into a plain letter and a mark.
var plain = strings.NewReplacer("ø", "o", "ł", "l", "ß", "ss", "æ", "ae", "đ", "d", "œ", "oe")

func fold(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Mn, r):
			return -1
		case r == '’':
			return '\''
		}
		return unicode.ToLower(r)
	}, norm.NFKD.String(s))
	return plain.Replace(strings.TrimSuffix(s, "'s"))
}

func split(typed string) []word {
	var out []word
	start := -1
	add := func(end int) {
		if start < 0 {
			return
		}
		s := typed[start:end]
		from := start + len(s) - len(strings.TrimLeft(s, "'’"))
		s = strings.Trim(s, "'’")
		if s != "" {
			out = append(out, word{from, from + len(s), fold(s)})
		}
		start = -1
	}
	for i, r := range typed {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '\'' || r == '’' {
			if start < 0 {
				start = i
			}
		} else {
			add(i)
		}
	}
	add(len(typed))
	return out
}

// pieces are the words of typed, those in quotes as one that names nothing: its
// text keeps the quotes.
func pieces(typed string) []word {
	var out []word
	at := 0
	loose := func(to int) {
		for _, w := range split(typed[at:to]) {
			out = append(out, word{at + w.start, at + w.end, w.text})
		}
	}
	for _, p := range query.Phrases(typed) {
		loose(p[0])
		out = append(out, word{p[0], p[1], strings.ToLower(typed[p[0]:p[1]])})
		at = p[1]
	}
	loose(len(typed))
	return out
}

// alone reports whether w has no more than punctuation between it and the spaces around it,
// which a year inside a reference or a date does not.
func alone(typed string, w word) bool {
	before := strings.TrimRightFunc(typed[:w.start], isPunctuation)
	after := strings.TrimLeftFunc(typed[w.end:], isPunctuation)
	last, _ := utf8.DecodeLastRuneInString(before)
	first, _ := utf8.DecodeRuneInString(after)
	return (before == "" || unicode.IsSpace(last)) && (after == "" || unicode.IsSpace(first))
}

func isPunctuation(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) }

// priced reports whether a currency sign is at w, which makes it a sum.
func priced(typed string, w word) bool {
	before, after := typed[:w.start], typed[w.end:]
	at := before[len(strings.TrimRightFunc(before, isPunctuation)):] + after[:len(after)-len(strings.TrimLeftFunc(after, isPunctuation))]
	return strings.ContainsFunc(at, func(r rune) bool { return unicode.Is(unicode.Sc, r) })
}

// year finds the year that was typed, and the first and last of the words that say it.
func year(typed string, ws []word, now time.Time) (value string, from, to int) {
	for i := 0; i+1 < len(ws); i++ {
		if ws[i+1].text != "year" {
			continue
		}
		switch ws[i].text {
		case "last":
			return strconv.Itoa(now.Year() - 1), i, i + 1
		case "this":
			return strconv.Itoa(now.Year()), i, i + 1
		}
	}
	for i, w := range ws {
		if n, err := strconv.Atoi(w.text); err == nil && len(w.text) == 4 && n >= 1950 && n <= now.Year()+1 && alone(typed, w) && !priced(typed, w) {
			return w.text, i, i
		}
	}
	return "", -1, -1
}

// namer says which names a typed word could be.
type namer struct {
	names  []Name // types first, then people, senders and collections
	words  [][]string
	common map[string]bool // words in so many senders' names that they name none
}

var keys = []string{"type", "person", "sender", "collection"}

func newNamer(names []Name) namer {
	n := namer{names: slices.Clone(names), common: map[string]bool{}}
	slices.SortStableFunc(n.names, func(a, b Name) int { return slices.Index(keys, a.Key) - slices.Index(keys, b.Key) })
	senders := map[string]int{}
	for _, name := range n.names {
		var ws []string
		for _, w := range split(name.Name) {
			if utf8.RuneCountInString(w.text) > 1 && !slices.Contains(ws, w.text) {
				ws = append(ws, w.text)
			}
		}
		n.words = append(n.words, ws)
		if name.Key == "sender" {
			for _, w := range ws {
				senders[w]++
			}
		}
	}
	for w, count := range senders {
		n.common[w] = count >= 3
	}
	return n
}

// called are the people and types whose name has exactly the word w.
func (n namer) called(w string) []Name {
	if connective[w] {
		return nil
	}
	var out []Name
	for i, name := range n.names {
		if (name.Key == "person" || name.Key == "type") && slices.Contains(n.words[i], w) {
			out = append(out, name)
		}
	}
	return out
}

// whole reports whether w is a word of name and the rest of name was typed too.
func (n namer) whole(name Name, w string, typed []word) bool {
	return slices.Contains(n.words[slices.Index(n.names, name)], w) && n.complete(name, typed)
}

// complete reports whether every word of name was typed, connectives aside.
func (n namer) complete(name Name, typed []word) bool {
	return !slices.ContainsFunc(n.words[slices.Index(n.names, name)], func(t string) bool {
		return !connective[t] && !slices.ContainsFunc(typed, func(x word) bool { return x.text == t })
	})
}

// named are the names the word w could be. With begins, the beginning of a word
// of a sender's name will do.
func (n namer) named(w string, begins bool) []Name {
	var out []Name
	for i, name := range n.names {
		if slices.ContainsFunc(n.words[i], func(t string) bool {
			switch name.Key {
			case "type":
				return w == t || w == t+"s" || t == w+"s"
			case "sender":
				return !n.common[t] && (w == t || w == t+"s" || t == w+"s" || begins && utf8.RuneCountInString(w) >= 3 && strings.HasPrefix(t, w))
			}
			return w == t
		}) {
			out = append(out, name)
		}
	}
	return out
}
