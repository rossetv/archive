// Package understand reads what somebody typed in the search box as filters,
// as words to look for on the pages, or as something to ask by meaning.
//
// It holds the rules alone. What the archive has comes through Archive, which
// decides what the person may see.
package understand

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"
)

// The kinds of a choice.
const (
	Words   = "words"
	Filters = "filters"
	Meaning = "meaning"
)

const (
	maxChoices = 3
	// No more words than this are looked up one by one, however long the text.
	maxWords = 12
	// Fewer letters than this say too little to ask by meaning.
	minLetters = 3
)

// Name is a filter: its key (sender, type, person, collection or year), the
// value the list takes and what it is called.
type Name struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Name  string `json:"name"`
}

// Archive is what Read needs to know, of the documents the person may see only.
type Archive interface {
	// Names are the senders, types, people and collections.
	Names(ctx context.Context) ([]Name, error)
	// Find returns the documents that have every one of words and pass filters,
	// and whatever filters were set by hand.
	Find(ctx context.Context, words string, filters []Name) (ids []int64, total int, err error)
	// Nearest is a word on a page close to word; false if there is none, or
	// word is on a page itself.
	Nearest(ctx context.Context, word string) (string, bool, error)
	// Types are the types of the documents Find would return, the commonest first.
	Types(ctx context.Context, words string, filters []Name) ([]Name, error)
}

// Choice is one way of reading what was typed.
type Choice struct {
	Kind    string  `json:"kind"`
	Words   string  `json:"words"`
	Filters []Name  `json:"filters"`
	Total   int     `json:"total,omitempty"` // a choice by meaning has none
	IDs     []int64 `json:"-"`
}

// Mend is a word that is on no page and the one looked for instead.
type Mend struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Reading is what was understood.
type Reading struct {
	Choices []Choice `json:"readings"` // three at most, the likeliest first
	Mended  []Mend   `json:"mended"`
	Whole   bool     `json:"whole"` // false where no document has all the words
	// Ask is the text to ask by meaning: as typed, without the parts the first
	// choice made filters. Empty where there is nothing to ask.
	Ask string `json:"ask"`
}

type reader struct {
	ctx   context.Context
	a     Archive
	typed string
	all   []word
	kept  []int    // the words that are neither filler nor the year
	as    []string // each word as it is looked for
	named map[int]Name
	year  []Name // the year filter, if one was typed
	said  [2]int // the first and last word of the year
	found []Choice
}

// Read reads typed. meaning says whether search by meaning is set up.
func Read(ctx context.Context, a Archive, typed string, now time.Time, meaning bool) (Reading, error) {
	typed = strings.TrimSpace(typed)
	r := &reader{ctx: ctx, a: a, typed: typed, all: split(typed), named: map[int]Name{}}
	out := Reading{Choices: []Choice{}, Mended: []Mend{}, Whole: true}
	for _, w := range r.all {
		r.as = append(r.as, typed[w.start:w.end])
	}
	value, from, to := year(typed, r.all, now)
	if value != "" {
		r.year = []Name{{Key: "year", Value: value, Name: value}}
		r.said = [2]int{from, to}
	}
	sentence := value != ""
	for i, w := range r.all {
		switch {
		case i >= from && i <= to:
		case filler[w.text]:
			sentence = true
		default:
			r.kept = append(r.kept, i)
		}
	}
	names, err := a.Names(ctx)
	if err != nil {
		return out, err
	}
	n := newNamer(names)
	mended, err := r.mend(n)
	if err != nil {
		return out, err
	}
	out.Mended = append(out.Mended, mended...)

	// Each word is a name where it can be one, and else is looked for on the pages.
	var filters []Name
	var rest []int
	person := false
	for _, i := range r.kept {
		hits := slices.DeleteFunc(n.named(fold(r.as[i])), func(h Name) bool { return h.Key == "collection" })
		at := slices.IndexFunc(hits, func(h Name) bool { return slices.Contains(filters, h) })
		if at < 0 {
			at = slices.IndexFunc(hits, func(h Name) bool {
				return !slices.ContainsFunc(filters, func(f Name) bool { return f.Key == h.Key })
			})
			if at >= 0 {
				filters = append(filters, hits[at])
				person = person || hits[at].Key == "person"
			}
		}
		if at >= 0 {
			r.named[i] = hits[at]
		} else {
			rest = append(rest, i)
		}
	}

	asWords := func() (bool, error) {
		if len(r.kept) == 0 {
			return false, nil
		}
		return r.add(Words, r.kept, r.year)
	}
	asRead := func() (bool, error) {
		if len(filters) == 0 {
			return false, nil
		}
		return r.add(Filters, rest, slices.Concat(filters, r.year))
	}
	order := []func() (bool, error){asWords, asRead}
	if len(filters) > 0 && (sentence || len(filters) > 1 || person) {
		order = []func() (bool, error){asRead, asWords}
	}
	if len(r.kept) == 0 && r.year != nil {
		order = append(order, func() (bool, error) { return r.add(Filters, nil, r.year) })
	}
	found := false
	for _, try := range order {
		ok, err := try()
		if err != nil {
			return out, err
		}
		found = found || ok
	}

	switch {
	case found:
		err = r.others(n, filters, rest)
	case len(r.kept) > 0:
		out.Whole = false
		err = r.apart(filters)
	}
	if err != nil {
		return out, err
	}

	if !out.Whole && meaning {
		within := slices.DeleteFunc(slices.Clone(filters), func(f Name) bool { return f.Key != "person" })
		c := Choice{Kind: Meaning, Words: typed, Filters: append(within, r.year...)}
		if r.ask(c) != "" {
			r.found = append([]Choice{c}, r.found...)
		}
	}
	out.Choices = append(out.Choices, r.found[:min(len(r.found), maxChoices)]...)
	if meaning && len(out.Choices) > 0 {
		out.Ask = r.ask(out.Choices[0])
	}
	return out, nil
}

// mend puts right the words that are on no page, but only where a document then
// has all the words, and never in a text that may not be English.
func (r *reader) mend(n namer) ([]Mend, error) {
	if strings.ContainsFunc(r.typed, func(c rune) bool {
		return unicode.IsMark(c) || unicode.IsLetter(c) && !latin(unicode.ToLower(c))
	}) {
		return nil, nil
	}
	swaps := map[int]string{}
	for _, i := range r.kept[:min(len(r.kept), maxWords)] {
		w := r.all[i].text
		if len(w) < 4 || strings.ContainsFunc(w, func(c rune) bool { return !latin(c) }) || len(n.named(w)) > 0 {
			continue
		}
		near, ok, err := r.a.Nearest(r.ctx, w)
		if err != nil {
			return nil, err
		}
		if ok {
			swaps[i] = near
		}
	}
	if len(swaps) == 0 {
		return nil, nil
	}
	as := slices.Clone(r.as)
	for i, to := range swaps {
		r.as[i] = to
	}
	_, total, err := r.a.Find(r.ctx, r.join(r.kept), nil)
	if err != nil || total == 0 {
		r.as = as
		return nil, err
	}
	var out []Mend
	for _, i := range r.kept {
		if to, ok := swaps[i]; ok && r.all[i].text != to+"s" && to != r.all[i].text+"s" {
			out = append(out, Mend{as[i], to})
		}
	}
	return out, nil
}

func latin(c rune) bool { return c >= 'a' && c <= 'z' }

// join writes the words at those places, keeping what stood between neighbours.
func (r *reader) join(at []int) string {
	if len(at) == 0 {
		return ""
	}
	var b strings.Builder
	whole := len(at) == len(r.all)
	if whole {
		b.WriteString(r.typed[:r.all[0].start])
	}
	for n, i := range at {
		if n > 0 {
			if i == at[n-1]+1 {
				b.WriteString(r.typed[r.all[i-1].end:r.all[i].start])
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteString(r.as[i])
	}
	if whole {
		b.WriteString(r.typed[r.all[len(r.all)-1].end:])
	}
	return b.String()
}

// add offers a choice unless it finds nothing, or what a choice before it
// finds. It reports whether it finds anything.
func (r *reader) add(kind string, at []int, filters []Name) (bool, error) {
	words := r.join(at)
	filters = append([]Name{}, filters...)
	ids, total, err := r.a.Find(r.ctx, words, filters)
	if err != nil || total == 0 {
		return false, err
	}
	sorted := slices.Sorted(slices.Values(ids))
	if !slices.ContainsFunc(r.found, func(c Choice) bool {
		return c.Total == total && slices.Equal(slices.Sorted(slices.Values(c.IDs)), sorted)
	}) {
		r.found = append(r.found, Choice{Kind: kind, Words: words, Filters: filters, Total: total, IDs: ids})
	}
	return true, nil
}

// others are what else could be meant, where something has all the words.
func (r *reader) others(n namer, filters []Name, rest []int) error {
	if r.year != nil && len(filters) > 0 {
		if _, err := r.add(Filters, rest, filters); err != nil {
			return err
		}
	}
	if len(r.kept) == 1 {
		for _, name := range n.named(fold(r.as[r.kept[0]])) {
			if _, err := r.add(Filters, nil, append([]Name{name}, r.year...)); err != nil {
				return err
			}
		}
	}
	if len(r.found) > 1 || len(r.kept) == 0 {
		return nil
	}
	first := r.found[0]
	types, err := r.a.Types(r.ctx, first.Words, first.Filters)
	if err != nil || len(types) < 2 {
		return err
	}
	at := r.kept
	if first.Kind == Filters {
		at = rest
	}
	others := slices.DeleteFunc(slices.Clone(first.Filters), func(f Name) bool { return f.Key == "type" })
	for _, t := range types[:2] {
		if _, err := r.add(Filters, at, append([]Name{t}, others...)); err != nil {
			return err
		}
	}
	return nil
}

// apart are what can be offered where no document has all the words: the
// filters alone, then each word on its own, the rarest first.
func (r *reader) apart(filters []Name) error {
	if len(filters) > 0 {
		if _, err := r.add(Filters, nil, slices.Concat(filters, r.year)); err != nil {
			return err
		}
	}
	if len(r.kept) < 2 {
		return nil
	}
	total := map[int]int{}
	var each []int
	for _, i := range r.kept[:min(len(r.kept), maxWords)] {
		if len([]rune(r.all[i].text)) < 3 {
			continue
		}
		_, t, err := r.a.Find(r.ctx, r.as[i], r.year)
		if err != nil {
			return err
		}
		total[i] = t
		each = append(each, i)
	}
	slices.SortStableFunc(each, func(a, b int) int { return total[a] - total[b] })
	for _, i := range each {
		if len(r.found) >= maxChoices {
			break
		}
		if _, err := r.add(Words, []int{i}, r.year); err != nil {
			return err
		}
	}
	return nil
}

// ask is what was typed without the parts c made filters, cut out by their
// places so that the rest stays letter for letter.
func (r *reader) ask(c Choice) string {
	if c.Words == "" {
		return ""
	}
	gone := make([]bool, len(r.typed))
	cut := func(from, to int) {
		from = len(strings.TrimRightFunc(r.typed[:from], unicode.IsSpace))
		for i := from; i < to; i++ {
			gone[i] = true
		}
	}
	if slices.ContainsFunc(c.Filters, func(f Name) bool { return f.Key == "year" }) {
		cut(r.all[r.said[0]].start, r.all[r.said[1]].end)
	}
	for i, name := range r.named {
		if slices.Contains(c.Filters, name) {
			cut(r.all[i].start, r.all[i].end)
		}
	}
	var b strings.Builder
	letters := 0
	for i, ch := range r.typed {
		if !gone[i] {
			b.WriteRune(ch)
			if unicode.IsLetter(ch) {
				letters++
			}
		}
	}
	if letters < minLetters {
		return ""
	}
	return strings.TrimSpace(b.String())
}
