//go:build dev

package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/db"
)

// pairs opens what a stopped stand-in left and lists the column of each pair.
func pairs(t *testing.T, data, column string) []string {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(data, "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	rows, err := d.R.QueryContext(t.Context(), "SELECT "+column+` FROM copy_pairs p
		JOIN documents n ON n.id = p.new_id JOIN documents o ON o.id = p.old_id ORDER BY p.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCopiesAddsAPairForEveryStateOfTheQuestion(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s := start(t, data, "-copies")

	var act api.ActivityResponse
	s.send("GET", s.info.URL+"/api/activity", "", &act)
	var top api.ReviewResponse
	s.send("GET", fmt.Sprintf("%s/api/documents/%d/review", s.info.URL, act.NeedsLook[0].ID), "", &top)
	if top.Copy == nil || top.Copy.Title != "Window guarantee" || !strings.HasPrefix(top.Copy.Old.AddedAt, "2024-03-16") {
		t.Errorf("on top of the pile: %+v", top.Copy)
	}
	s.stop()

	// The newer file, whether it waits, what is suggested, the marks on each scan
	// and what else was seen.
	got := pairs(t, data, `n.filename || ' ' || n.held || ' ' || json_extract(p.look, '$.judged') || ' ' || json_extract(p.look, '$.suggest')
		|| ' ' || json_array_length(COALESCE(json_extract(p.look, '$.new.marks'), '[]'))
		|| ' ' || json_array_length(COALESCE(json_extract(p.look, '$.old.marks'), '[]'))
		|| ' ' || COALESCE(json_extract(p.look, '$.numbers'), '-') || ' ' || COALESCE(json_extract(p.look, '$.new.dpi'), 0)
		|| ' ' || COALESCE(json_extract(p.look, '$.old.dpi'), 0) || ' ' || json_extract(p.look, '$.new.pages') || json_extract(p.look, '$.old.pages')`)
	slices.Sort(got)
	want := []string{
		"back-door-scan.pdf 1 1 old 2 2 - 300 100 11",
		"conservatory-scan.pdf 1 1 both 2 2 - 300 100 11",
		"gutter-scan.pdf 0 1 new 1 1 - 300 100 11",
		"lessons-scan.pdf 1 1 new 0 0 - 300 100 32",
		"porch-scan.pdf 1 0  0 0 - 300 100 11",
		"roof-scan.pdf 1 1 new 1 1 - 300 100 11",
		"skylight-scan.pdf 1 1 both 0 0 real 300 100 11",
		"window-scan.pdf 1 1 new 1 1 - 300 100 11",
	}
	if !slices.Equal(got, want) {
		t.Errorf("pairs:\n%s", strings.Join(got, "\n"))
	}
}

// Sam does not see the old scan of one pair, and is sent its new one as a paper
// that waits its turn.
func TestCopiesHoldsOnePaperThatSamSeesWithoutTheOldOne(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), "-copies")
	defer s.stop()
	var info struct {
		Sam struct{ Session string }
	}
	s.read("standin.json", &info)
	s.info.Alex.Session = info.Sam.Session
	var docs api.DocumentsResponse
	s.send(http.MethodGet, s.info.URL+"/api/documents?status=processing&limit=50", "", &docs)
	var queued, waiting []string
	for _, d := range docs.Documents {
		if d.Waits {
			waiting = append(waiting, d.File)
		} else {
			queued = append(queued, d.File)
		}
	}
	if !slices.Contains(queued, "roof-scan.pdf") || len(waiting) != 0 {
		t.Errorf("queued %v, waiting for someone %v", queued, waiting)
	}
}

func TestCopiesAreInNoOtherHouseholdAtHome(t *testing.T) {
	t.Parallel()
	for name, flags := range map[string][]string{"the usual one": {"-docs", "120"}, "-desk": {"-desk", "-docs", "120"}, "-household": {"-household"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			data := t.TempDir()
			start(t, data, flags...).stop()
			if got := pairs(t, data, `o.filename || ' and ' || n.filename`); len(got) != 0 {
				t.Errorf("alike: %v", got)
			}
		})
	}
}
