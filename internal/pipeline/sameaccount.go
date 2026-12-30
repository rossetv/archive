package pipeline

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/idmatch"
)

// oneEach keeps the first ID of each account among ids: an IBAN and the account
// number it ends in, with or without the sort code, or the sort code alone, are
// one account.
func oneEach(ids []string) (out []string) {
	var ibans []string
	for _, id := range ids {
		if isIBAN(bare(id)) {
			ibans = append(ibans, id)
		}
	}
	var seen []string // the accounts kept, each by the IBAN that names it
	for _, id := range ids {
		name := idmatch.Norm(id)
		// A number that ends two IBANs names neither.
		var of []string
		for _, i := range ibans {
			if sameAccount(id, i) {
				of = append(of, idmatch.Norm(i))
			}
		}
		if len(of) == 1 {
			name = of[0]
		}
		if !slices.Contains(seen, name) {
			seen, out = append(seen, name), append(out, id)
		}
	}
	return out
}

// offeredIDs is every answer a doubt about an account offers.
func offeredIDs(q classify.Doubt) []string {
	ids := []string{q.Value}
	for _, o := range q.Others {
		ids = append(ids, o.Value)
	}
	return ids
}

// sameAccount reports whether a and b are the same ID, or one is an IBAN and the
// other the digits at its end or the sort code in it.
func sameAccount(a, b string) bool {
	if idmatch.Norm(a) == idmatch.Norm(b) {
		return true
	}
	x, y := bare(a), bare(b)
	if isIBAN(y) {
		x, y = y, x
	}
	if isIBAN(x) && len(x) == 22 && (x[:2] == "GB" || x[:2] == "IE") && x[8:14] == y {
		return true
	}
	return endsIn(x, y)
}

// endsIn reports whether number is the account number at the end of iban.
func endsIn(iban, number string) bool {
	// The zeros count in the match: an IBAN holds a short number padded with them.
	return isIBAN(iban) && len(strings.TrimLeft(number, "0")) >= 6 && strings.Trim(number, "0123456789") == "" && strings.HasSuffix(iban, number)
}

// fits lists the known accounts that id is another writing of, an IBAN for the
// number at its end or the number for the IBAN, each with its first such ID. Six
// digits alone may be a sort code, so they are no account. A number that fits an
// IBAN also fits an account holding it with a sort code or more zeros.
func (b idBook) fits(id string) (out []choice) {
	x := bare(id)
	whole := isIBAN(x)
	banked := b.banked() // with another IBAN than id
	add := func(known string) {
		value := b.owner[idmatch.Norm(known)]
		if !slices.ContainsFunc(out, func(c choice) bool { return c.value == value }) {
			out = append(out, choice{value, known})
		}
	}
	for _, known := range b.ids {
		y := bare(known)
		if whole && !banked[b.owner[idmatch.Norm(known)]] && len(y) > 6 && endsIn(x, y) || !whole && len(x) > 6 && endsIn(y, x) {
			add(known)
		}
	}
	if whole || len(out) == 0 {
		return out
	}
	for _, known := range b.ids {
		y := bare(known)
		longer := len(y) == len(x)+6 && strings.HasSuffix(y, x) || strings.TrimLeft(y, "0") == strings.TrimLeft(x, "0")
		if longer && !isIBAN(y) {
			add(known)
		}
	}
	return out
}

// banked is the accounts that have an IBAN.
func (b idBook) banked() map[int64]bool {
	out := map[int64]bool{}
	for _, id := range b.ids {
		if isIBAN(bare(id)) {
			out[b.owner[idmatch.Norm(id)]] = true
		}
	}
	return out
}

// bare is the letters and digits of an ID.
func bare(id string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		return -1
	}, id)
}

var ibanShape = regexp.MustCompile(`^[A-Z]{2}[0-9]{2}[A-Z0-9]{11,30}$`)

// isIBAN reports whether s has the form of an IBAN and its check digits add up.
func isIBAN(s string) bool {
	if !ibanShape.MatchString(s) {
		return false
	}
	rest := 0
	for _, r := range s[4:] + s[:4] {
		if r >= 'A' {
			rest = (rest*100 + int(r-'A') + 10) % 97
		} else {
			rest = (rest*10 + int(r-'0')) % 97
		}
	}
	return rest == 1
}
