//go:build dev

package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
)

func TestDeskMakesTheHouseholdThatActivityIsLookedAtWith(t *testing.T) {
	t.Parallel()
	// Some filler, as a start by hand has: what of it waits must not show.
	s := start(t, t.TempDir(), "-desk", "-docs", "20")
	// Gone before its folder is removed, or it writes into it meanwhile.
	defer s.stop()

	var act api.ActivityResponse
	s.send("GET", s.info.URL+"/api/activity", "", &act)

	// Eight papers, the newest two of several pages.
	var asked []string
	var pages [][]int // of each answer, for those two
	for _, d := range act.NeedsLook {
		var review api.ReviewResponse
		s.send("GET", fmt.Sprintf("%s/api/documents/%d/review", s.info.URL, d.ID), "", &review)
		kind := review.Cause
		if len(asked) < 2 {
			for _, doubt := range review.Doubts {
				var on []int
				// The people of a paper are offered apart from the guess.
				for _, c := range doubt.Candidates() {
					on = append(on, c.Page)
				}
				pages = append(pages, on)
			}
		}
		if kind == "doubt" && len(review.Doubts) == 1 {
			kind = review.Doubts[0].Field
			// The place on the page that the desk marks.
			if g := review.Doubts[0].Guess; kind == "sender" && (g == nil || g.Page != 1) {
				t.Errorf("the sender has no place: %+v", g)
			}
		}
		asked = append(asked, kind)
	}
	if want := []string{"date", "doubt", "sender", "no_date", "person", "type", "locked", "ai_down"}; act.NeedsLookTotal != 8 || !slices.Equal(asked, want) {
		t.Errorf("%d wait, newest first: %v", act.NeedsLookTotal, asked)
	}

	// The cover's date, the club form's kind and its people: the page of each answer.
	if got, want := fmt.Sprint(pages), "[[1 3 2] [1 3] [3 4]]"; got != want {
		t.Errorf("the answers are read on pages %s, want %s", got, want)
	}

	var held []string
	for _, h := range act.Held {
		held = append(held, fmt.Sprintf("%s %d %t", h.Reason, h.Files, h.CanAllow))
	}
	if want := []string{"unknown 1 true", "auth 1 false", "unknown 2 true"}; !slices.Equal(held, want) {
		t.Errorf("held: %v", held)
	}
	if len(act.Warnings) != 0 || len(act.RulesNeed) != 0 {
		t.Errorf("problems: %+v %+v", act.Warnings, act.RulesNeed)
	}

	// The newest changes are the desk's four notes.
	var changes []*api.LatelyChange
	days := map[string]bool{}
	for _, e := range act.Lately.Entries {
		if e.Change != nil {
			changes = append(changes, e.Change)
		} else {
			days[e.At[:len(time.DateOnly)]] = true
		}
	}
	if len(days) < 4 {
		t.Errorf("papers on %d days", len(days))
	}
	if len(changes) < 7 {
		t.Fatalf("changes: %d", len(changes))
	}
	// Newest first: four by Alex in Settings, Claude for Sam and for Alex, the run.
	stack := []*api.LatelyChange{changes[0], changes[1], changes[2], changes[3]}
	sam, alex, run := changes[5], changes[4], changes[6]
	if alex.At > sam.At { // the tag is of yesterday, the move of today
		sam, alex = alex, sam
	}
	at := func(c *api.LatelyChange) time.Time {
		t.Helper()
		got, err := time.Parse(time.RFC3339, c.At)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, c := range stack {
		if c.Claude || c.Who != "Alex Rivera" || c.Undo == "" || at(stack[0]).Sub(at(c)) > 10*time.Minute {
			t.Errorf("in the stack: %+v", c.ChangeRow)
		}
	}
	if !sam.Claude || sam.Who != "Sam Okafor" || !alex.Claude || alex.Who != "Alex Rivera" || alex.Documents != 3 {
		t.Errorf("Claude: %+v %+v", sam.ChangeRow, alex.ChangeRow)
	}
	if run.Run == 0 || run.Undo == "" || run.What != "Filed again by the instruction “Money”" || at(alex).Sub(at(run)) < 48*time.Hour {
		t.Errorf("the run: %+v", run.ChangeRow)
	}
}
