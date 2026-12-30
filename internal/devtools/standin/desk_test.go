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
	defer func() {
		s.stop()
		alikeAreNotAsked(t, s.data)
	}()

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

	// The desk's four notes: Claude's, then Alex's four changes as one line, then
	// the run.
	days := map[string]bool{}
	for _, e := range act.Lately.Entries {
		if e.Document != nil {
			days[e.At[:len(time.DateOnly)]] = true
		}
	}
	if len(days) < 4 {
		t.Errorf("papers on %d days", len(days))
	}
	if len(act.Changed) != 4 {
		t.Fatalf("changed: %+v", act.Changed)
	}
	sam, alex, own, run := act.Changed[0], act.Changed[1], act.Changed[2], act.Changed[3]
	if !sam.Claude || sam.Who != "Sam Okafor" || !alex.Claude || alex.Who != "Alex Rivera" || alex.Documents != 3 {
		t.Errorf("Claude: %+v %+v", sam, alex)
	}
	if own.Claude || own.Who != "Alex Rivera" || own.Changes != 4 || own.Undo != "" || !own.See {
		t.Errorf("Alex's own: %+v", own)
	}
	// Several changes are taken back from their sheet.
	var sheet struct {
		Undo *struct{ At string }
	}
	s.send("GET", s.info.URL+"/api/changes/"+own.ID+"/"+own.First, "", &sheet)
	if sheet.Undo == nil || sheet.Undo.At != "/api/changes/"+own.ID+"/"+own.First+"/undo" {
		t.Errorf("the sheet of Alex's own: %+v", sheet.Undo)
	}
	at := func(l api.ChangeLine) time.Time {
		t.Helper()
		got, err := time.Parse(time.RFC3339, l.At)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if run.Run == 0 || run.Undo == "" || run.What != "Filed again by the instruction “Money”" || at(alex).Sub(at(run)) < 48*time.Hour {
		t.Errorf("the run: %+v", run)
	}
}
