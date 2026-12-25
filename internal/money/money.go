// Package money reads and writes amounts of money. A figure is held in
// thousandths, and its currency as an ISO 4217 code, empty when unknown.
package money

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ErrUnreadable is returned for any figure or currency that cannot be read
// in one way only.
var ErrUnreadable = errors.New("unreadable amount of money")

var signs = map[string]string{"£": "GBP", "€": "EUR", "$": "USD", "¥": "JPY"}

// A sign that several currencies share gives way to a code that is one of them.
var shared = map[string]string{
	"$": "ARS AUD BBD BMD BND BSD BZD CAD CLP COP FJD GYD HKD JMD KYD LRD MXN NAD NZD SBD SGD SRD TTD TWD USD XCD",
	"¥": "CNY JPY",
}

const codes = "AED AFN ALL AMD AOA ARS AUD AWG AZN BAM BBD BDT BGN BHD BIF BMD BND BOB BRL BSD BTN BWP BYN BZD " +
	"CAD CDF CHF CLP CNY COP CRC CUP CVE CZK DJF DKK DOP DZD EGP ERN ETB EUR FJD FKP GBP GEL GHS GIP GMD GNF GTQ GYD " +
	"HKD HNL HTG HUF IDR ILS INR IQD IRR ISK JMD JOD JPY KES KGS KHR KMF KPW KRW KWD KYD KZT LAK LBP LKR LRD LSL LYD " +
	"MAD MDL MGA MKD MMK MNT MOP MRU MUR MVR MWK MXN MYR MZN NAD NGN NIO NOK NPR NZD OMR PAB PEN PGK PHP PKR PLN PYG " +
	"QAR RON RSD RUB RWF SAR SBD SCR SDG SEK SGD SHP SLE SOS SRD SSP STN SVC SYP SZL THB TJS TMT TND TOP TRY TTD TWD TZS " +
	"UAH UGX USD UYU UZS VES VND VUV WST XAF XCD XCG XOF XPF YER ZAR ZMW ZWG"

// Currencies with three decimals, where "1,234" may well not be a thousand.
const threeDecimals = "BHD IQD JOD KWD LYD OMR TND"

var (
	// Groups are of three digits after a first of one to three, so that
	// nothing else passes for a thousands separator.
	whole         = regexp.MustCompile(`^[0-9]{1,12}$`)
	commaGrouped  = regexp.MustCompile(`^[1-9][0-9]{0,2}(,[0-9]{3}){1,3}$`)
	dotGrouped    = regexp.MustCompile(`^[1-9][0-9]{0,2}(\.[0-9]{3}){1,3}$`)
	spaceGrouped  = regexp.MustCompile(`^[1-9][0-9]{0,2}( [0-9]{3}){1,3}$`)
	decimalDigits = regexp.MustCompile(`^[0-9]{1,3}$`)

	spaces = strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\u2009", " ")
)

// Parse reads an amount. The figure may carry a minus, and a currency sign or
// code before or after it; currency is a sign or code given apart from the
// figure, or empty. The code returned is empty when neither names one.
func Parse(figure, currency string) (thousandths int64, code string, err error) {
	s := strings.TrimSpace(spaces.Replace(figure))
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

	// Signs, codes and one minus come off both ends until the number is left.
	negative := false
	for {
		s = strings.TrimSpace(s)
		if !negative {
			if s, negative = cutMinus(s); negative {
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
	thousandths, ok = read(s, code)
	if !ok {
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

// cutCurrency takes one sign or code off either end.
func cutCurrency(s string) (rest, currency string, ok bool) {
	for sign := range signs {
		if rest, ok := strings.CutPrefix(s, sign); ok {
			return rest, sign, true
		}
		if rest, ok := strings.CutSuffix(s, sign); ok {
			return rest, sign, true
		}
	}
	if len(s) >= 3 && isCode(s[:3]) {
		return s[3:], s[:3], true
	}
	if len(s) >= 3 && isCode(s[len(s)-3:]) {
		return s[:len(s)-3], s[len(s)-3:], true
	}
	return s, "", false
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

// read turns digits and separators into thousandths.
func read(s, code string) (int64, bool) {
	number, decimals := s, ""
	grouped := []*regexp.Regexp{whole, spaceGrouped, commaGrouped, dotGrouped}
	comma, dot := strings.LastIndexByte(s, ','), strings.LastIndexByte(s, '.')
	if last := max(comma, dot); last >= 0 {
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
					return 0, false
				}
				number, decimals = head, tail
			}
		default:
			number, decimals, grouped = head, tail, []*regexp.Regexp{whole, spaceGrouped}
		}
		if number != s && !decimalDigits.MatchString(decimals) {
			return 0, false
		}
	}
	if !slices.ContainsFunc(grouped, func(r *regexp.Regexp) bool { return r.MatchString(number) }) {
		return 0, false
	}
	digits := strings.NewReplacer(" ", "", ",", "", ".", "").Replace(number)
	if len(digits) > 12 {
		return 0, false
	}
	n, err := strconv.ParseInt(digits+(decimals + "000")[:3], 10, 64)
	return n, err == nil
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
