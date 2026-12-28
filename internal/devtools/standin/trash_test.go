//go:build dev

package main

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
)

// row is what a paper in the Trash shows: who, whether through Claude, how many
// days ago, and whether it is a photo.
func row(d api.TrashRow) string {
	at, err := time.Parse(time.RFC3339, d.MovedAt)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%s by %s claude=%v %vd photo=%v", d.Title, d.MovedBy, d.ByClaude, math.Round(time.Since(at).Hours()/24), d.Photo)
}

func (s *running) trash() (out api.TrashResponse) {
	s.t.Helper()
	s.send("GET", s.info.URL+"/api/trash", "", &out)
	return out
}

func TestTrashPlanFollowsTheDesign(t *testing.T) {
	t.Parallel()
	if got := trashPlan(0); got != nil {
		t.Errorf("-trash 0: %v", got)
	}
	if got := trashPlan(1); len(got) != 1 || got[0].title != "Appointment letter Nov 2022" {
		t.Errorf("-trash 1: %v", got)
	}
	today := trashPlan(8)
	if len(today) != 8 || slices.ContainsFunc(today, func(b binned) bool { return b.claude || b.by != "alex" || b.left != 30 }) {
		t.Errorf("-trash 8: %v", today)
	}
	many := trashPlan(300)
	left, claude := map[int]bool{}, 0
	for _, b := range many {
		left[b.left] = true
		if b.claude {
			claude++
		}
	}
	if len(many) != 300 || len(left) != 30 || claude != 2 {
		t.Errorf("-trash 300: %d papers on %d days, %d of Claude's", len(many), len(left), claude)
	}
	// The first of the extra ones, as the design counts them.
	if b := trashPlan(20)[11]; b.title != trashDrawn[0].title || b.left != 7 {
		t.Errorf("the twelfth: %+v", b)
	}
}

func TestTrashFlagGoesWithAHousehold(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		o  options
		ok bool
	}{
		"household":      {options{household: true, trash: 11}, true},
		"many":           {options{many: 400, trash: 300}, true},
		"not given":      {options{}, true},
		"alone":          {options{trash: 1}, false},
		"with few":       {options{few: true, trash: 1}, false},
		"more than made": {options{many: 10, trash: 11}, false},
		"negative":       {options{household: true, trash: -1}, false},
	} {
		if err := tc.o.trashFlags(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTrashHoldsThePapersOfTheDesign(t *testing.T) {
	t.Parallel()
	// Past eleven there are copies, which must not be taken for duplicates.
	s := start(t, t.TempDir(), "-household", "-trash", "20")
	defer s.stop()

	all := s.trash()
	if all.Total != 20 || len(all.Documents) != 20 {
		t.Fatalf("%d papers in the Trash", all.Total)
	}
	got := map[string]api.TrashRow{}
	var rows []string
	for _, d := range all.Documents {
		rows = append(rows, row(d))
		got[row(d)] = d
	}
	want := []string{
		"Car service receipt Jan 2023 by Alex claude=false 0d photo=false",
		"Boiler service record Mar 2023 by Alex claude=false 0d photo=false",
		"Notice of tax code Feb 2023 by Alex claude=false 0d photo=false",
		"Car insurance quote Nov 2026 by Sam claude=true 1d photo=false",
		"Mobile invoice Nov 2026 by Alex claude=true 1d photo=false",
		"Appointment letter Nov 2022 by Sam claude=false 6d photo=false",
		"Under-12s fixtures 17 Nov 2026 by Sam claude=false 8d photo=false",
		"scan0133.pdf by Robin claude=false 14d photo=false",
		"The plot in June by Robin claude=false 20d photo=true",
		"Home insurance renewal Aug 2022 by Alex claude=false 25d photo=false",
		"Mobile phone invoice Oct 2022 by Alex claude=false 28d photo=false",
	}
	// In this order among the copies, newest first.
	drawn := slices.DeleteFunc(slices.Clone(rows), func(r string) bool { return !slices.Contains(want, r) })
	if !slices.Equal(slices.Compact(drawn), want) {
		t.Errorf("the Trash holds %q", rows)
	}

	for r, folder := range map[string]string{want[0]: "Car", want[7]: "Household", want[8]: "Allotment"} {
		var doc api.DocumentResponse
		s.send("GET", fmt.Sprintf("%s/api/documents/%d", s.info.URL, got[r].ID), "", &doc)
		if doc.Collection.Name != folder {
			t.Errorf("%s: in %q", doc.Title, doc.Collection.Name)
		}
		// History says it was thrown away when the Trash does.
		i := slices.IndexFunc(doc.History, func(h api.HistoryEntry) bool { return h.Field == "trash" })
		if i < 0 || doc.History[i].At != got[r].MovedAt {
			t.Errorf("%s: moved %s, history %+v", doc.Title, got[r].MovedAt, doc.History)
		}
	}
	if n := s.list("").Total; n != 148 {
		t.Errorf("%d papers left in the Library", n)
	}
}

func TestTrashTakesPapersOfMany(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), "-many", "60", "-trash", "40")
	defer s.stop()
	all := s.trash()
	claude, ages := 0, map[string]bool{}
	for _, d := range all.Documents {
		if d.ByClaude {
			claude++
		}
		ages[d.MovedAt[:len(time.DateOnly)]] = true
	}
	if all.Total != 40 || claude != 2 || len(ages) < 20 || s.list("").Total != 20 {
		t.Errorf("%d in the Trash, %d of Claude's, over %d days", all.Total, claude, len(ages))
	}
}
