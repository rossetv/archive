package collections

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/rossetv/archive/internal/db"
)

func TestResolveFirstMatchByPositionWins(t *testing.T) {
	s := Set{Default: 1, Rules: []Rule{
		{ID: 1, Kind: AI, Value: "passports", CollectionID: 10},
		{ID: 2, Kind: ReceivedAt, Value: "Bills@Example.com", CollectionID: 20},
		{ID: 3, Kind: BroughtBy, Value: "7", CollectionID: 30},
	}}
	d := Doc{ReceivedAt: "bills@example.com", BroughtBy: 7}
	if got := s.Resolve(d, []int64{1}); got != 10 {
		t.Fatalf("ai rule first: got %d", got)
	}
	if got := s.Resolve(d, nil); got != 20 {
		t.Fatalf("received_at before brought_by: got %d", got)
	}
	if got := s.Resolve(Doc{BroughtBy: 7}, nil); got != 30 {
		t.Fatalf("brought_by: got %d", got)
	}
	if got := s.Resolve(Doc{BroughtBy: 8}, []int64{99}); got != 1 {
		t.Fatalf("default: got %d", got)
	}
}

func TestCandidatesStopAtFirstFixedMatch(t *testing.T) {
	s := Set{Rules: []Rule{
		{ID: 1, Kind: AI, Value: "a", CollectionID: 10},
		{ID: 2, Kind: BroughtBy, Value: "7", CollectionID: 20},
		{ID: 3, Kind: AI, Value: "b", CollectionID: 30},
	}}
	if c := s.Candidates(Doc{BroughtBy: 7}); len(c) != 1 || c[0].RuleID != 1 {
		t.Fatalf("got %+v", c)
	}
	if c := s.Candidates(Doc{}); len(c) != 2 {
		t.Fatalf("got %+v", c)
	}
}

func TestLoadOrdersRulesAndFindsDefault(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := Load(ctx, d); err != ErrNoDefault {
		t.Fatalf("want ErrNoDefault, got %v", err)
	}
	for _, q := range []string{
		`INSERT INTO collections (id, name, is_default) VALUES (1, 'Home', 1), (2, 'Alex', 0)`,
		`INSERT INTO collection_rules (id, position, kind, value, collection_id) VALUES (1, 2, 'ai', 'x', 2), (2, 1, 'received_at', 'a@example.com', 2)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Load(ctx, d)
	if err != nil || s.Default != 1 || len(s.Rules) != 2 || s.Rules[0].ID != 2 {
		t.Fatalf("got %+v %v", s, err)
	}
}

func TestSenderRuleMatchesOnlyThatAddressOrDomain(t *testing.T) {
	s := Set{Default: 1, Rules: []Rule{
		{ID: 1, Kind: Sender, Value: "Billing@Example.com", CollectionID: 10},
		{ID: 2, Kind: Sender, Value: "*@example.org", CollectionID: 20},
	}}
	for from, want := range map[string]int64{
		"billing@example.com":          10,
		"BILLING@EXAMPLE.COM":          10,
		"other@example.com":            1,
		"xbilling@example.com":         1,
		"billing@example.com.evil.net": 1,
		"sam@Example.ORG":              20,
		"sam@mail.example.org":         1,
		"sam@notexample.org":           1,
		"sam@example.org.evil.net":     1,
		"example.org":                  1,
		"@example.org":                 1,
		"":                             1,
	} {
		if got := s.Resolve(Doc{From: from}, nil); got != want {
			t.Errorf("from %q: collection %d, want %d", from, got, want)
		}
	}
}

func TestSenderRuleTakesItsPlaceAmongTheFixedRules(t *testing.T) {
	s := Set{Default: 1, Rules: []Rule{
		{ID: 1, Kind: BroughtBy, Value: "7", CollectionID: 10},
		{ID: 2, Kind: Sender, Value: "a@example.com", CollectionID: 20},
		{ID: 3, Kind: AI, Value: "payslips", CollectionID: 30},
	}}
	if got := s.Resolve(Doc{From: "a@example.com", BroughtBy: 7}, nil); got != 10 {
		t.Errorf("the rule above wins: got %d", got)
	}
	if got := s.Resolve(Doc{From: "a@example.com"}, []int64{3}); got != 20 {
		t.Errorf("sender above the AI rule: got %d", got)
	}
	if c := s.Candidates(Doc{From: "a@example.com"}); len(c) != 0 {
		t.Errorf("AI still asked below a matching sender rule: %+v", c)
	}
}
