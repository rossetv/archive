package store

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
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
	current := map[string]string{"title": r.Title, "date": r.Date}
	for field, ref := range map[string]*api.Ref{"sender": r.Sender, "type": r.Type} {
		if ref != nil {
			current[field] = ref.Name
		}
	}
	add := func(field, why string, d classify.Doubt) {
		doubt := api.Doubt{Field: field, Why: why, Others: []api.Candidate{}}
		if v := current[field]; v != "" {
			doubt.Guess = &api.Candidate{Value: v, Printed: d.Printed}
		}
		if field == "person" {
			doubt.People = []api.Candidate{}
			for _, x := range r.People {
				doubt.People = append(doubt.People, api.Candidate{Value: x.Name})
			}
			// Of several, the doubt's printed text does not say whose it is.
			if len(r.People) == 1 {
				doubt.People[0].Printed = d.Printed
			}
		}
		for _, o := range d.Others {
			same := func(c api.Candidate) bool { return db.SameName(db.Straight(c.Value), db.Straight(o.Value)) }
			i, j := slices.IndexFunc(doubt.People, same), slices.IndexFunc(doubt.Others, same)
			switch {
			case i >= 0:
				doubt.People[i].Printed = cmp.Or(doubt.People[i].Printed, o.Printed)
			case j >= 0:
				doubt.Others[j].Printed = cmp.Or(doubt.Others[j].Printed, o.Printed)
			case !same(api.Candidate{Value: current[field]}):
				doubt.Others = append(doubt.Others, api.Candidate{Value: o.Value, Printed: o.Printed})
			}
		}
		out.Doubts = append(out.Doubts, doubt)
	}
	// A missing field comes first: it is what holds the document.
	missing := ""
	if r.Fix == "date" || r.Fix == "sender" {
		missing = r.Fix
		var d classify.Doubt
		for _, x := range ai {
			if x.Field == missing {
				d = x
			}
		}
		add(missing, r.Reason, d)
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
	return out, s.locate(ctx, id, &out)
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
