package pipeline

// Papers read at the same time are each given the names there were when it
// began, so that several of them can make the same new name, each in its own
// spelling. One that would make a name beside those made since is asked about
// once more, with the names of now.

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
)

// naming is the turn of the one paper that may make new names: it lasts until
// they are written, so that the next paper is given them.
var naming turn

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

// sees reports whether pr may see a value of x that meets the condition on v.id.
func (p *Pipeline) sees(ctx context.Context, pr authz.Principal, x attributes.Attribute, condition string, id int64) (yes bool, err error) {
	vis, args := authz.Visible(pr, "d", authz.Live)
	src := x.Source()
	//nolint:gosec // the source and the conditions are fixed text and numbers
	err = p.DB.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+src.Values+` v JOIN `+src.Links+` j ON j.value_id = v.id
		JOIN documents d ON d.id = j.document_id WHERE v.id `+condition+` ? AND `+vis+`)`, append([]any{id}, args...)...).Scan(&yes)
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
// whether another they may see was made for the same attribute since last.
func (p *Pipeline) newNames(ctx context.Context, pr authz.Principal, in classify.Input, res classify.Result, last lastIDs) (makes, others bool, err error) {
	for _, x := range in.Attributes {
		if !x.On() || x.Kind != attributes.One && x.Kind != attributes.Several {
			continue
		}
		isNew := false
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
				if known, err = p.sees(ctx, pr, x, "=", id); err != nil {
					return false, false, err
				}
			}
			isNew = isNew || !known
		}
		if !isNew {
			continue
		}
		makes = true
		if others, err = p.sees(ctx, pr, x, ">", last.of(x)); err != nil || others {
			return makes, others, err
		}
	}
	return makes, false, nil
}

// nameOnce makes res safe to write beside the papers read at the same time:
// where it makes a new name and others were made since last, ask is called once
// more, with the names of now in in. With held, this paper has the turn to make
// names, and the caller ends it once they are written. The turn is only taken
// with a slot in hand or for the write, never kept through a pause.
func (p *Pipeline) nameOnce(ctx context.Context, provider string, d document, last lastIDs, in *classify.Input, res *classify.Result, ask func() error) (held bool, err error) {
	pr, err := p.ownerPrincipal(ctx, d.owner)
	if err != nil {
		return false, err
	}
	for {
		if err := naming.wait(ctx); err != nil {
			return false, err
		}
		makes, others, err := p.newNames(ctx, pr, *in, *res, last)
		if err != nil || !makes {
			return false, err
		}
		if !others {
			if !naming.take() {
				continue
			}
			// One may have been made just before the turn was taken.
			if _, others, err = p.newNames(ctx, pr, *in, *res, last); err == nil && !others {
				return true, nil
			}
			naming.end()
			if err != nil {
				return false, err
			}
		}
		err = p.request(ctx, provider, d.id, func() error {
			if !naming.take() {
				return errTurnTaken
			}
			keep := false
			defer func() {
				if !keep {
					naming.end()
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
		if !errors.Is(err, errTurnTaken) {
			return err == nil, err
		}
	}
}
