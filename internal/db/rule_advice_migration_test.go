package db

import (
	"testing"
)

func TestRuleAdviceHoldsOneRowPerListAndWords(t *testing.T) {
	d := open(t)
	const add = `INSERT INTO rule_advice (list, words, verdict, at) VALUES (?, x'01', ?, 0)`
	for _, list := range []string{"filing", "collection"} {
		if _, err := d.W.Exec(add, list, "works"); err != nil {
			t.Fatalf("%s: %v", list, err)
		}
	}
	for name, row := range map[string][2]string{
		"the same words twice": {"filing", "broken"},
		"an unknown list":      {"other", "works"},
		"an unknown verdict":   {"collection", "fine"},
	} {
		if _, err := d.W.Exec(add, row[0], row[1]); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
