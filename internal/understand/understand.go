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
	// Says reports whether a page has word itself, not only a longer word that
	// starts with it.
	Says(ctx context.Context, word string) (bool, error)
	// Types are the types of the documents Find would return, the commonest first.
	Types(ctx context.Context, words string, filters []Name) ([]Name, error)
	// ByHand are the values of the filters set by hand under key, none where
	// there are none.
	ByHand(key string) []string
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
	// Missing are the words typed that no document has, where none has them all.
	Missing []string `json:"missing"`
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
	// The filler words in kept because a person or a type is called so.
	maybe map[int]bool
	named map[int][]Name  // the name read in each word, and those that match as well
	says  map[string]bool // what Says has answered
	year  []Name          // the year filter, if one was typed
	said  [2]int          // the first and last word of the year
	found []Choice
}

// Read reads typed. meaning says whether search by meaning is set up.
func Read(ctx context.Context, a Archive, typed string, now time.Time, meaning bool) (Reading, error) {
	r := &reader{ctx: ctx, a: a, typed: strings.TrimSpace(typed), maybe: map[int]bool{}, named: map[int][]Name{}, says: map[string]bool{}}
	r.all = pieces(r.typed)
	for _, w := range r.all {
		r.as = append(r.as, r.typed[w.start:w.end])
	}
	value, from, to := year(r.typed, r.all, now)
	if value != "" && !r.leaves(Name{Key: "year", Value: value}) {
		value, from, to = "", -1, -1
	}
	names, err := a.Names(ctx)
	if err != nil {
		return Reading{Choices: []Choice{}, Mended: []Mend{}, Missing: []string{}, Whole: true}, err
	}
	n := newNamer(slices.DeleteFunc(names, func(f Name) bool { return !r.leaves(f) }))
	plain := r.fresh()
	out, err := r.read(n, value, from, to, meaning)
	// A figure that finds nothing as a year may not be one.
	if err != nil || value == "" || from != to || finds(out) {
		return out, err
	}
	again, err := plain.read(n, "", -1, -1, meaning)
	if err != nil || finds(again) {
		return again, err
	}
	return out, nil
}

// fresh is a copy of r that has read nothing yet.
func (r *reader) fresh() *reader {
	return &reader{ctx: r.ctx, a: r.a, typed: r.typed, all: r.all, as: slices.Clone(r.as), maybe: map[int]bool{}, named: map[int][]Name{}, says: map[string]bool{}}
}

// finds reports whether a choice of out has a document.
func finds(out Reading) bool {
	return slices.ContainsFunc(out.Choices, func(c Choice) bool { return c.Total > 0 })
}

// read reads with value as the year, said by the words from to to.
func (r *reader) read(n namer, value string, from, to int, meaning bool) (Reading, error) {
	a, typed := r.a, r.typed
	out := Reading{Choices: []Choice{}, Mended: []Mend{}, Missing: []string{}, Whole: true}
	if value != "" {
		r.year = []Name{{Key: "year", Value: value, Name: value}}
		r.said = [2]int{from, to}
	}
	sentence := value != ""
	for i, w := range r.all {
		switch {
		case i >= from && i <= to:
		case !filler[w.text]:
			r.kept = append(r.kept, i)
		case len(n.called(w.text)) > 0:
			r.maybe[i] = true
			r.kept = append(r.kept, i)
		default:
			sentence = true
		}
	}
	mended, err := r.mend(n)
	if err != nil {
		return out, err
	}
	out.Mended = append(out.Mended, mended...)

	// Each word is a name where it can be one, and else is looked for on the pages.
	// Of several names it is the one that matches most of the words typed.
	could := map[int][]Name{}
	score := map[Name]int{}
	for _, i := range r.kept {
		if could[i], err = r.names(n, i); err != nil {
			return out, err
		}
		for _, h := range could[i] {
			score[h]++
		}
	}
	var filters []Name
	chosen := map[int]Name{}
	take := func(i int) {
		hits := slices.Clone(could[i])
		slices.SortStableFunc(hits, func(a, b Name) int { return score[b] - score[a] })
		at := slices.IndexFunc(hits, func(h Name) bool { return slices.Contains(filters, h) })
		if at < 0 {
			at = slices.IndexFunc(hits, func(h Name) bool { return !hasKey(filters, h.Key) })
			if at < 0 {
				return
			}
			filters = append(filters, hits[at])
		}
		chosen[i] = hits[at]
		for _, h := range could[i] {
			if score[h] == score[hits[at]] {
				r.named[i] = append(r.named[i], h)
			}
		}
	}
	// Words that are surely names come first, so that a filler word takes no
	// name's place.
	for _, i := range r.kept {
		if !r.maybe[i] {
			take(i)
		}
	}
	sure := len(filters)
	for _, i := range r.kept {
		if r.maybe[i] {
			take(i)
		}
	}
	// A connective inside a name that was typed whole goes with the name.
	for i, w := range r.all {
		if !connective[w.text] {
			continue
		}
		for _, f := range filters {
			if n.whole(f, w.text, r.all) {
				r.named[i] = append(r.named[i], f)
			}
		}
	}
	// A filler word that became no filter is filler after all.
	var rest []int
	r.kept = slices.DeleteFunc(r.kept, func(i int) bool {
		if _, ok := chosen[i]; ok {
			return false
		}
		if r.maybe[i] {
			sentence = true
			return true
		}
		rest = append(rest, i)
		return false
	})
	person := slices.ContainsFunc(filters, func(f Name) bool { return f.Key == "person" })
	// Filler words alone are all there is to look for.
	if len(r.kept) == 0 && r.year == nil {
		for i := range r.all {
			r.kept = append(r.kept, i)
		}
		rest = r.kept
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
	// A filter already set is read rather than looked for.
	set := slices.ContainsFunc(filters, func(f Name) bool { return len(a.ByHand(f.Key)) > 0 })
	if len(filters) > 0 && (sentence || len(filters) > 1 || person || set) {
		order = []func() (bool, error){asRead, asWords}
	}
	// What a filler word named may not have been meant as a name.
	if len(filters) > sure {
		order = append(order, func() (bool, error) {
			without := slices.Concat(filters[:sure], r.year)
			switch {
			case len(without) > 0:
				return r.add(Filters, rest, without)
			case len(rest) > 0:
				return r.add(Words, rest, nil)
			}
			return false, nil
		})
	}
	if wider, err := r.wider(n, filters, chosen, rest); err != nil {
		return out, err
	} else if wider != nil {
		order = append([]func() (bool, error){wider, asRead, asWords}, order[2:]...)
	}
	// A single word has each of its names offered by others.
	if len(r.kept) > 1 {
		order = append(order, func() (bool, error) { return r.equals(could, score, chosen, filters) })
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
		out.Missing, err = r.apart(n, filters, rest, sentence)
	}
	if err != nil {
		return out, err
	}

	if !out.Whole && meaning {
		// In a sentence, a person named by a filler word alone is not held to.
		meant := filters
		if sentence {
			meant = filters[:sure]
		}
		within := slices.DeleteFunc(slices.Clone(meant), func(f Name) bool { return f.Key != "person" })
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

// wider is the reading that looks on the pages for the words that named a sender
// by part of its name, which may be meant of any sender: nil unless it finds more
// than the sender has, and always in a question.
func (r *reader) wider(n namer, filters []Name, chosen map[int]Name, rest []int) (func() (bool, error), error) {
	s := slices.IndexFunc(filters, func(f Name) bool { return f.Key == "sender" })
	if s < 0 || len(r.kept) < 2 || len(r.a.ByHand("sender")) > 0 || n.complete(filters[s], r.all) || r.asks() {
		return nil, nil
	}
	var at []int
	for _, i := range r.kept {
		if f, ok := chosen[i]; !ok || f == filters[s] {
			at = append(at, i)
		}
	}
	without := slices.Concat(filters[:s], filters[s+1:], r.year)
	_, narrow, err := r.a.Find(r.ctx, r.join(rest), slices.Concat(filters, r.year))
	if err != nil {
		return nil, err
	}
	_, wide, err := r.a.Find(r.ctx, r.join(at), without)
	if err != nil || narrow == 0 || wide <= narrow {
		return nil, err
	}
	kind := Filters
	if len(without) == 0 {
		kind = Words
	}
	return func() (bool, error) { return r.add(kind, at, without) }, nil
}

// asks reports whether a filler word was typed that is neither part of a name
// nor of how the year was said.
func (r *reader) asks() bool {
	for i, w := range r.all {
		if filler[w.text] && len(r.named[i]) == 0 && (r.year == nil || i < r.said[0] || i > r.said[1]) {
			return true
		}
	}
	return false
}

// leaves reports whether n can be read beside the filters set by hand, which
// always stay: it cannot where one of its kind has another value, or several.
func (r *reader) leaves(n Name) bool {
	set := r.a.ByHand(n.Key)
	return len(set) == 0 || len(set) == 1 && set[0] == n.Value
}

// names are what the word at i could name. A filler word names only a person
// or a type that has that very word.
func (r *reader) names(n namer, i int) ([]Name, error) {
	if r.maybe[i] {
		return n.called(r.all[i].text), nil
	}
	names, err := r.matching(n, i)
	return slices.DeleteFunc(names, func(h Name) bool { return h.Key == "collection" }), err
}

// matching are the names the word at i could be. The beginning of a sender's
// name names it only in the last word, which may still be being typed, and only
// where no page has it as a word: else it is a word to look for.
func (r *reader) matching(n namer, i int) ([]Name, error) {
	w := fold(r.as[i])
	whole := n.named(w, false)
	if i != len(r.all)-1 {
		return whole, nil
	}
	begun := n.named(w, true)
	if len(begun) == len(whole) {
		return whole, nil
	}
	said, ok := r.says[w]
	if !ok {
		var err error
		if said, err = r.a.Says(r.ctx, w); err != nil {
			return whole, err
		}
		r.says[w] = said
	}
	if said {
		return whole, nil
	}
	return begun, nil
}

func hasKey(filters []Name, key string) bool {
	return slices.ContainsFunc(filters, func(f Name) bool { return f.Key == key })
}

// equals offers, for each filter, the names that match as many words as it does.
func (r *reader) equals(could map[int][]Name, score map[Name]int, chosen map[int]Name, filters []Name) (bool, error) {
	found := false
	for at, f := range filters {
		for _, i := range r.kept {
			if chosen[i] != f {
				continue
			}
			for _, t := range r.named[i] {
				if slices.Contains(filters, t) || t.Key != f.Key && hasKey(filters, t.Key) {
					continue
				}
				others := slices.Clone(filters)
				others[at] = t
				var left []int
				for _, j := range r.kept {
					name, ok := chosen[j]
					if !slices.Contains(could[j], t) && (!ok || name == f) && !r.maybe[j] {
						left = append(left, j)
					}
				}
				if r.full() {
					return found, nil
				}
				ok, err := r.add(Filters, left, append(others, r.year...))
				if err != nil {
					return false, err
				}
				found = found || ok
			}
		}
	}
	return found, nil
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
	looked := slices.DeleteFunc(slices.Clone(r.kept), func(i int) bool { return r.maybe[i] })
	for _, i := range looked[:min(len(looked), maxWords)] {
		w := r.all[i].text
		if len(w) < 4 || strings.ContainsFunc(w, func(c rune) bool { return !latin(c) }) || len(n.named(w, true)) > 0 {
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
	_, total, err := r.a.Find(r.ctx, r.join(looked), nil)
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

// full reports whether no further choice could be shown.
func (r *reader) full() bool { return len(r.found) >= maxChoices }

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
		i := r.kept[0]
		// Alone and called nothing, a filler word is no sender's name either.
		var names []Name
		if filler[r.all[i].text] {
			names = n.called(r.all[i].text)
		} else {
			var err error
			if names, err = r.matching(n, i); err != nil {
				return err
			}
		}
		for _, name := range names {
			if r.full() {
				break
			}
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
	types = slices.DeleteFunc(types, func(t Name) bool { return !r.leaves(t) })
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
// filters alone, then each word on its own, the rarest first; of a single word,
// the collections called so. It gives the words of rest that no document has.
func (r *reader) apart(n namer, filters []Name, rest []int, sentence bool) ([]string, error) {
	missing := []string{}
	if len(filters) > 0 {
		if _, err := r.add(Filters, nil, slices.Concat(filters, r.year)); err != nil {
			return missing, err
		}
	}
	if len(r.kept) == 1 {
		// The other names a word could be are among the filters already.
		names, err := r.matching(n, r.kept[0])
		if err != nil {
			return missing, err
		}
		for _, name := range names {
			if name.Key != "collection" || r.full() {
				continue
			}
			if _, err := r.add(Filters, nil, append([]Name{name}, r.year...)); err != nil {
				return missing, err
			}
		}
	}
	total := map[int]int{}
	var each []int
	for _, i := range r.kept[:min(len(r.kept), maxWords)] {
		if sentence && r.maybe[i] {
			continue
		}
		_, t, err := r.a.Find(r.ctx, r.as[i], r.year)
		if err != nil {
			return missing, err
		}
		if t == 0 && r.year != nil {
			// A word that other years have is not missing.
			if _, t, err = r.a.Find(r.ctx, r.as[i], nil); err != nil {
				return missing, err
			}
			if t > 0 {
				continue
			}
		}
		if t == 0 {
			if slices.Contains(rest, i) {
				missing = append(missing, strings.TrimSuffix(strings.TrimSuffix(r.as[i], "'s"), "’s"))
			}
			continue
		}
		if len([]rune(r.all[i].text)) < 3 {
			continue
		}
		total[i] = t
		each = append(each, i)
	}
	slices.SortStableFunc(each, func(a, b int) int { return total[a] - total[b] })
	for _, i := range each {
		if r.full() {
			break
		}
		if _, err := r.add(Words, []int{i}, r.year); err != nil {
			return missing, err
		}
	}
	return missing, nil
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
	for i, names := range r.named {
		if slices.ContainsFunc(names, func(n Name) bool { return slices.Contains(c.Filters, n) }) {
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
