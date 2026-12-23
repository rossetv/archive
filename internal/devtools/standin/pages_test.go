//go:build dev

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sampleIDs(t *testing.T, data string) map[string]int64 {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(data, "standin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Samples map[string]int64 `json:"page_samples"`
	}
	if err := json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}
	return info.Samples
}

func TestThePagesFlagAddsLongMixedAndTallDocuments(t *testing.T) {
	t.Parallel()
	plainData, data := t.TempDir(), t.TempDir()
	plain := start(t, plainData)
	before := plain.documents().Total
	if got := sampleIDs(t, plainData); got != nil {
		t.Errorf("samples without the flag: %v", got)
	}
	plain.stop()

	s := start(t, data, "-pages")
	ids := sampleIDs(t, data)
	if got := s.documents().Total; got != before+len(ids) || len(ids) != 5 {
		t.Fatalf("documents = %d with samples %v, %d without the flag", got, ids, before)
	}
	doc := func(name string) string { return fmt.Sprintf("%s/api/documents/%d", s.info.URL, ids[name]) }
	for name, want := range map[string]int{"bill": 3, "agreement": 48, "receipt": 1, "certificate": 2, "book": 500} {
		var d struct {
			Pages  int
			Status string
		}
		s.send("GET", doc(name), "", &d)
		status := "ready"
		if name == "certificate" {
			status = "needs"
		}
		if d.Pages != want || d.Status != status {
			t.Errorf("%s: %d pages, %s", name, d.Pages, d.Status)
		}
	}

	// Width over height of a page as drawn.
	shape := func(name string, page int) float64 {
		c, err := jpeg.DecodeConfig(bytes.NewReader(s.send("GET", fmt.Sprintf("%s/pages/%d", doc(name), page), "", nil)))
		if err != nil {
			t.Fatal(err)
		}
		return float64(c.Width) / float64(c.Height)
	}
	for page, landscape := range map[int]bool{1: false, 16: false, 17: true, 31: true, 48: false} {
		if got := shape("agreement", page); (got > 1) != landscape {
			t.Errorf("agreement page %d is %.2f wide for its height", page, got)
		}
	}

	if got := shape("receipt", 1); got >= 0.2 {
		t.Errorf("the receipt is %.2f wide for its height, not tall", got)
	}

	standing := func(name string, page int) int {
		var text struct{ Text string }
		s.send("GET", fmt.Sprintf("%s/text?page=%d", doc(name), page), "", &text)
		if !strings.Contains(text.Text, fmt.Sprintf("Page %d of", page)) {
			t.Errorf("%s page %d does not say its number: %.200q", name, page, text.Text)
		}
		return strings.Count(strings.ToLower(text.Text), "standing charge")
	}
	if a, b, c := standing("bill", 1), standing("bill", 2), standing("bill", 3); a != 0 || b < 2 || c != 1 {
		t.Errorf("standing charge on the bill's pages: %d %d %d", a, b, c)
	}
	var at []int
	for page := 1; page <= 48; page++ {
		if standing("agreement", page) > 0 {
			at = append(at, page)
		}
	}
	if fmt.Sprint(at) != "[6 23 44]" {
		t.Errorf("standing charge in the agreement on pages %v", at)
	}

	var review struct {
		Doubts []struct {
			Field  string
			Guess  *candidate
			Others []candidate
		}
	}
	s.send("GET", doc("certificate")+"/review", "", &review)
	var boxes []string
	for _, d := range review.Doubts {
		all := d.Others
		if d.Guess != nil {
			all = append([]candidate{*d.Guess}, all...)
		}
		for _, c := range all {
			if c.Box == nil || c.Box.W <= 0 || c.Box.H <= 0 {
				t.Errorf("%s %q has no box", d.Field, c.Value)
			}
			boxes = append(boxes, fmt.Sprintf("%s %s p%d", d.Field, c.Value, c.Page))
		}
	}
	want := "[sender Tamberline Heating p1 sender Fennimore Boiler Register p2 date 2026-11-03 p1 date 2026-03-11 p1]"
	if fmt.Sprint(boxes) != want {
		t.Errorf("doubts = %v", boxes)
	}
}

type candidate struct {
	Value string
	Page  int
	Box   *struct{ W, H float64 }
}
