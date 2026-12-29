package pipeline

// Papers read at the same time are each given the names there were when it
// began, so that several of them can make the same new name, each in its own
// spelling. One that would make a name resembling one made since is asked about
// once more, with the names of now. Spellings with no word in common are both
// made: asking about every paper read beside a new name would cost twice over.

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
)

// turn is held by one at a time. Waiting for it does not take it.
type turn struct {
	mu   sync.Mutex
	held chan struct{} // closed when it ends; nil while nobody has it
}

func (t *turn) take() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.held != nil {
		return false
	}
	t.held = make(chan struct{})
	return true
}

func (t *turn) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	close(t.held)
	t.held = nil
}

func (t *turn) wait(ctx context.Context) error {
	t.mu.Lock()
	held := t.held
	t.mu.Unlock()
	if held == nil {
		return ctx.Err()
	}
	select {
	case <-held:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var errTurnTaken = errors.New("another paper is making new names")

// lastIDs are the highest ids given out so far, by table. No id is used twice,
// so a value above them was made since.
type lastIDs map[string]int64

func (p *Pipeline) lastIDs(ctx context.Context) (lastIDs, error) {
	rows, err := p.DB.R.QueryContext(ctx, `SELECT name, seq FROM sqlite_sequence`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	last := lastIDs{}
	for rows.Next() {
		var table string
		var id int64
		if err := rows.Scan(&table, &id); err != nil {
			return nil, err
		}
		last[table] = id
	}
	return last, rows.Err()
}

// of is the highest id of the attribute's values; nil knows of none made since.
func (l lastIDs) of(x attributes.Attribute) int64 {
	if l == nil {
		return math.MaxInt64
	}
	if table := x.Source().Values; !strings.HasPrefix(table, "(") {
		return l[table]
	}
	return l["attribute_values"]
}

// namesFor are the names pr may see of each list attribute, or of only that one,
// the most used of each. Those made since last count as the most used of all.
func (p *Pipeline) namesFor(ctx context.Context, set attributes.Set, only string, pr authz.Principal, last lastIDs) (map[string][]classify.Name, error) {
	vis, args := authz.Visible(pr, "d", authz.Live)
	out := map[string][]classify.Name{}
	for _, x := range set {
		if !x.On() || only != "" && x.Key != only || x.Kind != attributes.One && x.Kind != attributes.Several {
			continue
		}
		src := x.Source()
		q := `SELECT v.name, COUNT(d.id) + iif(v.id > ?, 1000000000, 0) FROM ` + src.Values + ` v JOIN ` + src.Links + ` j ON j.value_id = v.id
			JOIN documents d ON d.id = j.document_id WHERE ` + vis + ` GROUP BY v.id ORDER BY 2 DESC LIMIT ?`
		names, err := p.names(ctx, q, append(append([]any{last.of(x)}, args...), namesPerKind))
		if err != nil {
			return nil, err
		}
		out[x.Key] = names
	}
	return out, nil
}

// madeSince are the names pr may see of x whose ids are above after.
func (p *Pipeline) madeSince(ctx context.Context, pr authz.Principal, x attributes.Attribute, after int64) ([]classify.Name, error) {
	vis, args := authz.Visible(pr, "d", authz.Live)
	src := x.Source()
	return p.names(ctx, `SELECT v.name, COUNT(d.id) FROM `+src.Values+` v JOIN `+src.Links+` j ON j.value_id = v.id
		JOIN documents d ON d.id = j.document_id WHERE v.id > ? AND `+vis+` GROUP BY v.id`, append([]any{after}, args...))
}

// common are the words that many unrelated names share.
var common = map[string]bool{
	"the": true, "of": true, "and": true, "bank": true, "group": true, "services": true, "holdings": true,
	"ltd": true, "limited": true, "plc": true, "llp": true, "llc": true, "inc": true, "incorporated": true,
	"corp": true, "corporation": true, "co": true, "company": true, "gmbh": true, "ag": true, "sa": true,
	"srl": true, "sarl": true, "bv": true, "nv": true, "pty": true, "ab": true, "oy": true, "lda": true,
	"com": true, "uk": true, "net": true, "org": true, "www": true,
}

// words are the words of a name that tell it from others, without capitals,
// accents and apostrophes, and each two neighbours written as one, as "North
// Wind" is also "Northwind". A name of common words only keeps them.
func words(name string) []string {
	plain := strings.Map(func(r rune) rune {
		if r == '\'' || unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFD.String(db.Straight(name)))
	out := strings.FieldsFunc(plain, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	// Joined before any is dropped: "Co-op" is also "Coop".
	for i := range len(out) - 1 {
		if !common[out[i]] || !common[out[i+1]] {
			out = append(out, out[i]+out[i+1])
		}
	}
	// A single letter is what full stops leave of "S.A.".
	own := slices.DeleteFunc(slices.Clone(out), func(w string) bool { return common[w] || utf8.RuneCountInString(w) == 1 })
	if len(own) == 0 {
		return out
	}
	return own
}

// resemble reports whether two names have a word in common.
func resemble(a, b string) bool {
	of := words(b)
	return slices.ContainsFunc(words(a), func(w string) bool { return slices.Contains(of, w) })
}

// sees reports whether pr may see the value of x with this id.
func (p *Pipeline) sees(ctx context.Context, pr authz.Principal, x attributes.Attribute, id int64) (yes bool, err error) {
	vis, args := authz.Visible(pr, "d", authz.Live)
	src := x.Source()
	//nolint:gosec // the source and the conditions are fixed text and numbers
	err = p.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+src.Values+` v JOIN `+src.Links+` j ON j.value_id = v.id
		JOIN documents d ON d.id = j.document_id WHERE v.id = ? AND `+vis+`)`, append([]any{id}, args...)...).Scan(&yes)
	return yes, err
}

// answered are the names res gives for a list attribute that no person has set.
func answered(x attributes.Attribute, in classify.Input, res classify.Result) []string {
	if bit, ok := fieldOf[x.Key]; ok && res.Fields&bit == 0 {
		return nil
	}
	switch x.Key {
	case "sender":
		return []string{res.Sender}
	case "type":
		return []string{res.Type}
	case "tag":
		return res.Tags
	case "person":
		return res.People
	}
	if slices.Contains(in.ByHand, x.Key) {
		return nil
	}
	return res.Values[x.Key].Names
}

// newNames reports whether res would give pr a name they do not have, and
// whether it resembles one they may see made for the same attribute since last.
func (p *Pipeline) newNames(ctx context.Context, pr authz.Principal, in classify.Input, res classify.Result, last lastIDs) (makes, alike bool, err error) {
	for _, x := range in.Attributes {
		if !x.On() || x.Kind != attributes.One && x.Kind != attributes.Several {
			continue
		}
		// Read first: a name written while the answer's are looked up is then not
		// both unknown and made since.
		since, err := p.madeSince(ctx, pr, x, last.of(x))
		if err != nil {
			return false, false, err
		}
		var fresh []string
		for _, name := range answered(x, in, res) {
			if strings.TrimSpace(name) == "" {
				continue
			}
			id, err := attributes.Find(ctx, p.DB.R, x, name)
			known := err == nil
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return false, false, err
			}
			// One that only others can see is new to pr.
			if known {
				if known, err = p.sees(ctx, pr, x, id); err != nil {
					return false, false, err
				}
			}
			if !known {
				fresh = append(fresh, name)
			}
		}
		if len(fresh) == 0 {
			continue
		}
		makes = true
		for _, name := range fresh {
			if slices.ContainsFunc(since, func(n classify.Name) bool { return resemble(name, n.Name) }) {
				return true, true, nil
			}
		}
	}
	return makes, false, nil
}

// nameOnce makes res safe to write beside the papers read at the same time:
// where it makes a new name resembling one made since last, ask is called once
// more, with the names of now in in. Should that call fail, res stays as it
// was, to be written all the same. With held, this paper has the turn to make
// names, and the caller ends it once they are written. The turn is only taken
// with a slot in hand or for the write, never kept through a pause.
func (p *Pipeline) nameOnce(ctx context.Context, provider string, d document, last lastIDs, in *classify.Input, res *classify.Result, ask func() error) (held bool, err error) {
	pr, err := p.ownerPrincipal(ctx, d.owner)
	if err != nil {
		return false, err
	}
	first, failed := *res, false
	for {
		if err := p.naming.wait(ctx); err != nil {
			return false, err
		}
		makes, alike, err := p.newNames(ctx, pr, *in, *res, last)
		if err != nil || !makes {
			return false, err
		}
		if !alike || failed {
			if !p.naming.take() {
				continue
			}
			// One may have been made just before the turn was taken.
			if !failed {
				_, alike, err = p.newNames(ctx, pr, *in, *res, last)
			}
			if err == nil && (failed || !alike) {
				return true, nil
			}
			p.naming.end()
			if err != nil {
				return false, err
			}
		}
		err = p.request(ctx, provider, d.id, func() error {
			if !p.naming.take() {
				return errTurnTaken
			}
			keep := false
			defer func() {
				if !keep {
					p.naming.end()
				}
			}()
			names, err := p.namesFor(ctx, in.Attributes, "", pr, last)
			if err != nil {
				return err
			}
			in.Names = names
			err = ask()
			keep = err == nil
			return err
		})
		var e *ai.Error
		switch {
		case errors.Is(err, errTurnTaken):
		case (errors.As(err, &e) || errors.Is(err, classify.ErrBadAnswer)) && ctx.Err() == nil:
			slog.Warn("could not ask again about a new name", "document", d.id, "err", err)
			*res, failed = first, true
		default:
			return err == nil, err
		}
	}
}
