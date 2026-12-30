package collections

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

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

func TestReleasingAWaitingDocumentAnswersItsRequestForACollection(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name, is_default) VALUES (1, 'Home', 1)`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, awaiting_rules, status, step, reason, created_at, updated_at) VALUES
			(1, 1, 1, printf('%064d', 1), 'upload', 1, 'needs_look', 'collection', 'Choose a collection', 1, 1),
			(2, 1, 1, printf('%064d', 2), 'upload', 1, 'needs_look', 'retry', 'Password protected', 1, 1)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Write(ctx, func(tx *sql.Tx) error { return ReleaseWaiting(ctx, tx, time.Unix(2, 0)) }); err != nil {
		t.Fatal(err)
	}
	var got string
	err = d.R.QueryRow(`SELECT group_concat(concat_ws('|', status, step, reason, awaiting_rules), ' ') FROM (SELECT * FROM documents ORDER BY id)`).Scan(&got)
	if want := "ready|||0 needs_look|retry|Password protected|0"; err != nil || got != want {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}
}

func TestReleasingAWaitingDocumentDoesNotFileAHeldPaper(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name, is_default) VALUES (1, 'Home', 1)`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, awaiting_rules, status, step, reason, held, created_at, updated_at) VALUES
			(1, 1, 1, printf('%064d', 1), 'upload', 1, 'needs_look', 'collection', 'Choose a collection', 1, 1, 1)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Write(ctx, func(tx *sql.Tx) error { return ReleaseWaiting(ctx, tx, time.Unix(2, 0)) }); err != nil {
		t.Fatal(err)
	}
	var got string
	err = d.R.QueryRow(`SELECT concat_ws('|', held, status, step, awaiting_rules) FROM documents`).Scan(&got)
	if want := "1|needs_look|collection|0"; err != nil || got != want {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}
}

func TestReleasingAWaitingDocumentStillHonoursTheSenderRule(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1, 'alex@example.com', 1)`,
		`INSERT INTO collections (id, name, is_default) VALUES (1, 'Home', 1), (2, 'Bills', 0)`,
		`INSERT INTO collection_rules (position, kind, value, collection_id) VALUES (1, 'sender', 'bills@example.com', 2)`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, verified_from, awaiting_rules, created_at, updated_at) VALUES
			(1, 2, 1, printf('%064d', 1), 'email', 'bills@example.com', 1, 1, 1)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Write(ctx, func(tx *sql.Tx) error { return ReleaseWaiting(ctx, tx, time.Unix(2, 0)) }); err != nil {
		t.Fatal(err)
	}
	var got int64
	if err := d.R.QueryRow(`SELECT collection_id FROM documents WHERE id = 1`).Scan(&got); err != nil || got != 2 {
		t.Fatalf("collection %d, %v, want the sender's 2", got, err)
	}
}
