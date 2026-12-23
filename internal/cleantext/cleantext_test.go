package cleantext

import "testing"

func TestLineKeepsOneVisibleLineCutToTheLimit(t *testing.T) {
	for _, c := range []struct {
		name, in string
		max      int
		want     string
	}{
		{"runs of space and line breaks become one space", " \tAcme\r\n\n  Energy\u2028Ltd\u00a0 ", 50, "Acme Energy Ltd"},
		{"invisible characters go", "A\x00c\x1bm\u202ee\u200b \u200b\ufeffCo\U000e0041", 50, "Acme Co"},
		{"letters of every script stay", "Électricité Ωμέγα محمد 東京 हिन्दी", 50, "Électricité Ωμέγα محمد 東京 हिन्दी"},
		{"cut between runes", "ééééé", 3, "ééé"},
		{"no space left at the cut", "ab cd", 3, "ab"},
		{"nothing visible", " \u200f\n ", 10, ""},
		{"no room", "abc", 0, ""},
		{"broken bytes go", "a\xffb", 10, "ab"},
	} {
		if got := Line(c.in, c.max); got != c.want {
			t.Errorf("%s: Line(%q, %d) = %q, want %q", c.name, c.in, c.max, got, c.want)
		}
	}
}
