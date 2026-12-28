// Package alike says which titles are alike but for their date, which is how
// regular post is told apart from a one-off.
package alike

import (
	"database/sql/driver"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"modernc.org/sqlite"

	"github.com/rossetv/archive/internal/db"
)

// Function is the SQL function that is Stem. It exists only inside this
// program, so use it in queries and never in a table or index definition.
const Function = "pile_stem"

// memoMax bounds the titles remembered; beyond it the memo starts again.
const memoMax = 20000

var memo = struct {
	sync.RWMutex
	stems map[string]string
}{stems: map[string]string{}}

func init() {
	sqlite.MustRegisterDeterministicScalarFunction(Function, 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		title, _ := args[0].(string)
		return remembered(title), nil
	})
}

// A list asks for the same stems with every query.
func remembered(title string) string {
	memo.RLock()
	stem, ok := memo.stems[title]
	memo.RUnlock()
	if ok {
		return stem
	}
	stem = Stem(title)
	memo.Lock()
	defer memo.Unlock()
	if len(memo.stems) >= memoMax {
		clear(memo.stems)
	}
	memo.stems[title] = stem
	return stem
}

// Name is title with its date taken out, the letters as they were. A title that
// is only a date is its own name.
func Name(title string) string {
	if name := undated(title); name != "" {
		return name
	}
	return title
}

// undated is title without its dates, which may leave nothing.
func undated(title string) string {
	for {
		cut := cut(title)
		if cut == title {
			return cut
		}
		title = cut
	}
}

// Stem is Name folded, for comparing titles. An empty stem is alike with
// nothing. Stem(Stem(t)) equals Stem(t).
func Stem(title string) string {
	s := fold(undated(title))
	for {
		next := fold(cut(s))
		if next == s {
			return s
		}
		s = next
	}
}

// fold is db.Fold, without its cost where there is nothing but ASCII.
func fold(s string) string {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return db.Fold(s)
		}
	}
	return strings.ToLower(s)
}

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// Every word below is as fold gives it.
var (
	// The months in English, German, French, Spanish, Italian, Portuguese and Dutch.
	//nolint:misspell // words of other languages
	fullMonths = set(`january february march april may june july august september october november december
		januar janner februar marz mai juni juli oktober dezember
		janvier fevrier mars avril juin juillet aout septembre octobre novembre decembre
		enero febrero marzo abril mayo junio julio agosto septiembre setiembre octubre noviembre diciembre
		gennaio febbraio aprile maggio giugno luglio settembre ottobre dicembre
		janeiro fevereiro marco maio junho julho setembro outubro novembro dezembro
		januari februari maart mei augustus`)
	shortMonths = set(`jan feb mar apr jun jul aug sep sept oct nov dec mrz mrt okt dez janv fevr avr juil déc dic
		ene abr ago gen mag giu lug set ott fev out mär`)
	// Months that are also what people are called, or a word of their own.
	nameMonths = set(`march may june april august mai julio avril mars marco mayo`)
	// A title that holds one of these is about regular post, so that a month at
	// its end is a date even where the word is also a name.
	//nolint:misspell // words of other languages
	postWords = set(`bill payslip statement invoice receipt newsletter premium facture paie bulletin releve
		factura nomina extracto recibo bolletta cedolino fatura factuur loonstrook`)
	// And these end such a word in German and Dutch.
	postEndings = []string{"rechnung", "abrechnung", "auszug", "beitrag", "rekening", "strook"}
	numberSigns = set(`n no nr num number numero`)
	// A number after one of these is a number, not a year. A yearly paper that
	// this keeps out of its pile is a lesser harm than two things in one.
	//nolint:misspell // words of other languages
	numbering = set(`n no nr num number numero º invoice inv rechnung rechnungsnr facture factura fattura
		fatura factuur order ref reference bestellung commande pedido ordine
		receipt ticket claim case confirmation booking reservation account customer client member membership
		policy contract agreement certificate permit licence license application request quote quotation
		estimate voucher coupon serial tracking shipment delivery parcel consignment transaction payment
		code id pin meter room flat apartment unit box locker seat incident form file slip docket
		bon kassenbon vorgang aktenzeichen az konto kto kunde police gutschein buchung reservierung lieferung
		sendung zahlung fall akte mitglied
		recu quittance billet dossier compte contrat livraison colis paiement devis attestation certificat
		sinistre demande reclamation
		recibo boleto billete expediente confirmacion reserva cuenta cliente contrato poliza entrega envio
		paquete pago presupuesto vale siniestro reclamacion solicitud certificado comprobante albaran
		ricevuta scontrino biglietto pratica conferma prenotazione conto contratto polizza consegna spedizione
		pacco pagamento preventivo buono sinistro reclamo richiesta certificato
		talao bilhete processo confirmacao conta apolice encomenda orcamento reclamacao pedido certidao comprovativo
		bonnetje kwitantie kaartje dossier zaak bevestiging reservering boeking rekening klant polis levering
		zending pakket betaling offerte schade aanvraag certificaat`)
	// And these end such a word in German and Dutch.
	numberingEndings = []string{"nummer", "nr", "bestatigung", "bevestiging", "beleg", "quittung", "schein",
		"vertrag", "antrag", "auftrag", "ticket"}
	// The small words that lead to a date.
	leading = set(`for of from to until till in on as dated period the per fur vom von bis im am zum ab seit
		zeitraum monat jahr das des der den pour de du d en le au a depuis periode para del desde hasta el
		periodo mes di da al nel il dell do na no em o ate van voor tot vanaf op over`)
	// What joins the two ends of a range.
	joining = set(`to bis a au al ate t m tot en met and und et y e until till through - – — / & + ' .`)

	quarterWords = set(`quarter quartal trimestre trimester kwartaal`)
	weekWords    = set(`week wk kw woche semaine semana settimana w`)

	ordinal     = regexp.MustCompile(`^([0-9]{1,2})(st|nd|rd|th|e|er|re|o|a|º|ª|de|ste)?$`)
	quarterCode = regexp.MustCompile(`^[qt][1-4]$`)
	weekCode    = regexp.MustCompile(`^(kw|wk|w)[0-9]{1,2}$`)
	words       = regexp.MustCompile(`[\p{L}\p{M}\p{N}]+|[^\s\p{L}\p{M}\p{N}]`)
)

type token struct {
	start, end int
	f          string // folded
}

func (t token) word() bool {
	r, _ := utf8.DecodeRuneInString(t.f)
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

type tokens []token

func (t tokens) at(i int) string {
	if i < 0 || i >= len(t) {
		return ""
	}
	return t[i].f
}

// touches reports whether tokens i and i+1 have nothing between them.
func (t tokens) touches(i int) bool { return i >= 0 && i+1 < len(t) && t[i].end == t[i+1].start }

func (t tokens) number(i, least, most int) bool {
	s := t.at(i)
	n, err := strconv.Atoi(s)
	return err == nil && s[0] != '+' && s[0] != '-' && n >= least && n <= most
}

func (t tokens) year(i int) bool { return len(t.at(i)) == 4 && t.number(i, 1900, 2099) }

func (t tokens) month(i int) bool { return fullMonths[t.at(i)] || shortMonths[t.at(i)] }

func (t tokens) day(i int) bool {
	m := ordinal.FindStringSubmatch(t.at(i))
	if m == nil {
		return false
	}
	n, _ := strconv.Atoi(m[1])
	return n >= 1 && n <= 31
}

// atom is one piece of a date, at tokens [from, to).
type atom struct {
	from, to int
	sure     bool // a date on its own; else only as an end of a range
	day      bool // holds the day of a month
	bare     bool // a day without its month
}

// numeric is YYYY-MM-DD, YYYY-MM, DD.MM.YYYY, MM.YYYY (the last two also with
// slashes or hyphens) or a range of years written as one, at token i.
func (t tokens) numeric(i int) (atom, bool) {
	// sep reports whether token j is a separator glued to what is on both sides.
	sep := func(j int) string {
		if s := t.at(j); (s == "-" || s == "." || s == "/") && t.touches(j-1) && t.touches(j) {
			return s
		}
		return ""
	}
	first, second := sep(i+1), sep(i+3)
	switch {
	case t.year(i) && first != "":
		if t.number(i+2, 1, 12) && len(t.at(i+2)) == 2 {
			if second == first && t.number(i+4, 1, 31) {
				return atom{from: i, to: i + 5, sure: true, day: true}, true
			}
			return atom{from: i, to: i + 3, sure: true}, true
		}
		year, _ := strconv.Atoi(t.at(i))
		if first != "." && len(t.at(i+2)) == 2 && t.number(i+2, (year+1)%100, (year+1)%100) {
			return atom{from: i, to: i + 3, sure: true}, true
		}
	case first != "":
		if t.number(i, 1, 31) && t.number(i+2, 1, 12) && second == first && t.year(i+4) {
			return atom{from: i, to: i + 5, sure: true, day: true}, true
		}
		// One digit, or a hyphen, after a word for a number is that number.
		if len(t.at(i)) <= 2 && t.number(i, 1, 12) && t.year(i+2) && (len(t.at(i)) == 2 && first != "-" || !t.ledByNumbering(i)) {
			return atom{from: i, to: i + 3, sure: true}, true
		}
	}
	return atom{}, false
}

// dayMonth is a month with the day and the year that stand beside it.
func (t tokens) dayMonth(i int) (atom, bool) {
	skip := func(j int, over ...string) int {
		for slices.Contains(over, t.at(j)) {
			j++
		}
		return j
	}
	a := atom{from: i}
	j := i
	if t.day(j) && !t.marked(j) {
		k := skip(j+1, ".", "of", "de", "d", "'")
		if !t.month(k) {
			return atom{}, false
		}
		j, a.day = k, true
	}
	if !t.month(j) {
		return atom{}, false
	}
	j++
	if t.at(j) == "." && t.touches(j-1) {
		j++
	}
	if !a.day && t.day(j) {
		a.day, a.sure = true, true
		j++
	}
	if k := skip(j, ",", "of", "de", "del"); t.year(k) {
		a.sure = true
		j = k + 1
	}
	a.sure = a.sure || a.day
	a.to = j
	return a, true
}

// part is a quarter or a week, which needs a year beside it.
func (t tokens) part(i int) (atom, bool) {
	to := 0
	switch s := t.at(i); {
	case quarterCode.MatchString(s), weekCode.MatchString(s):
		to = i + 1
	case (quarterWords[s] || weekWords[s]) && t.number(i+1, 1, 53):
		to = i + 2
	case t.day(i):
		j := i + 1
		if t.at(j) == "." {
			j++
		}
		if quarterWords[t.at(j)] {
			to = j + 1
		}
	}
	return atom{from: i, to: to}, to > 0
}

// marked reports whether token i follows a sign that says it is a number, as in
// "No. 5", which also keeps it from being a day.
func (t tokens) marked(i int) bool {
	j := i - 1
	for slices.Contains([]string{".", ":", "°", "º"}, t.at(j)) {
		j--
	}
	return t.at(j) == "#" || numberSigns[t.at(j)]
}

// numbered reports whether token i is told to be a number by what leads to it,
// or is part of a longer one.
func (t tokens) numbered(i int) bool {
	for _, j := range []int{i - 1, i + 1} {
		if s := t.at(j); (s == "." || s == ",") && t.touches(min(i, j)) {
			far := 2*j - i
			if t.touches(min(j, far)) && t.number(far, 0, 1<<30) {
				return true
			}
		}
	}
	return t.ledByNumbering(i)
}

// ledByNumbering reports whether the word before token i says a number follows.
func (t tokens) ledByNumbering(i int) bool {
	j := i - 1
	for slices.Contains([]string{".", ":", "-", "°", "º"}, t.at(j)) {
		j--
	}
	s := t.at(j)
	return s == "#" || numbering[s] || slices.ContainsFunc(numberingEndings, func(end string) bool { return strings.HasSuffix(s, end) })
}

// atoms are the pieces of dates, in order.
func (t tokens) atoms() []atom {
	var out []atom
	for i := 0; i < len(t); {
		a, ok := t.numeric(i)
		if !ok {
			a, ok = t.dayMonth(i)
		}
		if !ok {
			a, ok = t.part(i)
		}
		if !ok && t.year(i) && !t.numbered(i) {
			a, ok = atom{from: i, to: i + 1, sure: true}, true
			// "2025 March", and the two years of "2025/26".
			if t.month(i+1) && !t.day(i+2) && !t.year(i+2) {
				a.to++
			}
		}
		if !ok && t.day(i) && !t.marked(i) {
			a, ok = atom{from: i, to: i + 1, day: true, bare: true}, true
		}
		if !ok {
			i++
			continue
		}
		out = append(out, a)
		i = a.to
	}
	return out
}

// joined reports whether a and b are the two ends of one range, or one date in
// two pieces.
func (t tokens) joined(a, b atom) bool {
	if b.from-a.to > 4 || a.bare && !b.day {
		return false
	}
	for j := a.to; j < b.from; j++ {
		if !joining[t[j].f] && !leading[t[j].f] && t[j].f != "," {
			return false
		}
	}
	return true
}

// dates are the runs of tokens [from, to) that are a date.
func (t tokens) dates() [][2]int {
	var out [][2]int
	atoms := t.atoms()
	for i := 0; i < len(atoms); {
		last, sure := i, atoms[i].sure
		// A quarter or week is one with the year that stands right by it.
		for last+1 < len(atoms) && t.joined(atoms[last], atoms[last+1]) {
			last++
			sure = sure || atoms[last].sure
		}
		from, to := atoms[i].from, atoms[last].to
		i = last + 1
		if sure {
			out = append(out, [2]int{from, to})
		}
	}
	if m, ok := t.lastMonth(); ok && (len(out) == 0 || out[len(out)-1][1] <= m) {
		out = append(out, [2]int{m, m + 1})
	}
	return out
}

// lastMonth is a month that ends the title with no year or day beside it, as in
// "Electricity bill March".
func (t tokens) lastMonth() (int, bool) {
	i := len(t) - 1
	for i >= 0 && !t[i].word() {
		i--
	}
	if i < 1 || !fullMonths[t[i].f] {
		return 0, false
	}
	if !nameMonths[t[i].f] {
		return i, true
	}
	post := slices.ContainsFunc(t[:i], func(x token) bool {
		return postWords[x.f] || slices.ContainsFunc(postEndings, func(end string) bool { return strings.HasSuffix(x.f, end) })
	})
	return i, post && !leading[t[i-1].f] || post && leading[t[i-1].f] && i > 1 && postWords[t[i-2].f]
}

// lead moves from back over the small words that led to the date there.
func (t tokens) lead(title string, from int) int {
	for i := from - 1; i > 0; i-- {
		switch s := t[i].f; {
		case s == "'" && t.at(i-1) == "d":
			continue
		case !leading[s]:
			return from
		// "Check-in 2025" and "Plan A 2025" keep their last word.
		case t.at(i-1) == "-" && t.touches(i-1):
			return from
		case len(s) == 1 && title[t[i].start:t[i].end] != s:
			return from
		}
		from = i
	}
	return from
}

var (
	emptyBrackets = regexp.MustCompile(`[(\[]\s*[-–—,./]*\s*[)\]]`)
	doubled       = regexp.MustCompile(`([-–—|,:])(\s+[-–—|,:])+`)
	beforeComma   = regexp.MustCompile(`\s+([,;:])`)
)

const trimmed = " \t\r\n-–—,.;:/|·_&+"

// tidy joins up what taking a date out has left.
func tidy(s string) string {
	s = emptyBrackets.ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	s = beforeComma.ReplaceAllString(doubled.ReplaceAllString(s, "$1"), "$1")
	for {
		t := strings.Trim(s, trimmed)
		t = strings.TrimSuffix(t, "(")
		t = strings.TrimPrefix(t, ")")
		if t == s {
			return s
		}
		s = t
	}
}

// cut takes the dates out of title once.
func cut(title string) string {
	spans := words.FindAllStringIndex(title, -1)
	t := make(tokens, len(spans))
	for i, at := range spans {
		t[i] = token{start: at[0], end: at[1], f: fold(title[at[0]:at[1]])}
	}
	var b strings.Builder
	done := 0
	for _, d := range t.dates() {
		from := t.lead(title, d[0])
		start := max(t[from].start, done)
		b.WriteString(title[done:start])
		b.WriteByte(' ')
		done = t[d[1]-1].end
	}
	b.WriteString(title[done:])
	return tidy(b.String())
}
