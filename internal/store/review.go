package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/money"
)

// ReasonOtherSender asks which account a document is on where the one it prints
// has other senders. It tells of that account, so it is not stored as the
// document's reason.
const ReasonOtherSender = "This account usually comes from someone else."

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
		case strings.Contains(reason, ai.OutOfCredit):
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
	case reason == "Password protected":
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
	if out.Cause == "unread_pages" && len(pages) > 0 {
		out.Doubts = append(out.Doubts, api.Doubt{Field: "read", Why: r.Reason, Page: pages[0], Others: []api.Candidate{}})
	}
	if err := s.locate(ctx, id, &out); err != nil {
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
			if spare, err := bare(ctx, s.db.R, account); err != nil {
				return err
			} else if spare {
				continue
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
		return d.Field != field && (reason == d.Why ||
			len(d.Accounts) > 0 && (reason == ReasonCheckAccount || reason == ReasonMisread))
	})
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
			if now.offered, now.withheld, err = s.offeredAccounts(ctx, p, set, a, d.Accounts, printed); err != nil {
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
// provider and ID, and each new ID alone. A known ID that p's documents do not
// show is offered alone where the document prints it, else not at all, and
// withheld reports that a known account was left out so.
func (s *Store) offeredAccounts(ctx context.Context, p authz.Principal, set attributes.Set, a attributes.Attribute, choices []classify.Account, printed func(string) bool) (out []api.Candidate, withheld bool, err error) {
	// An ID may have got its account, or another one, since the filing.
	var known []int64
	owners := map[string]int64{}
	for _, c := range choices {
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
	for _, c := range choices {
		had := len(out)
		for _, id := range c.IDs {
			o := api.Candidate{Value: id, ID: id, Printed: id}
			x := accounts[cmp.Or(owners[idmatch.Norm(id)], c.Value)]
			switch {
			case slices.ContainsFunc(x.IDs, func(seen string) bool { return idmatch.Norm(seen) == idmatch.Norm(id) }):
				o.Value = x.Written(id)
			case c.Value != 0 && !printed(id):
				continue
			}
			out = append(out, o)
			// A known account is one answer, however many of its IDs are printed.
			if c.Value != 0 {
				break
			}
		}
		withheld = withheld || c.Value != 0 && len(out) == had
	}
	return out, withheld, nil
}

// locate sets the page each candidate is printed on, where one holds it.
func (s *Store) locate(ctx context.Context, id int64, out *api.ReviewResponse) error {
	var all []*api.Candidate
	for i := range out.Doubts {
		all = append(all, out.Doubts[i].Candidates()...)
	}
	if len(all) == 0 {
		return nil
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT page, text FROM pages WHERE document_id = ? ORDER BY page`, id)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var page int
		var text string
		if err := rows.Scan(&page, &text); err != nil {
			return err
		}
		on := spell(text)
		for _, c := range all {
			if c.Printed == "" {
				c.Printed = c.Value
			}
			// One or two letters are found anywhere and show nothing.
			if want := spell(c.Printed).folded; c.Page == 0 && len(want) > 2 {
				// The mark is searched for as the page spells it.
				if found, ok := on.find(want); ok {
					c.Page, c.Printed = page, found
				}
			}
		}
	}
	return rows.Err()
}

// spelt is a text with its spaces made single, the form it is compared in, and
// where in the text each rune of that form stands.
type spelt struct {
	text, folded string
	at           []int
}

func spell(s string) spelt {
	words := strings.Fields(s)
	out := spelt{text: strings.Join(words, " ")}
	folded := make([]string, len(words))
	start := 0
	for i, w := range words {
		folded[i] = strings.ToLower(db.Straight(w))
		if i > 0 {
			out.at = append(out.at, start-1)
		}
		// db.Straight only drops runes from the end of a word.
		n := utf8.RuneCountInString(folded[i])
		for j := range w {
			if n == 0 {
				break
			}
			out.at, n = append(out.at, start+j), n-1
		}
		start += len(w) + 1
	}
	out.folded = strings.Join(folded, " ")
	return out
}

// find returns the part of the text that reads as want, itself a folded form.
func (s spelt) find(want string) (string, bool) {
	i := strings.Index(s.folded, want)
	if i < 0 {
		return "", false
	}
	first := utf8.RuneCountInString(s.folded[:i])
	last := s.at[first+utf8.RuneCountInString(want)-1]
	_, size := utf8.DecodeRuneInString(s.text[last:])
	return s.text[s.at[first] : last+size], true
}
