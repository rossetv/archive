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
