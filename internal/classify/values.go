package classify

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/cleantext"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/money"
)

// Value is what the model gave for one attribute. Which parts are set follows
// the attribute's kind.
type Value struct {
	Names []string // one name, or several
	// IDs holds an ID as the document prints it, then any others it prints.
	IDs      []string
	Text     string // free text, or a date as YYYY-MM-DD
	Amount   int64  // thousandths
	Currency string // ISO 4217 code, empty when the document names none
}

// Account is one of the accounts a doubt about an ID attribute offers.
type Account struct {
	Value int64    `json:"value,omitempty"` // 0 for a new one
	IDs   []string `json:"ids"`             // as the document prints them
}

// maxIDs bounds what one answer can put on an account.
const maxIDs = 10

// given is an attribute's property as the model wrote it.
type given struct {
	s        string
	list     []string
	ID       string   `json:"id"`
	Others   []string `json:"others"`
	Figure   string   `json:"figure"`
	Currency string   `json:"currency"`
}

// readAdded checks that the answer has every property the form asked for, and
// reads those of the attributes that answer has no field for.
func (a *answer) readAdded(raw []byte, in Input) error {
	var props map[string]json.RawMessage
	if err := json.Unmarshal(raw, &props); err != nil {
		return err
	}
	_, required := makeForm(in.Attributes, in.Only)
	for _, name := range required {
		// An answer without it says the text can be read.
		if name == "unreadable" {
			continue
		}
		if v, ok := props[name]; !ok || string(v) == "null" {
			return fmt.Errorf("no %s", name)
		}
	}
	a.added = map[string]given{}
	for _, x := range asked(in.Attributes, in.Only) {
		if isFive(x) {
			continue
		}
		g, err := readGiven(x, props[property(x)])
		if err != nil {
			return err
		}
		a.added[x.Key] = g
	}
	return nil
}

// readGiven reads x's property of an answer.
func readGiven(x attributes.Attribute, raw json.RawMessage) (given, error) {
	var g given
	var into any = &g.s
	switch x.Kind {
	case attributes.Several:
		into = &g.list
	case attributes.ID, attributes.Amount:
		into = &g
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return given{}, fmt.Errorf("%s: %w", property(x), err)
	}
	return g, nil
}

func (a answer) given(x attributes.Attribute) given {
	switch x.Builtin {
	case "sender":
		return given{s: a.Sender}
	case "type":
		return given{s: a.Type}
	case "person":
		return given{list: a.People}
	case "tag":
		return given{list: a.Tags}
	case "note":
		return given{s: a.Note}
	}
	return a.added[x.Key]
}

// reading judges an answer against the document it was read from.
type reading struct {
	offered map[string][]offer // by key
	text    string
}

func newReading(in Input, list attributes.Set) reading {
	r := reading{offered: map[string][]offer{}}
	var pages []string
	for _, p := range pickPages(in.Pages) {
		pages = append(pages, p.Text)
	}
	r.text = strings.Join(pages, "\n")
	if in.Attributes == nil {
		t := in.Taxonomy
		for key, names := range map[string][]Name{"sender": t.Senders, "type": t.Types, "person": t.People, "tag": t.Tags} {
			r.offered[key] = mostUsed(names)
		}
		return r
	}
	lists := 0
	for _, a := range list {
		if a.Kind == attributes.One || a.Kind == attributes.Several {
			lists++
		}
	}
	for _, a := range list {
		if a.Kind == attributes.One || a.Kind == attributes.Several {
			r.offered[a.Key] = mostUsedWithin(in.Names[a.Key], min(maxNamesPerKind, maxNamesInAll/lists), min(maxCharsPerKind, maxCharsInAll/lists))
		}
	}
	return r
}

// value judges what the model gave for a, and reports whether anything is left.
func (r reading) value(a attributes.Attribute, g given) (Value, bool) {
	var v Value
	switch a.Kind {
	case attributes.One:
		if n := newName(g.s, r.offered[a.Key]); n != "" {
			v.Names = []string{n}
		}
		return v, v.Names != nil
	case attributes.Several:
		v.Names, _ = r.several(a, g.list, mostNames(a))
		return v, v.Names != nil
	case attributes.ID:
		main := r.printedID(g.ID)
		if main == "" {
			return v, false
		}
		v.IDs = []string{main}
		for _, o := range g.Others {
			o = r.printedID(o)
			if o != "" && len(v.IDs) < maxIDs && !slices.ContainsFunc(v.IDs, func(m string) bool { return idmatch.Norm(m) == idmatch.Norm(o) }) {
				v.IDs = append(v.IDs, o)
			}
		}
		return v, true
	case attributes.Date:
		d := strings.TrimSpace(g.s)
		if !aDate(d) {
			return v, false
		}
		v.Text = d
		return v, true
	case attributes.Amount:
		n, code, err := money.Parse(g.Figure, g.Currency)
		if err != nil || !r.printsFigure(n, code) {
			return v, false
		}
		v.Amount, v.Currency = n, code
		return v, true
	}
	v.Text = cleantext.Line(g.s, maxNoteRunes)
	if a.Builtin == "number" && !idmatch.Printed(r.text, v.Text) {
		return Value{}, false
	}
	return v, v.Text != ""
}

// mostNames is how many names filing lets a hold.
func mostNames(a attributes.Attribute) int {
	if a.Builtin == "tag" {
		return maxTags
	}
	return MaxPeople
}

// several cleans the names given for a, keeping at most most. whole reports
// that none was refused or cut.
func (r reading) several(a attributes.Attribute, list []string, most int) (names []string, whole bool) {
	whole = true
	for _, s := range list {
		n := newName(s, r.offered[a.Key])
		switch {
		case n == "":
			whole = whole && strings.TrimSpace(s) == ""
		case slices.ContainsFunc(names, func(m string) bool { return db.SameName(m, n) }):
		case len(names) >= most:
			whole = false
		default:
			names = append(names, n)
		}
	}
	return names, whole
}

// other judges one of a doubt's alternatives.
func (r reading) other(a attributes.Attribute, s, currency string) (Value, bool) {
	g := given{s: s, ID: s}
	switch a.Kind {
	case attributes.Several:
		g.list = []string{s}
	case attributes.Amount:
		// The alternative may leave the currency to the answer's.
		if _, code, err := money.Parse(s, ""); err != nil || code == "" {
			g.Currency = currency
		}
		g.Figure = s
	}
	return r.value(a, g)
}

// word is a value written as a doubt holds it; several names have none.
func (v Value) word() string {
	switch {
	case len(v.IDs) > 0:
		return v.IDs[0]
	case len(v.Names) == 1:
		return v.Names[0]
	case v.Text != "":
		return v.Text
	case len(v.Names) == 0:
		return money.Format(v.Amount, v.Currency)
	}
	return ""
}

// printedID is id as the document prints it, or "" where it does not.
func (r reading) printedID(id string) string {
	id, cut := cleantext.Cut(id, maxNewNameRunes)
	if cut || !idmatch.Printed(r.text, id) {
		return ""
	}
	if found := idmatch.Find(r.text, []string{id}); len(found) > 0 {
		return found[0]
	}
	return id
}

// aDate takes a wider window than a document's own date: what falls due or
// runs out may be years ahead.
func aDate(s string) bool {
	t, err := time.Parse("2006-01-02", s)
	return err == nil && t.Year() >= 1900 && t.Year() <= 2199
}

var (
	figures = regexp.MustCompile(`[0-9]+(?:[.,][0-9]+)*`)
	// Thousands parted by spaces.
	spacedFigures = regexp.MustCompile(`[0-9]{1,3}(?: [0-9]{3})+(?:[.,][0-9]{1,3})?`)
	// Thousands parted by apostrophes, as in Switzerland.
	apostrophe = regexp.MustCompile(`([0-9])['’]([0-9]{3})`)
	spaces     = strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\u2009", " ")
)

// printsFigure reports whether the text prints the figure, however it is written.
func (r reading) printsFigure(thousandths int64, code string) bool {
	if thousandths < 0 {
		thousandths = -thousandths
	}
	text := spaces.Replace(r.text)
	for range 3 { // one group of thousands at a time
		text = apostrophe.ReplaceAllString(text, "$1$2")
	}
	found := figures.FindAllString(text, -1)
	for _, s := range spacedFigures.FindAllString(text, -1) {
		// No amount that is read has more than four groups, and trying every
		// tail of a long run takes its length squared.
		if groups := strings.Split(s, " "); len(groups) > 4 {
			s = strings.Join(groups[len(groups)-4:], " ")
		}
		// A count before the figure reads as its thousands, so try without it too.
		for {
			found = append(found, s)
			_, rest, ok := strings.Cut(s, " ")
			if !ok {
				break
			}
			s = rest
		}
	}
	return slices.ContainsFunc(found, func(s string) bool {
		n, _, err := money.Parse(s, code)
		return err == nil && n == thousandths
	})
}

// Settle is told which attributes apply in the collection chosen. It drops what
// does not apply, uses the best guess for a doubt that is not to be asked about
// or leaves the detail empty, and reports whether a person has to look. byPerson
// says which fields a person has set, so that a doubt about one is answered.
func (r *Result) Settle(applies, byPerson func(key string) bool) bool {
	if r.asked == nil {
		return r.NeedsLook
	}
	r.heard = heard{r.Low, r.Reason, slices.Clone(r.Doubts)}
	r.Guessed, r.Empty, r.Unasked = nil, nil, nil
	for _, a := range r.asked {
		if !applies(a.Key) {
			r.drop(a)
		}
	}
	// No date is asked for where the model gave none that could not be used.
	undated := r.Undated && !r.BadDate
	var date *Doubt
	if undated {
		if i := slices.IndexFunc(r.Doubts, func(d Doubt) bool { return d.Field == "date" }); i >= 0 {
			forgot := r.Doubts[i]
			date, r.Doubts = &forgot, slices.Delete(r.Doubts, i, i+1)
		}
	}
	// What it says of the document as a whole is no reason to ask about one detail.
	if !r.Low {
		r.Reason = ""
	}
	var kept []Doubt
	for _, d := range r.Doubts {
		if byPerson(d.Field) {
			if r.Reason == d.Why {
				r.Reason = ""
			}
			continue
		}
		// A question already put is let go where it is slight and about the title,
		// or a date that is there.
		slight := !r.Low && (d.Field == "title" || d.Field == "date" && !r.Undated)
		if r.stored && slight {
			continue
		}
		a, ok := r.asked.ByKey(d.Field)
		if ok {
			if !applies(a.Key) {
				continue
			}
			if a.Unsure == attributes.Leave {
				r.leaveEmpty(a, d)
				continue
			}
		}
		if !r.stored {
			switch {
			case ok && a.Unsure == attributes.AskMe:
			// A date that cannot be used is never guessed at.
			case d.Field == "date" && r.BadDate:
				if slight {
					continue
				}
			case d.Field == "date" && r.Low && r.readsTwoWays(d):
			default:
				r.guess(a, ok, d)
				if r.Reason == d.Why {
					r.Reason = ""
				}
				continue
			}
			d.Others = d.Others[:min(len(d.Others), maxAlternatives)]
		}
		why := r.naming(a, d)
		if r.Reason == d.Why {
			r.Reason = why
		}
		d.Why, d.Names = why, nil
		kept = append(kept, d)
	}
	r.Doubts = kept
	// There is nothing to ask of these, but History says that they were unsure.
	for _, d := range r.silent {
		if a, ok := r.asked.ByKey(d.Field); ok && a.Unsure == attributes.Guess && applies(a.Key) && !byPerson(a.Key) {
			r.guess(a, true, d)
		}
	}
	overDate := undated && aboutDate(r.Reason, date)
	if date != nil || overDate {
		r.NoDate = &DateQuestion{Doubt: date}
		if overDate {
			r.NoDate.Reason = r.Reason
		}
	}
	switch {
	case len(kept) > 0 && undated:
		// The questions left speak for themselves.
		r.Reason = ""
	case len(kept) == 0 && !r.unreadable && (overDate || r.lowOverNothing(undated, byPerson)):
		r.Low, r.Reason = false, ""
	case !r.stored && r.heard.low && !r.unreadable && len(kept) == 1 && kept[0].Field == "date":
		// The date's question is all it waits for, which filing by the sender's
		// answer has to see.
		r.Reason = kept[0].Why
	}
	// An answer about the date's order must not file a paper that can't be read,
	// so its reason does not speak of the date. Other questions speak for themselves.
	if r.unreadable && !r.stored && (len(kept) == 0 || slices.ContainsFunc(kept, func(d Doubt) bool { return d.Field == "date" })) {
		var date Doubt
		if i := slices.IndexFunc(r.whys, func(d Doubt) bool { return d.Field == "date" }); i >= 0 {
			date = r.whys[i]
		}
		if aboutDate(r.Reason, &date) {
			r.Reason = cantBeRead
		}
	}
	// A low reading that names no doubt waits, as nothing tells which detail is
	// poor. One that names some waits for pages that can't be read or a sender
	// that is to be asked for, unless a person has answered every doubt it named.
	answered := len(r.named) > 0 && !slices.ContainsFunc(r.named, func(key string) bool { return !byPerson(key) })
	low := r.Low && !answered
	if !r.stored && len(r.named) > 0 {
		sender, ok := r.asked.ByKey("sender")
		noSender := r.Sender == "" && !byPerson("sender") && ok && applies("sender") && sender.Unsure == attributes.AskMe
		low = !answered && (r.heard.low && r.unreadable || r.Low && noSender)
	}
	r.NeedsLook = len(kept) > 0 || low
	return r.NeedsLook
}

// readsTwoWays reports whether the other values of d hold the date read with its
// day and month exchanged.
func (r *Result) readsTwoWays(d Doubt) bool {
	other, ok := swapped(r.Date)
	return ok && d.offers(other)
}

func (d Doubt) offers(value string) bool {
	return slices.ContainsFunc(d.Others, func(o Alternative) bool { return o.Value == value })
}

// swapped is the date with its day and month exchanged, where that is another date.
func swapped(date string) (string, bool) {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil || t.Day() > 12 || t.Day() == int(t.Month()) {
		return "", false
	}
	return time.Date(t.Year(), time.Month(t.Day()), int(t.Month()), 0, 0, 0, 0, time.UTC).Format(time.DateOnly), true
}

// otherReading is what date would be with its day and month exchanged, where the
// words of the document it comes from print it in figures that read both ways.
func otherReading(date, printed string) (string, bool) {
	other, ok := swapped(date)
	if !ok || !PlausibleDate(other, time.Now()) {
		return "", false
	}
	for _, s := range strings.FieldsFunc(printed, func(c rune) bool { return !strings.ContainsRune("0123456789/.-", c) }) {
		s = strings.Trim(strings.NewReplacer(".", "/", "-", "/").Replace(s), "/")
		for _, layout := range []string{"2/1/2006", "2/1/06"} {
			if t, err := time.Parse(layout, s); err == nil && slices.Contains([]string{date, other}, t.Format(time.DateOnly)) {
				return other, true
			}
		}
	}
	return "", false
}

// guess settles a doubt that is not to be asked about with the best value there
// is, and records what became of the detail. An ID is left to the caller.
func (r *Result) guess(a attributes.Attribute, isAttribute bool, d Doubt) {
	if !isAttribute {
		// A date is never taken from what it might also be: the paper keeps the
		// one it has filed, or has none.
		if d.Field == "title" && r.Title == "" && len(d.Others) > 0 {
			r.Title, r.Fields = d.Others[0].Value, r.Fields|FieldTitle
		}
		if r.Holds(d.Field) {
			r.Guessed = append(r.Guessed, d.Field)
		}
		return
	}
	switch a.Kind {
	case attributes.ID:
		r.Unasked = append(r.Unasked, d)
		return
	case attributes.Several:
		names := r.names(a)
		none := len(names) == 0
		for i, o := range d.Others {
			if !o.AsLikely && (!none || i != 0) || len(names) >= mostNames(a) {
				continue
			}
			if n := o.Value; !slices.ContainsFunc(names, func(m string) bool { return sameName(m, n) }) {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			r.put(a, Value{Names: names})
		}
	default:
		if v, ok := r.first[a.Key]; ok && !r.Holds(a.Key) {
			r.put(a, v)
		}
	}
	if r.Holds(a.Key) {
		r.Guessed = append(r.Guessed, a.Key)
	} else {
		r.Empty = append(r.Empty, a.Key)
	}
}

// Holds reports whether the reading has a value for the detail key.
func (r *Result) Holds(key string) bool {
	switch key {
	case "title":
		return r.Title != ""
	case "date":
		return r.Date != ""
	case "sender":
		return r.Sender != ""
	case "type":
		return r.Type != ""
	case "person":
		return len(r.People) > 0
	case "tag":
		return len(r.Tags) > 0
	case "note":
		return r.Note != ""
	}
	_, ok := r.Values[key]
	return ok
}

// Doubted reports whether the model was unsure of the detail key.
func (r *Result) Doubted(key string) bool { return slices.Contains(r.named, key) }

// names are those the reading holds for a, which holds several.
func (r *Result) names(a attributes.Attribute) []string {
	switch a.Builtin {
	case "person":
		return r.People
	case "tag":
		return r.Tags
	}
	return r.Values[a.Key].Names
}

// put gives a the value v, in the place the reading keeps it.
func (r *Result) put(a attributes.Attribute, v Value) {
	switch a.Builtin {
	case "sender":
		r.Sender, r.Fields = v.Names[0], r.Fields|FieldSender
	case "type":
		r.Type, r.Fields = v.Names[0], r.Fields|FieldType
	case "person":
		r.People, r.Fields = v.Names, r.Fields|FieldPerson
	case "tag":
		r.Tags, r.Fields = v.Names, r.Fields|FieldTags
	case "note":
		r.Note, r.Fields = v.Text, r.Fields|FieldNote
	default:
		if r.Values == nil {
			r.Values = map[string]Value{}
		}
		r.Values[a.Key] = v
	}
}

// Without judges the reading again, once Settle has, as if the model had not
// doubted the fields that settled names: what it said of the rest still counts.
func (r *Result) Without(settled, applies, byPerson func(key string) bool) bool {
	if r.asked == nil {
		return r.NeedsLook
	}
	r.Low, r.Reason = r.heard.low, r.heard.reason
	for _, d := range r.whys {
		if settled(d.Field) && d.Why == r.Reason {
			r.Reason = ""
		}
	}
	r.Doubts = slices.DeleteFunc(slices.Clone(r.heard.doubts), func(d Doubt) bool { return settled(d.Field) })
	r.named = slices.DeleteFunc(r.named, settled)
	if len(r.named) == 0 && r.Reason == "" && !r.unreadable {
		r.Low = false
	}
	return r.Settle(applies, byPerson)
}

// DateMissing is why a document without a date waits where nothing else was said.
const DateMissing = "The date is missing"

// cantBeRead is why an unreadable paper waits where what was said of it would
// not keep it waiting.
const cantBeRead = "Most of the text can’t be read"

var dateWord = regexp.MustCompile(`(?i)\b(dates?|dated|undated)\b`)

// notADate speaks of how current something is, not of a date.
var notADate = regexp.MustCompile(`(?i)\b(up[ -]to|out[ -]of|(year|month)[ -]to)[ -]date\b`)

// aboutDate reports whether reason, why a document without a date was to wait,
// is about that date. date is the doubt about it: without one, a reason that
// mentions a date may be about anything.
func aboutDate(reason string, date *Doubt) bool {
	if date == nil {
		return reason == DateMissing
	}
	return reason == "" || reason == DateMissing || reason == date.Why || dateWord.MatchString(notADate.ReplaceAllString(reason, ""))
}

// lowOverNothing reports whether all that made the reading low is what the
// document does not print, so that there is nothing to look at.
func (r *Result) lowOverNothing(undated bool, byPerson func(key string) bool) bool {
	isSilent := func(is func(Doubt) bool) bool { return slices.ContainsFunc(r.silent, is) }
	if len(r.silent) == 0 || slices.ContainsFunc(r.named, func(key string) bool {
		return !byPerson(key) && (!undated || key != "date") && !isSilent(func(d Doubt) bool { return d.Field == key })
	}) {
		return false
	}
	return r.Reason == "" || isSilent(func(d Doubt) bool { return r.Reason == d.Why })
}

// Stored is the reading that a filed document without a date waits on, for Settle
// to judge as it would a new one.
func Stored(set attributes.Set, reason string, doubts []Doubt) Result {
	r := Result{Low: true, Undated: true, Reason: reason, asked: asked(set, ""), stored: true}
	for _, d := range doubts {
		r.named = append(r.named, d.Field)
		a, ok := r.asked.ByKey(d.Field)
		switch {
		case ok && d.Value == "" && d.Printed == "" && len(d.Others) == 0 && len(d.Accounts) == 0 && unprintedIsSilent(a, given{}, nil):
			r.silent = append(r.silent, d)
		case ok || d.Field == "title" || d.Field == "date":
			r.Doubts = append(r.Doubts, d)
		}
	}
	return r
}

// NotSureAbout starts a reason that goes on with names from the document.
const NotSureAbout = "Not sure about "

// naming is why d is asked, saying which names it is about where that is only
// some of those a holds.
func (r *Result) naming(a attributes.Attribute, d Doubt) string {
	held := r.names(a)
	if len(d.Names) == 0 || len(d.Names) >= len(held) {
		return d.Why
	}
	return sentence(NotSureAbout + strings.Join(d.Names, ", ") + ". " + d.Why)
}

// sameName reports whether two names of one attribute are the same one.
func sameName(a, b string) bool { return db.SameName(db.Straight(a), db.Straight(b)) }

// leaveEmpty takes away what d doubts of a. Of several names that is only
// those d gives: the rest the model was sure of. Where it gives none, a slight
// doubt about the people or the tags does not take a lone name away.
func (r *Result) leaveEmpty(a attributes.Attribute, d Doubt) {
	if a.Kind != attributes.Several {
		r.drop(a)
		return
	}
	doubted := func(name string) bool {
		same := func(s string) bool { return sameName(s, name) }
		if len(d.Names) > 0 {
			return slices.ContainsFunc(d.Names, same)
		}
		return (r.Low || !isFive(a)) && same(d.Value) || slices.ContainsFunc(d.Others, func(o Alternative) bool { return same(o.Value) })
	}
	var left []string
	switch a.Builtin {
	case "person":
		r.People = slices.DeleteFunc(r.People, doubted)
		left = r.People
	case "tag":
		r.Tags = slices.DeleteFunc(r.Tags, doubted)
		left = r.Tags
	default:
		if v, ok := r.Values[a.Key]; ok {
			v.Names = slices.DeleteFunc(v.Names, doubted)
			r.Values[a.Key], left = v, v.Names
		}
	}
	if len(left) == 0 {
		r.drop(a)
	}
}

func (r *Result) drop(a attributes.Attribute) {
	switch a.Builtin {
	case "sender":
		r.Sender, r.Fields = "", r.Fields&^FieldSender
	case "type":
		r.Type, r.Fields = "", r.Fields&^FieldType
	case "person":
		r.People, r.Fields = nil, r.Fields&^FieldPerson
	case "tag":
		r.Tags, r.Fields = nil, r.Fields&^FieldTags
	case "note":
		r.Note, r.Fields = "", r.Fields&^FieldNote
	default:
		delete(r.Values, a.Key)
	}
}

var fieldOf = map[string]Field{
	"title": FieldTitle, "date": FieldDate, "sender": FieldSender, "type": FieldType,
	"person": FieldPerson, "tag": FieldTags, "note": FieldNote,
}

// cleanDoubts keeps one doubt for each field that is still open, bounded like
// the values themselves. It returns apart those with nothing to ask about, and
// for each attribute's doubt the first of its other values.
func (r reading) cleanDoubts(a answer, in Input, list attributes.Set) (out, silent []Doubt, first map[string]Value) {
	first = map[string]Value{}
	open := map[string]bool{"title": true, "date": true}
	for _, x := range list {
		open[x.Key] = !slices.Contains(in.ByHand, x.Key)
	}
	// Without the household's attributes, tags and notes are never asked about.
	if in.Attributes == nil {
		delete(open, "tag")
		delete(open, "note")
	}
	for _, d := range oneEachField(a.Doubts) {
		field := d.Field
		if !open[field] || in.SetByPerson&fieldOf[field] != 0 {
			continue
		}
		clipped := Doubt{Field: field, Why: sentence(d.Why), Printed: clean(d.Printed, maxNameRunes), WrongID: d.WrongID}
		x, isAttribute := list.ByKey(field)
		g := a.given(x)
		for _, o := range d.Others {
			var v string
			var judged Value
			switch {
			case field == "title":
				v = cleantext.Line(o.Value, maxTitleRunes)
			case field == "date":
				if v = strings.TrimSpace(o.Value); !PlausibleDate(v, time.Now()) {
					v = ""
				}
			case isAttribute:
				if j, ok := r.other(x, o.Value, g.Currency); ok {
					v, judged = j.word(), j
				}
			}
			// Of several names all that are as likely are added, however many.
			extra := o.AsLikely && isAttribute && x.Kind == attributes.Several
			if v == "" || len(clipped.Others) >= maxAlternatives && !extra {
				continue
			}
			if isAttribute && len(clipped.Others) == 0 {
				first[field] = judged
			}
			clipped.Others = append(clipped.Others, Alternative{Value: v, Printed: clean(o.Printed, maxNameRunes), AsLikely: o.AsLikely})
		}
		if field == "date" {
			// The model may leave out the other way to read the figures.
			if other, ok := otherReading(strings.TrimSpace(a.Date), d.Printed); ok && !clipped.offers(other) {
				rest := clipped.Others[:min(len(clipped.Others), maxAlternatives-1)]
				clipped.Others = append([]Alternative{{Value: other, Printed: clipped.Printed}}, rest...)
			}
		}
		if isAttribute && in.Attributes != nil {
			v, ok := r.value(x, g)
			if x.Kind == attributes.Several {
				clipped.Names = r.doubtedNames(a.Doubts, x, v.Names)
			}
			if ok {
				clipped.Value = v.word()
			} else if len(clipped.Others) == 0 && unprintedIsSilent(x, g, d.Others) {
				silent = append(silent, clipped)
				continue
			}
		}
		out = append(out, clipped)
	}
	return out, silent, first
}

// oneEachField is the first doubt of each field, with what a later one says
// against it: that the ID is wrong, and the names that are as likely.
func oneEachField(doubts []Doubt) (out []Doubt) {
	at := map[string]int{}
	for _, d := range doubts {
		d.Field = strings.ToLower(d.Field)
		i, ok := at[d.Field]
		if !ok {
			at[d.Field] = len(out)
			out = append(out, d)
			continue
		}
		out[i].WrongID = out[i].WrongID || d.WrongID
		for _, o := range d.Others {
			if o.AsLikely {
				out[i].Others = append(slices.Clip(out[i].Others), o)
			}
		}
	}
	return out
}

// doubtedNames are those of the names held for x that any of its doubts gives.
func (r reading) doubtedNames(doubts []Doubt, x attributes.Attribute, held []string) (out []string) {
	for _, name := range held {
		if slices.ContainsFunc(doubts, func(d Doubt) bool {
			return strings.EqualFold(d.Field, x.Key) &&
				slices.ContainsFunc(d.Names, func(n string) bool { return sameName(newName(n, r.offered[x.Key]), name) })
		}) {
			out = append(out, name)
		}
	}
	return out
}

// unprintedIsSilent reports whether x holds only what the document prints, so
// that with nothing printed there is no question to put. A date the model gave or
// offered is on the paper, though not one that can be stored.
func unprintedIsSilent(a attributes.Attribute, g given, offered []Alternative) bool {
	if a.Kind == attributes.Date {
		return strings.TrimSpace(g.s) == "" && !slices.ContainsFunc(offered, func(o Alternative) bool { return strings.TrimSpace(o.Value) != "" })
	}
	return a.Kind == attributes.ID || a.Kind == attributes.Amount || a.Builtin == "number"
}
