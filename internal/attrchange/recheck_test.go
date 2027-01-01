package attrchange_test

import (
	"testing"

	"github.com/rossetv/archive/internal/attrchange"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/rulecheck"
)

func TestAChangeOfWhatIsOnMakesTheRulesThatDidNotWorkDue(t *testing.T) {
	w := newWorld(t)
	judged := func() {
		w.exec(`DELETE FROM rule_advice`)
		for _, r := range []struct {
			list    rulecheck.List
			words   string
			verdict rulecheck.Verdict
		}{
			{rulecheck.Filing, "broken", rulecheck.Broken},
			{rulecheck.Filing, "works", rulecheck.Works},
			{rulecheck.Collection, "other", rulecheck.Broken},
		} {
			w.exec(`INSERT INTO rule_advice (list, words, verdict, abilities, tried, at) VALUES (?, ?, ?, ?, ?, 1)`,
				r.list, []byte(r.words), r.verdict, rulecheck.Abilities, rulecheck.Abilities)
		}
	}
	due := func(want string) {
		t.Helper()
		w.want(`SELECT CAST(words AS TEXT) FROM rule_advice WHERE tried = 0 ORDER BY 1`, want)
	}

	judged()
	a, err := w.s.Add(ctx, admin, attrchange.New{Name: "Meter", Kind: attributes.Text, Rule: "The meter's number."})
	if err != nil {
		t.Fatal(err)
	}
	due("broken")

	judged()
	off := false
	if _, err := w.s.Edit(ctx, admin, a.Key, attrchange.Patch{On: &off}); err != nil {
		t.Fatal(err)
	}
	due("broken")

	judged()
	how := attributes.Leave
	if _, err := w.s.Edit(ctx, admin, a.Key, attrchange.Patch{Unsure: &how}); err != nil {
		t.Fatal(err)
	}
	due("")
}
