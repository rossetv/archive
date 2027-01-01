package copylook

import "github.com/rossetv/archive/internal/api"

// A scan with under this share of the other's pixels is not kept unasked. The
// two thirds were chosen on few pairs of scans.
const leastPixelShare = 2.0 / 3

// Choose is the scan to keep without asking, "new" or "old", or "" where a
// person must say: the other is put in the Trash, so any doubt asks. same and
// digits are what samepaper.Same says of the two texts.
func Choose(l api.CopyLook, same bool, digits int, newFiled, oldFiled bool) string {
	if !l.Judged || l.Other || !l.Certain || !same || digits != 0 {
		return ""
	}
	// A signature could be on a page the AI did not see.
	if l.New.Pages != l.Old.Pages || !l.Whole {
		return ""
	}
	better := l.Better
	if better == "same" {
		better = "old"
		if newFiled && !oldFiled {
			better = "new"
		}
	}
	var keep, drop api.CopySeen
	switch better {
	case "new":
		keep, drop = l.New, l.Old
	case "old":
		keep, drop = l.Old, l.New
	default:
		return ""
	}
	if keep.Cut != "" || hasMore(drop, keep) || len(drop.Only) > 0 {
		return ""
	}
	kept, dropped := sheets(keep), sheets(drop)
	if len(kept) != keep.Pages || len(dropped) != drop.Pages {
		return ""
	}
	for i, k := range kept {
		d := dropped[i]
		// A typed page loses nothing to its size.
		if !k.Typed && (d.Typed || k.Pixels == 0 || d.Pixels == 0 || float64(k.Pixels) < leastPixelShare*float64(d.Pixels)) {
			return ""
		}
	}
	return better
}

// sheets is what was measured of each page of a scan.
func sheets(s api.CopySeen) []api.CopySheet {
	return append([]api.CopySheet{{Pixels: s.Pixels, Typed: s.Typed}}, s.Later...)
}
