package rulecheck

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/attributes"
)

var club = Draft{Name: "Club", Kind: attributes.One, Rule: "The club it is from, and remind me to pay."}

// sentTo is the instructions and the message of the last request.
func sentTo(t *testing.T, p *provider) (instructions, message string) {
	t.Helper()
	var req struct {
		System   []struct{ Text string }
		Messages []struct{ Content []struct{ Text string } }
	}
	if err := json.Unmarshal([]byte(p.sent), &req); err != nil {
		t.Fatal(err)
	}
	for _, s := range req.System {
		instructions += s.Text
	}
	return instructions, req.Messages[0].Content[0].Text
}

func TestAnAttributesVerdictIsKeptByNameKindAndRule(t *testing.T) {
	ctx := context.Background()
	d, p := open(t), &provider{answer: broken()}
	c := p.client(t)
	if _, err := CheckAttribute(ctx, d, nil, "m", club); !errors.Is(err, ErrNotReady) {
		t.Fatalf("without a client: %v", err)
	}
	if _, err := CheckAttribute(ctx, d, c, "m", club); err != nil {
		t.Fatal(err)
	}
	got, err := ForAttribute(ctx, d, Draft{Name: " Club ", Kind: club.Kind, Rule: club.Rule + "\n"})
	if err != nil || got != (Advice{Text: club.Rule, Judgement: broken()}) {
		t.Fatalf("stored = %+v, %v", got, err)
	}
	suggestion := Draft{Name: club.Name, Kind: club.Kind, Rule: suggested}
	if a, err := CheckAttribute(ctx, d, c, "m", suggestion); err != nil || a.Verdict != Works || p.calls != 1 {
		t.Errorf("the suggestion: %+v, %v, %d calls", a, err, p.calls)
	}
	for what, other := range map[string]Draft{
		"name": {Name: "Team", Kind: club.Kind, Rule: club.Rule},
		"kind": {Name: club.Name, Kind: attributes.Several, Rule: club.Rule},
		"rule": {Name: club.Name, Kind: club.Kind, Rule: "The club."},
	} {
		if a, err := ForAttribute(ctx, d, other); err != nil || a.Verdict != "" || !a.Due {
			t.Errorf("another %s: %+v, %v", what, a, err)
		}
	}
}

func TestMyWordingCanBeKeptAfterCantWork(t *testing.T) {
	ctx := context.Background()
	d, p := open(t), &provider{answer: broken()}
	if _, err := CheckAttribute(ctx, d, p.client(t), "m", club); err != nil {
		t.Fatal(err)
	}
	if kept, err := KeepAttribute(ctx, d, club); err != nil || !kept {
		t.Fatalf("keep = %v, %v", kept, err)
	}
	if a, err := ForAttribute(ctx, d, club); err != nil || !a.Kept || a.Verdict != Broken {
		t.Errorf("%+v, %v", a, err)
	}
}

func TestAReadyMadeAttributeWorksWithoutAsking(t *testing.T) {
	ctx := context.Background()
	d := open(t)
	stored, err := attributes.Load(ctx, d.R) // as a new database holds them
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range stored {
		for _, rule := range []string{a.Rule, a.Line, a.Line + "."} {
			got, err := CheckAttribute(ctx, d, nil, "m", Draft{Name: a.Name, Kind: a.Kind, Rule: rule})
			if err != nil || got.Verdict != Works || got.Due {
				t.Errorf("%s with %q: %+v, %v", a.Name, rule, got, err)
			}
		}
	}
	due, _ := stored.ByKey("due")
	for what, draft := range map[string]Draft{
		"renamed":      {Name: "Pay by", Kind: due.Kind, Rule: due.Rule},
		"another kind": {Name: due.Name, Kind: attributes.Text, Rule: due.Rule},
	} {
		if _, err := CheckAttribute(ctx, d, nil, "m", draft); !errors.Is(err, ErrNotReady) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestAnAttributeIsAskedAboutWithTheOthersNames(t *testing.T) {
	d, p := open(t), &provider{answer: Judgement{Verdict: Works}}
	if _, err := d.W.Exec(`UPDATE attributes SET name = 'Team' WHERE key = 'about'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.W.Exec(`UPDATE attributes SET enabled = 1 WHERE key IN ('about', 'account')`); err != nil {
		t.Fatal(err)
	}
	renamed := Draft{Key: "about", Name: club.Name, Kind: club.Kind, Rule: club.Rule}
	if _, err := CheckAttribute(context.Background(), d, p.client(t), "m", renamed); err != nil {
		t.Fatal(err)
	}
	_, message := sentTo(t, p)
	var got struct {
		Name   string   `json:"name"`
		Holds  string   `json:"what_goes_in_it"`
		Rule   string   `json:"rule_to_check"`
		Others []string `json:"other_attributes"`
	}
	if err := json.Unmarshal([]byte(message), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != club.Name || got.Holds != "one name" || got.Rule != club.Rule {
		t.Errorf("sent %+v", got)
	}
	if want := []string{"Sender", "Type", "People", "Tags", "Note", "Account"}; !slices.Equal(got.Others, want) {
		t.Errorf("others = %q", got.Others)
	}
}

func TestARuleIsJudgedAgainstTheAttributesThatAreOn(t *testing.T) {
	d, p := open(t), &provider{answer: Judgement{Verdict: Works}}
	if _, err := d.W.Exec(`UPDATE attributes SET enabled = (key = 'account')`); err != nil {
		t.Fatal(err)
	}
	check(t, d, p.client(t), reminder)
	instructions, _ := sentTo(t, p)
	if !strings.Contains(instructions, `"Account": an ID that comes back`) || strings.Contains(instructions, `"Sender":`) {
		t.Errorf("sent %q", instructions)
	}
}

func TestPruneAttributesForgetsOldDrafts(t *testing.T) {
	ctx := context.Background()
	d, p := open(t), &provider{answer: broken()}
	c := p.client(t)
	draft := func(name string) Draft { return Draft{Name: name, Kind: attributes.One, Rule: club.Rule} }
	checked := func(a Draft) {
		t.Helper()
		if _, err := CheckAttribute(ctx, d, c, "m", a); err != nil {
			t.Fatal(err)
		}
	}
	// age makes every verdict so far that much old.
	age := func(by time.Duration) {
		t.Helper()
		if _, err := d.W.Exec(`UPDATE rule_advice SET at = ?`, time.Now().Add(-by).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	kept := func(a Draft) bool {
		t.Helper()
		got, err := ForAttribute(ctx, d, a)
		if err != nil {
			t.Fatal(err)
		}
		return got.Verdict != ""
	}

	checked(draft("Kept"))
	checked(draft("Off"))
	checked(draft("Deleted"))
	checked(draft("Dropped"))
	for _, list := range []List{Filing, Collection} {
		if _, err := Check(ctx, d, c, "m", list, reminder, 0); err != nil {
			t.Fatal(err)
		}
	}
	age(25 * time.Hour)
	checked(draft("Typing"))
	set := attributes.Set{
		{Name: "Kept", Kind: attributes.One, Rule: club.Rule, Enabled: true},
		{Name: "Off", Kind: attributes.One, Rule: club.Rule},
		{Name: "Deleted", Kind: attributes.One, Rule: club.Rule, DeletedAt: 1},
	}
	if err := PruneAttributes(ctx, d, set); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]bool{"Kept": true, "Off": true, "Deleted": false, "Dropped": false, "Typing": true} {
		if kept(draft(name)) != want {
			t.Errorf("%s: kept = %v", name, !want)
		}
	}
	suggestion := draft("Kept")
	suggestion.Rule = suggested
	if !kept(suggestion) {
		t.Error("the suggestion for a stored attribute is forgotten")
	}
	for _, list := range []List{Filing, Collection} {
		if a, err := ForRules(ctx, d, list, reminder); err != nil || a[0].Verdict == "" {
			t.Errorf("%s: %+v, %v", list, a, err)
		}
	}
}

func TestASuggestedRuleHasNoAttributeNameBeforeIt(t *testing.T) {
	for rewrite, want := range map[string]string{
		" club: The club it is from. ": "The club it is from.",
		"Clubs: and societies.":        "Clubs: and societies.",
		"Club: " + club.Rule:           "",
	} {
		d, p := open(t), &provider{answer: Judgement{Verdict: Improve, Reason: "Why.", Rewrite: rewrite}}
		a, err := CheckAttribute(context.Background(), d, p.client(t), "m", club)
		if err != nil || a.Rewrite != want {
			t.Errorf("%q: %q, %v", rewrite, a.Rewrite, err)
		}
	}
}
