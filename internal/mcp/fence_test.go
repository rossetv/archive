package mcp

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

var boundary = regexp.MustCompile(`untrusted-document-text-[A-Z2-7]{26}`)

var fenced = regexp.MustCompile(`(?s)^<(untrusted-document-text-[A-Z2-7]{26})>\n(.*)\n</(untrusted-document-text-[A-Z2-7]{26})>$`)

// unfence returns what is inside a fence and its boundary.
func unfence(t *testing.T, s string) (body, tag string) {
	t.Helper()
	g := fenced.FindStringSubmatch(s)
	if g == nil || g[1] != g[3] {
		t.Fatalf("not fenced: %q", s)
	}
	return g[2], g[1]
}

func TestEachResponseFencesWithItsOwnBoundaryAndSaysWhich(t *testing.T) {
	f := newFixture(t)
	cs := f.session(t, f.Sam)
	read := func() (string, string) {
		text, _ := call(t, cs, "get_documents", m{"ids": []int64{f.SamDoc}})
		out := decode[getOut](t, text)
		_, tag := unfence(t, out.Documents[0].Text)
		return tag, out.Notice
	}
	one, notice := read()
	two, _ := read()
	if one == two || !strings.Contains(notice, one) {
		t.Errorf("boundaries %q and %q, notice %q", one, two, notice)
	}
}

func TestEveryToolHasATitleAndSaysWhatItMayDo(t *testing.T) {
	f := newFixture(t)
	res, err := f.session(t, f.Alex).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		a := tool.Annotations
		if tool.Title == "" || a == nil || !a.ReadOnlyHint && a.DestructiveHint == nil {
			t.Errorf("%s: title %q, hints %+v", tool.Name, tool.Title, a)
		}
	}
}
