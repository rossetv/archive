package db

import (
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
	"modernc.org/sqlite"
)

// Natural is the collation for names people read: it ignores case and accents
// and orders digit runs as numbers. It exists only inside this program, so use
// it in queries and never in a table or index definition.
const Natural = "natural_names"

// SameNames is the collation under which two names are equal when SameName takes them
// for the same, which SQLite's own NOCASE does for A to Z alone. For queries only,
// as Natural is.
const SameNames = "same_name"

// sameKey is equal for two names exactly when SameName is true of them.
func sameKey(s string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		return least
	}, norm.NFC.String(s))
}

// A Collator keeps buffers and must not be shared between goroutines.
var collators = sync.Pool{New: func() any { return collate.New(language.Und, collate.Loose, collate.Numeric) }}

func init() {
	sqlite.MustRegisterCollationUtf8(SameNames, func(a, b string) int { return strings.Compare(sameKey(a), sameKey(b)) })
	sqlite.MustRegisterCollationUtf8(Natural, func(a, b string) int {
		c := collators.Get().(*collate.Collator)
		defer collators.Put(c)
		return c.CompareString(a, b)
	})
}

// Letters that do not decompose into a plain letter and a mark.
var plainLetters = strings.NewReplacer("ø", "o", "ł", "l", "ß", "ss", "æ", "ae", "đ", "d", "œ", "oe", "ð", "d", "þ", "th", "ħ", "h", "ı", "i")

// Fold returns s in lower case without accents, for matching typed text
// against names.
func Fold(s string) string {
	return plainLetters.Replace(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFD.String(s)))
}
