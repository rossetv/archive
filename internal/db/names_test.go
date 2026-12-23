package db

import "testing"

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
