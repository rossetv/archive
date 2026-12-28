//go:build dev

package main

// The fake AI's vectors. They are made from the words of a text, so that a
// search by meaning finds some documents and not others, and the same ones
// every time.

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
)

// alike holds the words that mean much the same: each line shares one place of
// the vector. Any other word has a place of its own, found by its hash.
var alike = []string{
	"heating boiler radiator",
	"cover insurance policy",
	"dishwasher spülmaschine",
	"warranty guarantee garantie",
	"salary payslip pay wages",
	"doctor clinic",
	"water wastewater",
	"phone mobile",
}

const (
	alikeWeight = 1
	otherWeight = 0.05
	// Nearly every bill says "please pay": it must not make a bill about salary.
	payWeight = 0.02
)

var fillerWords = wordSet("a about an and any are as at be been by can dear did do does for from had has have he her his how i if in is it its " +
	"many may me much my no not of on or our per she so than that the their them there they this to up us was we were what when will with you your")

func wordSet(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(s) {
		set[w] = true
	}
	return set
}

var placeOf = func() map[string]int {
	places := map[string]int{}
	for i, line := range alike {
		for _, w := range strings.Fields(line) {
			places[db.Fold(w)] = i
		}
	}
	return places
}()

// vector is the unit vector of a text's words, and all zeros for one with none
// that count. A word counts once however often it stands, so that a long
// document is not about whatever it repeats. Words with a digit count nothing.
func vector(text string) []float32 {
	v := make([]float32, limits.EmbedDims)
	words := strings.FieldsFunc(db.Fold(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		if len(w) < 2 || fillerWords[w] || strings.ContainsFunc(w, unicode.IsDigit) {
			continue
		}
		at, shared := placeOf[w]
		weight := float32(otherWeight)
		switch {
		case w == "pay":
			weight = payWeight
		case shared:
			weight = alikeWeight
		default:
			h := fnv.New32a()
			_, _ = h.Write([]byte(w))
			at = len(alike) + int(h.Sum32()%uint32(limits.EmbedDims-len(alike)))
		}
		v[at] = max(v[at], weight)
	}
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum > 0 {
		for i := range v {
			v[i] = float32(float64(v[i]) / math.Sqrt(sum))
		}
	}
	return v
}

// waitForVectors returns when every document with text has its vector, so that
// a search by meaning finds all of them from the first moment, and forgets what
// was sent to make them.
func (c *control) waitForVectors(ctx context.Context) {
	// Those seeded without the pipeline are queued here, if a.Run has not yet.
	must(c.a.Pipeline.Resume(ctx))
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		s, err := c.a.Pipeline.ReindexStatus(ctx)
		must(err)
		if !s.Running {
			break
		}
	}
	embeds.clear()
}
