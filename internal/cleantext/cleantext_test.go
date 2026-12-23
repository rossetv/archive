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
		{"joiners stay between visible characters", "می\u200cروم क्\u200dष \U0001F468\u200d\U0001F469\u200d\U0001F467 \U0001F3F3\ufe0f\u200d\U0001F308", 50, "می\u200cروم क्\u200dष \U0001F468\u200d\U0001F469\u200d\U0001F467 \U0001F3F3\ufe0f\u200d\U0001F308"},
		{"joiners elsewhere go and runs are one", "\u200dAc\u200c\u200d\u200cme \u200dCo\u200c \u200dLtd\u200d", 50, "Ac\u200cme Co Ltd"},
		{"no joiner left at the cut", "ab\u200dc", 2, "ab"},
		{"flags come through whole", "\U0001F1F5\U0001F1F9 \U0001F3F4\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f O’Brien", 50, "\U0001F1F5\U0001F1F9 \U0001F3F4\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f O’Brien"},
		{"a flag is never cut in half", "ab \U0001F3F4\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f", 8, "ab"},
		{"tags that spell no flag go", "\U0001F3F4\U000e0068\U000e0069\U000e007f", 50, "\U0001F3F4"},
		{"a selector stays with its character", "\u2764\ufe0f \U0001F3F3\ufe0f\u200d\U0001F308 1\ufe0f\u20e3 \u845b\U000E0100\u57ce \u1820\u180b", 50, "\u2764\ufe0f \U0001F3F3\ufe0f\u200d\U0001F308 1\ufe0f\u20e3 \u845b\U000E0100\u57ce \u1820\u180b"},
		{"other selectors go", "\ufe0fa\ufe0f\ufe00\U000E0101 \ufe0fb\u200d\U000E01EFc", 50, "a\ufe0f b\u200dc"},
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

func TestCutSaysWhetherTheLimitLeftSomethingOut(t *testing.T) {
	for in, want := range map[string]bool{"ab cd": true, "abc": true, "ab \u202e\n": false, "a\u200bb\u200d": false} {
		if _, cut := Cut(in, 2); cut != want {
			t.Errorf("Cut(%q, 2) = %v, want %v", in, cut, want)
		}
	}
}
