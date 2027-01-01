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
	// The AI sees no more than maxShown pages of a scan.
	if l.New.Pages != l.Old.Pages || l.New.Pages > maxShown {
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
	if keep.Cut != "" || hasMore(drop, keep) {
		return ""
	}
	// A typed page loses nothing to its size.
	if !keep.Typed && (drop.Typed || keep.Pixels == 0 || drop.Pixels == 0 ||
		float64(keep.Pixels) < leastPixelShare*float64(drop.Pixels)) {
		return ""
	}
	return better
}
