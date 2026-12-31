package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/money"
	"github.com/rossetv/archive/internal/wholeword"
)

// ReasonOtherSender asks which account a document is on where the one it prints
// has other senders. It tells of that account, so it is not stored as the
// document's reason.
const ReasonOtherSender = "This account usually comes from someone else."

// ReasonFits asks which of several known accounts the printed number is another
// writing of, such as two IBANs that end in it.
const ReasonFits = "Its number fits more than one account."

// The lines a document keeps in place of an account question's own, which may
// tell of an account.
const (
	ReasonCheckAccount = "Check which account this is."
	ReasonMisread      = "The ID may have been misread."
)

// blockedByAI is ai_blocked for a document whose AI call could not be made or
// was refused.
const blockedByAI = 1

// cause names why a document needs a look, from what the pipeline stored, and
// whether reading it again may help.
func cause(step, reason string, blocked int, doubt, unread bool) (string, bool) {
	name := "failed"
	switch {
	case step == "collection":
		name = "no_collection"
	case blocked == blockedByAI:
		switch {
		case reason == "Set a model and its key in Settings":
			name = "no_key"
		case reason == ReasonProviderDown:
			name = "ai_down"
		case slices.ContainsFunc(ai.KeyRefusals, func(said string) bool { return strings.Contains(reason, said) }):
			name = "key_refused"
		case strings.Contains(reason, ai.OutOfCredit), strings.Contains(reason, ai.SpendCapped):
			name = "no_credit"
		case strings.Contains(reason, "too large"):
			name = "too_large"
		default:
			name = "ai_refused"
		}
	case step == "date":
		name = "no_date"
	case step == "sender":
		name = "no_sender"
	case unread:
		name = "unread_pages"
	case doubt:
		name = "doubt"
	case reason == ReasonLocked:
		name = "locked"
	case reason == "Too many pages" || strings.HasPrefix(reason, "This picture is too large"):
		name = "too_large"
	case reason == "Could not be read as a PDF" || reason == "This kind of image is not supported":
		name = "unreadable"
	case reason == "No text could be read" || reason == "No text to classify":
		name = "no_text"
	}
	// A missing or refused key, and a file too big to send, fail the same way again.
	return name, step == "retry" && name != "no_key" && name != "key_refused" && name != "too_large"
}

// Review returns what a person has to settle on a document that needs a look;
// for any other document it has no cause and no doubts. A candidate's Printed
// text is what to look for on its page.
func (s *Store) Review(ctx context.Context, p authz.Principal, id int64) (api.ReviewResponse, error) {
	out := api.ReviewResponse{Doubts: []api.Doubt{}}
	r, err := s.find(ctx, p, id)
	if err != nil {
		return out, err
	}
	if r.trashedAt.Valid {
		return out, ErrNotFound
	}
	if r.Status != statusNeeds {
		return out, nil
	}
	out.Cause, out.CanRetry, out.Reason = r.Cause, r.CanRetry, r.Reason
	if r.Cause == "locked" && p.Has(authz.Edit) {
		ids, err := s.LockedPapers(ctx, p)
		if err != nil {
			return out, err
		}
		others := len(slices.DeleteFunc(ids, func(other int64) bool { return other == id }))
		out.LockedOthers = &others
	}
	own := r.Cause
	if r.Cause == "copy" {
		own = r.under
		if out.Copy, err = s.copyQuestion(ctx, p, id); err != nil {
			return out, err
		}
	}
	var stored, missed string
	var doubted bool
	if err := s.db.R.QueryRowContext(ctx, `SELECT doubts, missed_pages, doubt FROM documents WHERE id = ?`, id).Scan(&stored, &missed, &doubted); err != nil {
		return out, err
	}
	var ai []classify.Doubt
	// What the AI doubted stands only while the document waits on that reading.
	if stored != "" && (doubted || r.Fix == "date" || r.Fix == "sender") {
		if err := json.Unmarshal([]byte(stored), &ai); err != nil {
			return out, err
		}
	}
	set, err := attributes.Load(ctx, s.db.R)
	if err != nil {
		return out, err
	}
	// What an attribute that is off or deleted was doubted for waits with it.
	ai = slices.DeleteFunc(ai, func(d classify.Doubt) bool { return d.Field != "title" && d.Field != "date" && !set.On(d.Field) })
	held, err := s.reviewed(ctx, p, set, r, ai)
	if err != nil {
		return out, err
	}
	add := func(field, why string, d classify.Doubt) {
		now := held[field]
		// The why line may tell of an account that is kept from this reader.
		if now.withheld {
			why = ""
		}
		doubt := api.Doubt{Field: field, Why: why, Others: []api.Candidate{}}
		if now.several {
			doubt.People = []api.Candidate{}
			for _, name := range now.names {
				doubt.People = append(doubt.People, api.Candidate{Value: name})
			}
			// Of several, the doubt's printed text does not say whose it is.
			if len(now.names) == 1 {
				doubt.People[0].Printed = d.Printed
			}
		}
		others := make([]api.Candidate, 0, len(d.Others))
		for _, o := range d.Others {
			others = append(others, api.Candidate{Value: o.Value, Printed: o.Printed})
		}
		switch {
		case len(now.offered) > 0:
			// An account's answers are the IDs, the likeliest first.
			others = now.offered
			if now.value == "" {
				doubt.Guess, others = &others[0], others[1:]
			}
		case now.value == "" && now.added && !now.several && d.Value != "":
			doubt.Guess = &api.Candidate{Value: d.Value, Printed: d.Printed}
		}
		if now.value != "" {
			doubt.Guess = &api.Candidate{Value: now.value, ID: now.id, Printed: d.Printed}
		}
		for _, o := range others {
			same := func(c api.Candidate) bool { return db.SameName(db.Straight(c.Value), db.Straight(o.Value)) }
			i, j := slices.IndexFunc(doubt.People, same), slices.IndexFunc(doubt.Others, same)
			switch {
			case o.ID != "" && doubt.Guess != nil && idmatch.Norm(o.ID) == idmatch.Norm(doubt.Guess.ID):
				// The guess is marked where the page prints its own ID, not the doubt's first.
				if idmatch.Norm(doubt.Guess.Printed) != idmatch.Norm(o.ID) {
					doubt.Guess.Printed = o.Printed
				}
			case i >= 0:
				doubt.People[i].Printed = cmp.Or(doubt.People[i].Printed, o.Printed)
			case j >= 0:
				doubt.Others[j].Printed = cmp.Or(doubt.Others[j].Printed, o.Printed)
			case doubt.Guess == nil || !same(*doubt.Guess):
				doubt.Others = append(doubt.Others, o)
			}
		}
		out.Doubts = append(out.Doubts, doubt)
	}
	// A missing field comes first: it is what holds the document.
	missing := ""
	if r.Fix == "date" || r.Fix == "sender" && set.On("sender") {
		missing = r.Fix
		var d classify.Doubt
		for _, x := range ai {
			if x.Field == missing {
				d = x
			}
		}
		why := d.Why
		if why == "" && !ReasonOfAnother(r.Reason, missing, ai) {
			why = r.Reason
		}
		add(missing, why, d)
	}
	for _, d := range ai {
		if d.Field != missing {
			add(d.Field, d.Why, d)
		}
	}
	var pages []int
	if err := json.Unmarshal([]byte(missed), &pages); err != nil {
		return out, err
	}
	if own == "unread_pages" && len(pages) > 0 {
		out.Doubts = append(out.Doubts, api.Doubt{Field: "read", Why: r.Reason, Page: pages[0], Others: []api.Candidate{}})
	}
	if err := s.locate(ctx, id, set, len(pages) == 0, &out); err != nil {
		return out, err
	}
	return out, s.apart(ctx, p, set, &out)
}

// apart marks a doubt whose printed IDs are of different accounts. It tells no
// more than a refused save would, so only someone who could save is told.
func (s *Store) apart(ctx context.Context, p authz.Principal, set attributes.Set, out *api.ReviewResponse) error {
	if !p.Has(authz.Edit) {
		return nil
	}
	for i := range out.Doubts {
		d := &out.Doubts[i]
		a, ok := set.ByKey(d.Field)
		if !ok || a.Kind != attributes.ID {
			continue
		}
		var first int64
		for _, c := range d.Candidates() {
			if c.Page == 0 {
				continue
			}
			var account int64
			err := s.db.R.QueryRowContext(ctx, "SELECT value_id FROM attribute_ids WHERE attribute_id = ? AND norm = ?",
				a.ID, idmatch.Norm(cmp.Or(c.ID, c.Value))).Scan(&account)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				continue
			case err != nil:
				return err
			}
			d.Apart = d.Apart || first != 0 && account != first
			first = account
		}
	}
	return nil
}

// ReasonOfAnother reports whether a document's reason is that of a question
// about something other than field.
func ReasonOfAnother(reason, field string, doubts []classify.Doubt) bool {
	return slices.ContainsFunc(doubts, func(d classify.Doubt) bool {
		return d.Field != field && reasonOf(reason, d)
	})
}

// reasonOf reports whether a document's reason is that of the question d.
func reasonOf(reason string, d classify.Doubt) bool {
	return reason == d.Why || len(d.Accounts) > 0 && (reason == ReasonCheckAccount || reason == ReasonMisread)
}

// answered is what the document holds for one doubted field, to offer beside
// what else it could be.
type answered struct {
	value          string   // "" for none, and for several names
	id             string   // an account's ID in value
	names          []string // several names
	several, added bool
	offered        []api.Candidate // an account's answers
	withheld       bool            // a known account is not among them
}

// reviewed reads, by field, what each doubt is about. It leaves on a doubt about
// an account no ID that the document does not print.
func (s *Store) reviewed(ctx context.Context, p authz.Principal, set attributes.Set, r docRow, doubts []classify.Doubt) (map[string]answered, error) {
	out := map[string]answered{"title": {value: r.Title}, "date": {value: r.Date}}
	var want []attributes.Attribute
	for _, d := range doubts {
		if a, ok := set.ByKey(d.Field); ok && added(a) {
			want = append(want, a)
		}
	}
	values, err := s.values(ctx, p, set, want, []int64{r.ID})
	if err != nil {
		return nil, err
	}
	names := func(refs []api.Ref) []string {
		out := []string{}
		for _, x := range refs {
			out = append(out, x.Name)
		}
		return out
	}
	if r.Sender != nil {
		out["sender"] = answered{value: r.Sender.Name}
	}
	if r.Type != nil {
		out["type"] = answered{value: r.Type.Name}
	}
	out["person"] = answered{several: true, names: names(r.People)}
	out["tag"] = answered{several: true, names: names(r.Tags)}
	out["note"] = answered{value: r.note}
	var text strings.Builder
	err = s.each(ctx, "SELECT text FROM pages WHERE document_id = ? ORDER BY page", []any{r.ID}, func(scan func(...any) error) error {
		var page string
		err := scan(&page)
		// No printed ID runs over a line break, so none over two pages.
		text.WriteString(page + "\n")
		return err
	})
	if err != nil {
		return nil, err
	}
	printed := func(id string) bool { return idmatch.Printed(text.String(), id) }
	for i, d := range doubts {
		a, ok := set.ByKey(d.Field)
		if !ok || !added(a) {
			continue
		}
		v := values[r.ID][a.ID]
		now := answered{added: true, several: a.Kind == attributes.Several}
		switch {
		case a.Kind == attributes.Several:
			now.names = names(v.Refs)
		case len(v.Refs) > 0:
			now.value = v.Refs[0].Name
		case v.Account != nil:
			now.value, now.id = Account{Of: v.Account.Of}.Written(v.Account.ID), v.Account.ID
		case v.Amount != nil:
			thousandths, _, err := money.Parse(v.Amount.Figure, v.Amount.Currency)
			if err != nil {
				return nil, err
			}
			now.value = money.Format(thousandths, v.Amount.Currency)
		default:
			now.value = cmp.Or(v.Date, v.Text)
		}
		if a.Kind == attributes.ID {
			if now.offered, now.withheld, err = s.offeredAccounts(ctx, p, set, a, d, printed); err != nil {
				return nil, err
			}
			if d.Why == ReasonOtherSender {
				seen, err := s.seenElsewhere(ctx, p, a, d.Accounts, r.ID)
				if err != nil {
					return nil, err
				}
				if !seen {
					doubts[i].Why = ""
				}
			}
			if !printed(d.Value) {
				doubts[i].Value = ""
			}
			if !printed(d.Printed) {
				doubts[i].Printed = ""
			}
			doubts[i].Others = slices.DeleteFunc(d.Others, func(o classify.Alternative) bool { return !printed(o.Value) || o.Printed != "" && !printed(o.Printed) })
		}
		out[d.Field] = now
	}
	return out, nil
}

// seenElsewhere reports whether p sees each known account among choices on a
// document other than doc.
func (s *Store) seenElsewhere(ctx context.Context, p authz.Principal, a attributes.Attribute, choices []classify.Account, doc int64) (bool, error) {
	vis, args := authz.Visible(p, "d", authz.Live)
	for _, c := range choices {
		if c.Value == 0 {
			continue
		}
		var seen bool
		//nolint:gosec // vis is a condition with placeholders
		err := s.db.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM document_values v JOIN documents d ON d.id = v.document_id
			WHERE v.attribute_id = ? AND v.value_id = ? AND d.id <> ? AND d.awaiting_rules = 0 AND `+vis+`)`,
			append([]any{a.ID, c.Value, doc}, args...)...).Scan(&seen)
		if err != nil || !seen {
			return false, err
		}
	}
	return true, nil
}

// offeredAccounts are the answers to a doubt about an account: a known one by its
// provider and ID, and each new ID alone. An ID that the document does not print
// is no answer, but for the accounts that ReasonFits chooses between. A known ID
// that p's documents do not show is offered alone, and withheld reports that one
// was left out.
func (s *Store) offeredAccounts(ctx context.Context, p authz.Principal, set attributes.Set, a attributes.Attribute, d classify.Doubt, printed func(string) bool) (out []api.Candidate, withheld bool, err error) {
	// An ID may have got its account, or another one, since the filing.
	var known []int64
	owners := map[string]int64{}
	for _, c := range d.Accounts {
		if c.Value != 0 {
			known = append(known, c.Value)
		}
		for _, id := range c.IDs {
			var owner int64
			err := s.db.R.QueryRowContext(ctx, "SELECT value_id FROM attribute_ids WHERE attribute_id = ? AND norm = ?",
				a.ID, idmatch.Norm(id)).Scan(&owner)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				continue
			case err != nil:
				return nil, false, err
			}
			owners[idmatch.Norm(id)] = owner
			known = append(known, owner)
		}
	}
	var accounts map[int64]Account
	if len(known) > 0 {
		var err error
		if accounts, err = s.accounts(ctx, p, set, a, known); err != nil {
			return nil, false, err
		}
	}
	for _, c := range d.Accounts {
		told := false
		for _, id := range c.IDs {
			o := api.Candidate{Value: id, ID: id, Printed: id}
			x := accounts[cmp.Or(owners[idmatch.Norm(id)], c.Value)]
			seen := slices.ContainsFunc(x.IDs, func(shown string) bool { return idmatch.Norm(shown) == idmatch.Norm(id) })
			on := printed(id)
			told = told || seen || on
			if !on && (!seen || d.Why != ReasonFits) {
				continue
			}
			if seen {
				o.Value = x.Written(id)
			}
			out = append(out, o)
			// A known account is one answer, however many of its IDs are printed.
			if c.Value != 0 {
				break
			}
		}
		withheld = withheld || c.Value != 0 && !told
	}
	return out, withheld, nil
}

// locate sets the page each candidate is printed on, where one holds it whole.
// whole is whether all its pages were read.
func (s *Store) locate(ctx context.Context, id int64, set attributes.Set, whole bool, out *api.ReviewResponse) error {
	var seeks []*seek
	for i := range out.Doubts {
		field := out.Doubts[i].Field
		a, _ := set.ByKey(field)
		kind := a.Kind
		if field == "date" {
			kind = attributes.Date
		}
		// A title, type, tag, note or list value need not stand on the paper, so
		// only the words the model quoted are evidence of it. Its own name found by
		// chance is none, and only keeps it from being called not printed.
		need := field == "date" || field == "sender" || field == "person" ||
			a.Kind == attributes.ID || a.Kind == attributes.Date || a.Kind == attributes.Amount ||
			a.Kind == attributes.Text && a.Builtin != "note"
		for _, c := range out.Doubts[i].Candidates() {
			seeks = append(seeks, newSeek(c, need, kind, a.Kind == attributes.ID || a.Builtin == "number"))
		}
	}
	if len(seeks) == 0 {
		return nil
	}
	// One page is folded and held at a time, for all the candidates together.
	err := s.each(ctx, "SELECT page, text, source FROM pages WHERE document_id = ? ORDER BY page", []any{id}, func(scan func(...any) error) error {
		var number int
		var text, source string
		if err := scan(&number, &text, &source); err != nil {
			return err
		}
		if !slices.ContainsFunc(seeks, (*seek).wants) {
			return nil
		}
		folded := wholeword.New(text)
		for _, k := range seeks {
			k.look(number, text, folded, source != "layer")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, k := range seeks {
		k.settle(whole)
	}
	return nil
}

// seek looks for where one candidate is printed: the words quoted for it, and,
// for a value that need stand on the paper, any form it is written in.
type seek struct {
	c                *api.Candidate
	ids              []string // looked for in any spacing
	quoted, written  *wholeword.Wants
	name             *wholeword.Wants // the value itself, where it need not be printed and no words were quoted
	named            bool             // name is on a page
	byQuote, byValue sighting
}

// sighting is where on the paper something was found; page is 0 until it is.
type sighting struct {
	page    int
	printed string
	scanned bool
}

// longEnough drops the forms of one or two letters, which are found anywhere and
// show nothing.
func longEnough(forms ...string) []string {
	return slices.DeleteFunc(forms, func(f string) bool { return utf8.RuneCountInString(strings.TrimSpace(f)) <= 2 })
}

func newSeek(c *api.Candidate, need bool, kind attributes.Kind, isID bool) *seek {
	k := &seek{c: c}
	quoted := c.Printed
	if quoted != "" {
		if forms := longEnough(quoted); len(forms) > 0 {
			w := wholeword.Prepare(forms)
			k.quoted = &w
		}
	}
	if need {
		id := cmp.Or(c.ID, c.Value)
		w := wholeword.Prepare(longEnough(writtenForms(kind, id)...))
		k.written = &w
		if isID || c.ID != "" {
			k.ids = []string{quoted, id}
		}
	} else if quoted == "" {
		if forms := longEnough(c.Value); len(forms) > 0 {
			w := wholeword.Prepare(forms)
			k.name = &w
		}
	}
	return k
}

// wants reports whether a later page could still change what is found.
func (k *seek) wants() bool {
	return k.name != nil && !k.named || k.byQuote.page == 0 && (k.quoted != nil || k.written != nil && k.byValue.page == 0)
}

// look searches one page.
func (k *seek) look(number int, text string, folded wholeword.Text, scanned bool) {
	if !k.wants() {
		return
	}
	if k.name != nil {
		_, _, k.named = folded.FindAny(*k.name)
		return
	}
	at := func(from, to int) sighting {
		// The mark is searched for as the page spells it.
		return sighting{number, oneSpaced(text[from:to]), scanned}
	}
	if k.quoted != nil {
		if from, to, ok := folded.FindAny(*k.quoted); ok {
			k.byQuote = at(from, to)
			return
		}
	}
	if k.written == nil || k.byValue.page != 0 {
		return
	}
	from, to, ok := folded.FindAny(*k.written)
	var spelt []string
	for _, id := range k.ids {
		spelt = append(spelt, idmatch.Find(text, []string{id})...)
	}
	if len(spelt) > 0 {
		f, t, found := folded.FindAny(wholeword.Prepare(longEnough(spelt...)))
		if found && (!ok || f < from || f == from && t > to) {
			from, to, ok = f, t, true
		}
	}
	if ok {
		k.byValue = at(from, to)
	}
}

// settle puts what was found on the candidate. whole is whether every page was
// read, without which nobody knows what is not printed.
func (k *seek) settle(whole bool) {
	found := k.byQuote
	if found.page == 0 {
		found = k.byValue
	}
	if found.page == 0 {
		if k.name != nil && !k.named && whole {
			k.c.Place = api.NotPrinted
		}
		return
	}
	k.c.Page, k.c.Printed = found.page, found.printed
	if found.scanned {
		k.c.Place = api.Scanned
	}
}

var spaceRuns = regexp.MustCompile(`[\s\p{Z}]+`)

// oneSpaced makes each run of spaces one, keeping the line break a hyphen may
// stand before.
func oneSpaced(s string) string {
	return spaceRuns.ReplaceAllStringFunc(s, func(run string) string {
		if strings.Contains(run, "\n") {
			return "\n"
		}
		return " "
	})
}

// writtenForms are the ways a value may be printed: itself and, for a date or an
// amount of money, the other ways of writing it.
func writtenForms(kind attributes.Kind, value string) []string {
	switch kind {
	case attributes.Date:
		if d, err := time.Parse("2006-01-02", value); err == nil {
			return append(dateForms(d), value)
		}
	case attributes.Amount:
		if thousandths, code, err := money.Parse(value, ""); err == nil {
			// A round number alone may be anything, so it needs its currency.
			return amountForms(max(thousandths, -thousandths), code)
		}
	}
	return []string{value}
}

func dateForms(d time.Time) (forms []string) {
	day, month, year := d.Day(), int(d.Month()), d.Year()
	ordinal := "th"
	if day%10 >= 1 && day%10 <= 3 && day/10 != 1 {
		ordinal = [...]string{"st", "nd", "rd"}[day%10-1]
	}
	days := []string{strconv.Itoa(day), fmt.Sprintf("%02d", day), strconv.Itoa(day) + ordinal}
	months := []string{strconv.Itoa(month), fmt.Sprintf("%02d", month)}
	years := []string{strconv.Itoa(year), fmt.Sprintf("%02d", year%100)}
	names := []string{d.Month().String(), d.Month().String()[:3], d.Month().String()[:3] + "."}
	if d.Month() == time.September {
		names = append(names, "Sept", "Sept.")
	}
	for _, y := range years {
		for _, m := range names {
			for _, x := range days {
				forms = append(forms, x+" of "+m+" "+y, x+" "+m+" "+y, x+" "+m+", "+y, x+"-"+m+"-"+y, m+" "+x+" "+y, m+" "+x+", "+y)
			}
		}
		for _, sep := range []string{"/", ".", "-"} {
			for _, x := range days[:2] {
				for _, m := range months {
					forms = append(forms, x+sep+m+sep+y)
					// Month first reads as another date where the day could be a month.
					if day > 12 || day == month {
						forms = append(forms, m+sep+x+sep+y)
					}
				}
			}
		}
	}
	for _, sep := range []string{"/", ".", "-"} {
		forms = append(forms, d.Format("2006"+sep+"01"+sep+"02"))
	}
	return forms
}

func amountForms(thousandths int64, code string) (forms []string) {
	number := strconv.FormatInt(thousandths/1000, 10)
	decimals := fmt.Sprintf("%03d", thousandths%1000)
	if thousandths%10 == 0 {
		decimals = decimals[:2]
	}
	group := func(mark string) string {
		out := number
		for i := len(out) - 3; i > 0; i -= 3 {
			out = out[:i] + mark + out[i:]
		}
		return out
	}
	var full, round []string
	for _, x := range [][2]string{{"", "."}, {"", ","}, {",", "."}, {".", ","}, {" ", "."}, {" ", ","}, {"'", "."}} {
		n := group(x[0])
		full = append(full, n+x[1]+decimals)
		if thousandths%1000 == 0 {
			round = append(round, n, n+x[1]+"-")
		}
	}
	forms = append(forms, full...)
	if code == "" {
		return forms
	}
	units := []string{code}
	for _, sign := range []string{"£", "€", "$", "¥"} {
		if strings.HasPrefix(money.Format(0, code), sign) {
			units = append(units, sign)
		}
	}
	for _, n := range append(full, round...) {
		for _, u := range units {
			forms = append(forms, u+n, u+" "+n, n+u, n+" "+u)
		}
	}
	return forms
}
