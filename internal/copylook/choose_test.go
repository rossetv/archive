package copylook

import (
	"context"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
)

func TestChooseAsksWheneverAnythingIsUnclear(t *testing.T) {
	t.Parallel()
	type pair struct {
		look               api.CopyLook
		same               bool
		digits             int
		newFiled, oldFiled bool
	}
	pages := func(p *pair, n int) {
		for _, s := range []*api.CopySeen{&p.look.New, &p.look.Old} {
			s.Pages = n
			for range n - 1 {
				s.Later = append(s.Later, api.CopySheet{Pixels: 3000})
			}
		}
	}
	for name, c := range map[string]struct {
		change func(*pair)
		want   string
	}{
		"a clear case":                {func(*pair) {}, "new"},
		"not judged":                  {func(p *pair) { p.look.Judged = false }, ""},
		"another document":            {func(p *pair) { p.look.Other = true }, ""},
		"not certain":                 {func(p *pair) { p.look.Certain = false }, ""},
		"texts not the same":          {func(p *pair) { p.same = false }, ""},
		"a number reads differently":  {func(p *pair) { p.digits = 1 }, ""},
		"another page count":          {func(p *pair) { p.look.Old.Pages = 2 }, ""},
		"not every page shown":        {func(p *pair) { p.look.Whole = false }, ""},
		"twenty pages":                {func(p *pair) { pages(p, 20) }, "new"},
		"a later page much smaller":   {func(p *pair) { pages(p, 3); p.look.New.Later[1].Pixels = 1999 }, ""},
		"a later page unknown":        {func(p *pair) { pages(p, 3); p.look.New.Later[1].Pixels = 0 }, ""},
		"a later page typed":          {func(p *pair) { pages(p, 3); p.look.New.Later[1] = api.CopySheet{Typed: true} }, "new"},
		"only the other's page typed": {func(p *pair) { pages(p, 3); p.look.Old.Later[1] = api.CopySheet{Typed: true} }, ""},
		"later pages not measured":    {func(p *pair) { p.look.New.Pages, p.look.Old.Pages = 2, 2 }, ""},
		"no word on which is better":  {func(p *pair) { p.look.Better = "" }, ""},
		"the better one cut":          {func(p *pair) { p.look.New.Cut = "edge" }, ""},
		"the other one cut":           {func(p *pair) { p.look.Old.Cut = "edge" }, "new"},
		"it lacks a signature":        {func(p *pair) { p.look.Old.Signed = true }, ""},
		"it lacks a stamp":            {func(p *pair) { p.look.Old.Stamped = true }, ""},
		"it lacks handwriting":        {func(p *pair) { p.look.Old.Written = true }, ""},
		"it lacks a second signature": {func(p *pair) {
			p.look.New.Signed, p.look.Old.Signed, p.look.Old.Only = true, true, []string{"signature"}
		}, ""},
		"it alone is signed":             {func(p *pair) { p.look.New.Signed = true }, "new"},
		"two thirds of the pixels":       {func(p *pair) { p.look.New.Pixels = 2000 }, "new"},
		"under two thirds of the pixels": {func(p *pair) { p.look.New.Pixels = 1999 }, ""},
		"its pixels unknown":             {func(p *pair) { p.look.New.Pixels = 0 }, ""},
		"the other's pixels unknown":     {func(p *pair) { p.look.Old.Pixels = 0 }, ""},
		"it is typed":                    {func(p *pair) { p.look.New.Typed, p.look.New.Pixels = true, 0 }, "new"},
		"only the other is typed":        {func(p *pair) { p.look.Old.Typed = true }, ""},
		"both are typed": {func(p *pair) {
			p.look.New = api.CopySeen{Pages: 1, Typed: true}
			p.look.Old = p.look.New
		}, "new"},
		"the old one is better": {func(p *pair) { p.look.Better = "old" }, "old"},
		"equal, the new one filed": {func(p *pair) {
			p.look.Better, p.newFiled = "same", true
		}, "new"},
		"equal, the old one filed": {func(p *pair) {
			p.look.Better, p.oldFiled = "same", true
		}, "old"},
		"equal, both filed": {func(p *pair) {
			p.look.Better, p.newFiled, p.oldFiled = "same", true, true
		}, "old"},
		"equal, neither filed": {func(p *pair) { p.look.Better = "same" }, "old"},
		"equal, the filed one cut": {func(p *pair) {
			p.look.Better, p.newFiled, p.look.New.Cut = "same", true, "edge"
		}, ""},
	} {
		seen := api.CopySeen{Pages: 1, Pixels: 3000}
		p := pair{look: api.CopyLook{Judged: true, Certain: true, Whole: true, Better: "new", New: seen, Old: seen}, same: true}
		c.change(&p)
		if got := Choose(p.look, p.same, p.digits, p.newFiled, p.oldFiled); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestTheAIIsCertainOnlyWhereItSaysSo(t *testing.T) {
	t.Parallel()
	l := looker(t)
	for name, c := range map[string]struct {
		said    string
		certain bool
	}{
		"certain":     {`\"certainly_same\":true,`, true},
		"not certain": {`\"certainly_same\":false,`, false},
		"no answer":   {"", false},
	} {
		f := newAI(t, 200, strings.Replace(said(bare, bare, "", ""), `\"first\":`, c.said+`\"first\":`, 1))
		got, _, _, err := l.Look(context.Background(), photo(t, paperSheet()), photo(t, paperSheet()), nil, f.ask)
		if err != nil || !got.Judged || got.Certain != c.certain {
			t.Errorf("%s: judged %v, certain %v, %v", name, got.Judged, got.Certain, err)
		}
		if !strings.Contains(f.asked(), `"certainly_same"`) {
			t.Errorf("%s: certainty is not asked for", name)
		}
	}
}
