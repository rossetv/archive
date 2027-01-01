package copylook

import (
	"bytes"
	"image/jpeg"
	"slices"

	"github.com/rossetv/archive/internal/api"
)

const (
	// A box the thing is said to be in must be at least this inked.
	minInk = 0.02
	// Where it is missing there must be this much less, and at most this share of
	// it: an empty signature line has ink too.
	minLessInk, maxLeftInk = 0.01, 0.6
	maxBox                 = 0.5 // of the page's width times height: a larger box points at nothing
	maxMarks               = 8
)

// mark keeps of the AI's boxes those the pictures bear out. Each is judged by
// itself, so that a place that is not sure does not take the other with it.
func mark(look *api.CopyLook, differences []difference, a, b shown) {
	for _, d := range differences {
		has, lacks, in, out, lacking := &look.New, &look.Old, a, b, "old"
		if d.In == "second" {
			has, lacks, in, out, lacking = &look.Old, &look.New, b, a, "new"
		} else if d.In != "first" {
			continue
		}
		// What the suggested scan cuts off is nothing to look for on either.
		if !onlyOne(d.What, *has, *lacks) || d.What == "last_line" && look.Suggest == lacking {
			continue
		}
		present, ok := inkAt(in, d.PagePresent, d.BoxPresent)
		if !ok {
			continue
		}
		if present >= minInk && len(has.Marks) < maxMarks {
			has.Marks = append(has.Marks, api.CopyMark{Page: d.PagePresent, Box: d.BoxPresent})
		}
		missing, ok := inkAt(out, d.PageMissing, d.BoxMissing)
		if ok && present-missing >= minLessInk && missing <= maxLeftInk*present && len(lacks.Marks) < maxMarks {
			lacks.Marks = append(lacks.Marks, api.CopyMark{Page: d.PageMissing, Box: d.BoxMissing})
		}
	}
}

// only notes for each scan what it alone has, by what the AI says of each or by
// its list of differences: of two signatures that one scan lacks the second of,
// only the list tells.
func only(look *api.CopyLook, differences []difference) {
	for _, what := range []string{"signature", "stamp", "handwriting", "last_line"} {
		listed := func(in string) bool {
			return slices.ContainsFunc(differences, func(d difference) bool { return d.What == what && d.In == in })
		}
		if listed("first") || onlyOne(what, look.New, look.Old) {
			look.New.Only = append(look.New.Only, what)
		}
		if listed("second") || onlyOne(what, look.Old, look.New) {
			look.Old.Only = append(look.Old.Only, what)
		}
	}
}

// onlyOne says whether the rest of the answer agrees that has has it and lacks
// does not.
func onlyOne(what string, has, lacks api.CopySeen) bool {
	switch what {
	case "signature":
		return has.Signed && !lacks.Signed
	case "stamp":
		return has.Stamped && !lacks.Stamped
	case "handwriting":
		return has.Written && !lacks.Written
	case "last_line":
		return lacks.Cut == "last_line" && has.Cut != "last_line"
	}
	return false
}

// inkAt is the ink in a box of a page that was sent, not ok for a box that is
// not on one.
func inkAt(s shown, page int, box api.Box) (float64, bool) {
	p, ok := s.page(page)
	if !ok || box.X < 0 || box.Y < 0 || box.W <= 0 || box.H <= 0 || box.X+box.W > 1 || box.Y+box.H > 1 || box.W*box.H > maxBox {
		return 0, false
	}
	img, err := jpeg.Decode(bytes.NewReader(p.jpeg))
	if err != nil {
		return 0, false
	}
	return inkShare(img, box), true
}
