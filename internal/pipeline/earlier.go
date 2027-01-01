package pipeline

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/alike"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/store"
)

// How many papers the model is shown to title a new one alike: in all, and of
// one sender, so that one named in passing leaves room for the real one.
const (
	earlierMax       = 15
	earlierPerSender = 6
)

// kind is papers of one sender and type with titles alike but for their date.
type kind struct {
	newest    classify.Earlier
	place     int  // where the document first names the sender
	onAccount bool // one of them is on an account the document prints
	strange   int  // words of the title that the document does not have
	papers    int
}

// earlier are the papers pr may see that document d may be the next of: one of
// each kind, the newest, on the accounts its text prints or from the senders it
// names. set is what the household records, also where the model is asked for
// less, and pages are what the model is shown.
func (p *Pipeline) earlier(ctx context.Context, pr authz.Principal, d document, set attributes.Set, pages []classify.Page) ([]classify.Earlier, error) {
	if !set.On("sender") || !set.On("type") {
		return nil, nil
	}
	var shown strings.Builder
	for _, pg := range pages {
		shown.WriteString(pg.Text + "\n")
	}
	words := spaced(shown.String())
	places, err := p.sendersNamed(ctx, pr, words)
	if err != nil {
		return nil, err
	}
	text, err := readText(ctx, p.DB.R, d.id)
	if err != nil {
		return nil, err
	}
	cases, _, err := accountCases(ctx, p.DB.R, set, text)
	if err != nil {
		return nil, err
	}
	accounts := []int64{}
	for _, c := range cases {
		for _, k := range c.known {
			accounts = append(accounts, k.value)
		}
	}
	if len(places) == 0 && len(accounts) == 0 {
		return nil, nil
	}
	hidden, err := p.otherIDs(ctx, text.all)
	if err != nil {
		return nil, err
	}
	has := map[string]bool{}
	for _, w := range strings.Fields(words) {
		has[w] = true
	}
	senderList, _ := json.Marshal(slices.AppendSeq([]int64{}, maps.Keys(places))) // numbers into memory: cannot fail
	accountList, _ := json.Marshal(accounts)

	vis, args := authz.Visible(pr, "d", authz.Live)
	// The model is told to copy these, which must not copy a guess.
	for _, key := range []string{"'title'", "'sender'", "'type'"} {
		vis += " AND NOT " + store.Guessed("d.id", key)
	}
	//nolint:gosec // the conditions are fixed text and numbers
	rows, err := p.DB.R.QueryContext(ctx, `WITH own AS (SELECT v.document_id AS id FROM document_values v JOIN attributes a ON a.id = v.attribute_id
			WHERE v.value_id IN (SELECT value FROM json_each(?)) AND NOT `+store.Guessed("v.document_id", "a.key")+`)
		SELECT d.sender_id, d.type_id, `+alike.Function+`(d.title), d.title, s.name, t.name, d.id IN own
		FROM documents d JOIN senders s ON s.id = d.sender_id JOIN types t ON t.id = d.type_id
		WHERE (d.sender_id IN (SELECT value FROM json_each(?)) OR d.id IN own) AND d.id <> ? AND `+query.PileMember("d")+` AND `+vis+`
		ORDER BY COALESCE(d.doc_date, '') DESC, d.id DESC`, append([]any{string(accountList), string(senderList), d.id}, args...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var kinds []*kind
	byPile := map[query.Pile]*kind{}
	for rows.Next() {
		var of query.Pile
		var paper classify.Earlier
		var onAccount bool
		if err := rows.Scan(&of.Sender, &of.Type, &of.Stem, &paper.Title, &paper.Sender, &paper.Type, &onAccount); err != nil {
			return nil, err
		}
		if hidden(paper.Title) {
			continue
		}
		k := byPile[of]
		if k == nil {
			k = &kind{newest: paper, place: len(words)}
			if at, named := places[of.Sender]; named {
				k.place = at
			}
			for _, w := range strings.Fields(spaced(of.Stem)) {
				if !has[w] {
					k.strange++
				}
			}
			byPile[of] = k
			kinds = append(kinds, k)
		}
		k.papers++
		k.onAccount = k.onAccount || onAccount
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return mostLikely(kinds), nil
}

// mostLikely picks from kinds, which come newest first: those on the document's
// own account, then of the sender named first, then those whose title has the
// fewest words that are not in the document, then those of most papers.
func mostLikely(kinds []*kind) []classify.Earlier {
	slices.SortStableFunc(kinds, func(a, b *kind) int {
		own := func(k *kind) int {
			if k.onAccount {
				return 0
			}
			return 1
		}
		return cmp.Or(cmp.Compare(own(a), own(b)), cmp.Compare(a.place, b.place), cmp.Compare(a.strange, b.strange), cmp.Compare(b.papers, a.papers))
	})
	var out []classify.Earlier
	taken := map[string]int{}
	for _, k := range kinds {
		if len(out) == earlierMax {
			break
		}
		if taken[k.newest.Sender]++; taken[k.newest.Sender] <= earlierPerSender {
			out = append(out, k.newest)
		}
	}
	return out
}

// sendersNamed are the senders pr may see that words, a text as spaced gives it,
// names, by id, with where it first does.
func (p *Pipeline) sendersNamed(ctx context.Context, pr authz.Principal, words string) (map[int64]int, error) {
	vis, args := authz.Visible(pr, "d", authz.Live)
	//nolint:gosec // the condition is fixed text and numbers
	rows, err := p.DB.R.QueryContext(ctx, `SELECT s.id, s.name FROM senders s
		WHERE EXISTS (SELECT 1 FROM documents d WHERE d.sender_id = s.id AND `+vis+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		name = spaced(name)
		if utf8.RuneCountInString(name) < len("  ")+2 { // one character is no name to look for
			continue
		}
		if at := strings.Index(words, name); at >= 0 {
			out[id] = at
		}
	}
	return out, rows.Err()
}

// spaced is s folded, its words one space apart with one at each end, so that a
// name is found only as whole words.
func spaced(s string) string {
	return " " + strings.Join(strings.FieldsFunc(db.Fold(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ") + " "
}

// otherIDs says of a title whether it prints a known ID that text does not:
// such an ID goes to the provider only with a document that prints it. IDs of
// an attribute that is off count too.
func (p *Pipeline) otherIDs(ctx context.Context, text string) (func(title string) bool, error) {
	rows, err := p.DB.R.QueryContext(ctx, `SELECT shown FROM attribute_ids`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	known := idmatch.NewMatcher(ids)
	printed := map[string]bool{}
	for _, id := range known.Find(text) {
		printed[idmatch.Norm(id)] = true
	}
	return func(title string) bool {
		return slices.ContainsFunc(known.Find(title), func(id string) bool { return !printed[idmatch.Norm(id)] })
	}, rows.Err()
}
