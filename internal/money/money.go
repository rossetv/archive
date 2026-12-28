// Package money reads and writes amounts of money. A figure is held in
// thousandths, and its currency as an ISO 4217 code, empty when unknown.
package money

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrUnreadable is returned for any figure or currency that cannot be read
// in one way only.
var ErrUnreadable = errors.New("unreadable amount of money")

var signs = map[string]string{"£": "GBP", "€": "EUR", "$": "USD", "¥": "JPY"}

// A sign that several currencies share gives way to a code that is one of them.
var shared = map[string]string{
	"$": "ARS AUD BBD BMD BND BSD BZD CAD CLP COP FJD GYD HKD JMD KYD LRD MXN NAD NZD SBD SGD SRD TTD TWD USD XCD " +
		"ARP MXP RHD UYN UYP ZWD ZWL ZWN ZWR",
	"¥": "CNY JPY",
}

const codes = "AED AFN ALL AMD AOA ARS AUD AWG AZN BAM BBD BDT BGN BHD BIF BMD BND BOB BRL BSD BTN BWP BYN BZD " +
	"CAD CDF CHF CLP CNY COP CRC CUP CVE CZK DJF DKK DOP DZD EGP ERN ETB EUR FJD FKP GBP GEL GHS GIP GMD GNF GTQ GYD " +
	"HKD HNL HTG HUF IDR ILS INR IQD IRR ISK JMD JOD JPY KES KGS KHR KMF KPW KRW KWD KYD KZT LAK LBP LKR LRD LSL LYD " +
	"MAD MDL MGA MKD MMK MNT MOP MRU MUR MVR MWK MXN MYR MZN NAD NGN NIO NOK NPR NZD OMR PAB PEN PGK PHP PKR PLN PYG " +
	"QAR RON RSD RUB RWF SAR SBD SCR SDG SEK SGD SHP SLE SOS SRD SSP STN SVC SYP SZL THB TJS TMT TND TOP TRY TTD TWD TZS " +
	"UAH UGX USD UYU UZS VES VND VUV WST XAF XCD XCG XOF XPF YER ZAR ZMW ZWG " +
	withdrawn

// Currencies no longer in use, which an old bill still names.
const withdrawn = "ADP AFA ALK ANG AOK AON AOR ARA ARP ARY ATS AZM BAD BEF BGJ BGK BGL BOP BRB BRC BRE BRN BRR BUK BYB BYR " +
	"CSD CSJ CSK CUC CYP DDM DEM EEK ESP FIM FRF GEK GHC GHP GNE GNS GQE GRD GWE GWP HRD HRK IEP ILP ILR ISJ ITL " +
	"LAJ LSM LTL LTT LUF LVL LVR MGF MLF MTL MTP MVQ MXP MZE MZM NIC NLG PEH PEI PES PLZ PTE RHD ROK ROL RUR " +
	"SDD SDP SIT SKK SLL SRG STD SUR TJR TMM TPE TRL UAK UGS UGW UYN UYP VEB VEF VNC YDD YUD YUM YUN " +
	"ZMK ZRN ZRZ ZWC ZWD ZWL ZWN ZWR"

// Currencies with three decimals, where "1,234" may well not be a thousand.
const threeDecimals = "BHD IQD JOD KWD LYD OMR TND YDD"

var (
	// Groups are of three digits after a first of one to three, so that
	// nothing else passes for a thousands separator.
	whole         = regexp.MustCompile(`^[0-9]{1,12}$`)
	commaGrouped  = regexp.MustCompile(`^[1-9][0-9]{0,2}(,[0-9]{3}){1,3}$`)
	dotGrouped    = regexp.MustCompile(`^[1-9][0-9]{0,2}(\.[0-9]{3}){1,3}$`)
	spaceGrouped  = regexp.MustCompile(`^[1-9][0-9]{0,2}( [0-9]{3}){1,3}$`)
	aposGrouped   = regexp.MustCompile(`^[1-9][0-9]{0,2}('[0-9]{3}){1,3}$`) // as in Switzerland
	decimalDigits = regexp.MustCompile(`^[0-9]{1,3}$`)

	// One spelling for each kind of space, and for the apostrophe.
	spellings = strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\u2009", " ", "\u2019", "'")
)

// Parse reads an amount. The figure may carry a currency sign or code before or
// after it, a dash after the mark in place of its decimals ("120.-"), and, for a
// negative amount, a minus before it, brackets around it or, where decimals are
// written, a minus after it; currency is a sign or code given apart from the
// figure, or empty. The code returned is empty when neither names one.
func Parse(figure, currency string) (thousandths int64, code string, err error) {
	s := strings.TrimSpace(spellings.Replace(figure))
	var found []string
	if c := strings.TrimSpace(currency); c != "" {
		if signs[c] == "" {
			c = strings.ToUpper(c)
			if !isCode(c) {
				return 0, "", ErrUnreadable
			}
		}
		found = append(found, c)
	}

	// Signs, codes and one mark of a negative come off until the number is left.
	negative, closingMinus := false, false
	for {
		s = strings.TrimSpace(s)
		if !negative {
			if s, negative = cutMinus(s); negative {
				continue
			}
			before := s
			if s, negative = cutCredit(s); negative {
				closingMinus = !strings.HasSuffix(before, ")")
				continue
			}
		}
		rest, currency, ok := cutCurrency(s)
		if !ok {
			break
		}
		s, found = rest, append(found, currency)
	}

	code, ok := agree(found)
	if !ok {
		return 0, "", ErrUnreadable
	}
	s, closed := cutNoDecimals(s)
	thousandths, decimals, ok := read(s, code, closed)
	// "50-" may be a flat 50 whose sign the caller took off.
	if !ok || closingMinus && !decimals {
		return 0, "", ErrUnreadable
	}
	if negative {
		thousandths = -thousandths
	}
	return thousandths, code, nil
}

func cutMinus(s string) (string, bool) {
	for _, minus := range []string{"-", "\u2212"} {
		if rest, ok := strings.CutPrefix(s, minus); ok {
			return rest, true
		}
	}
	return s, false
}

// cutCredit takes off the brackets or the closing minus of a negative amount.
func cutCredit(s string) (string, bool) {
	if inner, ok := strings.CutPrefix(s, "("); ok {
		if inner, ok = strings.CutSuffix(inner, ")"); ok {
			return inner, true
		}
	}
	if _, closed := cutNoDecimals(s); closed != 0 {
		return s, false
	}
	for _, minus := range []string{"-", "\u2212"} {
		if rest, ok := strings.CutSuffix(s, minus); ok {
			// A second dash leaves it unclear what either one means.
			last, _ := utf8.DecodeLastRuneInString(strings.TrimSpace(rest))
			if !strings.ContainsRune("-–—\u2212", last) {
				return rest, true
			}
		}
	}
	return s, false
}

// cutNoDecimals takes off the dash that closes a round amount in place of its
// decimals, and returns the mark before it, or zero where there is none.
func cutNoDecimals(s string) (string, byte) {
	for _, end := range []string{".-", ",-", ".–", ",–", ".—", ",—"} {
		if rest, ok := strings.CutSuffix(s, end); ok {
			return rest, end[0]
		}
	}
	return s, 0
}

// cutCurrency takes one sign or code off either end. One right after a minus
// stays on: "50-€" is more likely a round 50 than a credit.
func cutCurrency(s string) (rest, currency string, ok bool) {
	for sign := range signs {
		if rest, ok := strings.CutPrefix(s, sign); ok {
			return rest, sign, true
		}
		if rest, ok := strings.CutSuffix(s, sign); ok && !endsInMinus(rest) {
			return rest, sign, true
		}
	}
	if len(s) >= 3 {
		if code := strings.ToUpper(s[:3]); isCode(code) {
			return s[3:], code, true
		}
		if code := strings.ToUpper(s[len(s)-3:]); isCode(code) && !endsInMinus(s[:len(s)-3]) {
			return s[:len(s)-3], code, true
		}
	}
	return s, "", false
}

// endsInMinus reports a closing minus, which the dash of a round amount is not.
func endsInMinus(s string) bool {
	_, closed := cutNoDecimals(s)
	return closed == 0 && (strings.HasSuffix(s, "-") || strings.HasSuffix(s, "\u2212"))
}

func isCode(s string) bool { return len(s) == 3 && slices.Contains(strings.Fields(codes), s) }

// agree reduces the signs and codes of one amount to a single code.
func agree(found []string) (string, bool) {
	var code, sign string
	for _, f := range found {
		if signs[f] != "" {
			if sign != "" && sign != f {
				return "", false
			}
			sign = f
		} else {
			if code != "" && code != f {
				return "", false
			}
			code = f
		}
	}
	switch {
	case sign == "":
		return code, true
	case code == "":
		return signs[sign], true
	}
	return code, code == signs[sign] || strings.Contains(shared[sign], code)
}

// read turns digits and separators into thousandths, and reports whether
// decimals are written. closed is the decimal mark already taken off the end of
// s, or zero.
func read(s, code string, closed byte) (thousandths int64, written, ok bool) {
	number, decimals := s, ""
	grouped := []*regexp.Regexp{whole, spaceGrouped, aposGrouped, commaGrouped, dotGrouped}
	comma, dot := strings.LastIndexByte(s, ','), strings.LastIndexByte(s, '.')
	if closed != 0 {
		// The decimal mark is spent, so only the other one can group.
		other := commaGrouped
		if closed == ',' {
			other = dotGrouped
		}
		grouped = []*regexp.Regexp{whole, spaceGrouped, aposGrouped, other}
	} else if last := max(comma, dot); last >= 0 {
		mark := s[last : last+1]
		head, tail := s[:last], s[last+1:]
		other := commaGrouped
		if mark == "," {
			other = dotGrouped
		}
		switch {
		case comma >= 0 && dot >= 0:
			number, decimals, grouped = head, tail, []*regexp.Regexp{other}
		case strings.Count(s, mark) > 1:
			// One mark more than once can only group thousands.
		case len(tail) == 3 && !strings.Contains(head, " ") && (commaGrouped.MatchString(s) || dotGrouped.MatchString(s)):
			// Money has two decimals, so three digits are thousands, unless
			// the currency has three.
			if code != "" && strings.Contains(threeDecimals, code) {
				if mark == "," {
					return 0, false, false
				}
				number, decimals = head, tail
			}
		default:
			number, decimals, grouped = head, tail, []*regexp.Regexp{whole, spaceGrouped, aposGrouped}
		}
		if number != s && !decimalDigits.MatchString(decimals) {
			return 0, false, false
		}
	}
	if !slices.ContainsFunc(grouped, func(r *regexp.Regexp) bool { return r.MatchString(number) }) {
		return 0, false, false
	}
	digits := strings.NewReplacer(" ", "", "'", "", ",", "", ".", "").Replace(number)
	if len(digits) > 12 {
		return 0, false, false
	}
	n, err := strconv.ParseInt(digits+(decimals + "000")[:3], 10, 64)
	return n, decimals != "", err == nil
}

// Format writes an amount as it is shown: "£132.08", "CHF 20.00", or the
// figure alone when the currency is unknown.
func Format(thousandths int64, code string) string {
	minus := ""
	if thousandths < 0 {
		minus, thousandths = "-", -thousandths
	}
	number := strconv.FormatInt(thousandths/1000, 10)
	for i := len(number) - 3; i > 0; i -= 3 {
		number = number[:i] + "," + number[i:]
	}
	decimals := strconv.FormatInt(1000+thousandths%1000, 10)[1:]
	number += "." + strings.TrimSuffix(decimals, "0")
	for sign, c := range signs {
		if c == code {
			return minus + sign + number
		}
	}
	if code != "" {
		code += " "
	}
	return minus + code + number
}
