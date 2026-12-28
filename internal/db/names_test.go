package db

import (
	"math/rand/v2"
	"testing"
)

func TestANameIsFoundWithOrWithoutTheJoinerThatEndsAWord(t *testing.T) {
	const without, with = "\u0d30\u0d3e\u0d2e\u0d28\u0d4d \u0d15", "\u0d30\u0d3e\u0d2e\u0d28\u0d4d\u200d \u0d15"
	if !alike(without, with) || !alike(with+"\u0d4d\u200c", without+"\u0d4d") {
		t.Errorf("%q and %q are taken for different names", without, with)
	}
	// Inside a word the joiner is a different spelling.
	if alike("\u0915\u094d\u200d\u0937", "\u0915\u094d\u0937") {
		t.Error("a joiner inside a word was ignored")
	}
}

func TestTheCollationOfSameNamesAgreesWithSameName(t *testing.T) {
	// Letters with more than two cases, and accents written both ways.
	letters := []rune("aAéÉe\u0301E\u0301kK\u212aßẞsſςσΣåÅ\u212biIıİ'’ -")
	r := rand.New(rand.NewPCG(1, 2))
	word := func() string {
		w := make([]rune, 1+r.IntN(3))
		for i := range w {
			w[i] = letters[r.IntN(len(letters))]
		}
		return string(w)
	}
	same := 0
	for range 200_000 {
		a, b := word(), word()
		is := SameName(a, b)
		if is != (sameKey(a) == sameKey(b)) {
			t.Fatalf("%q and %q: SameName says %v", a, b, is)
		}
		if is {
			same++
		}
	}
	if same < 1000 {
		t.Fatalf("only %d pairs were the same", same)
	}
}
