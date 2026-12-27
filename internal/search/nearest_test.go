package search_test

import (
	"database/sql"
	"testing"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/search"
)

var sam = authz.Principal{UserID: 2, Perms: authz.View, Collections: []int64{2}}

func nearestTo(t *testing.T, d search.DBTX, p authz.Principal, word string) string {
	t.Helper()
	got, ok, err := search.NearestWord(ctx, d, p, word)
	if err != nil || ok != (got != "") {
		t.Fatalf("%q: %q %v %v", word, got, ok, err)
	}
	return got
}

func TestNearestWordIsTheOneASlipAway(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "home insurance for the boiler, and 2027 forms")
		addDoc(t, tx, 2, 1, 1, false, "Note", "the boiled egg")
		addDoc(t, tx, 3, 1, 1, false, "Note", "boiled rice")
		addDoc(t, tx, 4, 1, 1, true, "Binned", "a kettle")
	})
	for word, want := range map[string]string{
		"insurence": "insurance", //nolint:misspell // a slip to mend
		"insuarnce": "insurance", // two letters swapped are one slip
		"Boielr":    "boiler",
		"boilex":    "boiled", // of equals, the one in most documents
		"insurrnse": "insurance",
		"boxlex":    "", // two slips are too many for a short word
		"nsurance":  "", // the first letter is kept
		"insurance": "",
		"insur":     "",
		"kettel":    "", // only in the Trash
		"202":       "",
		"xylophone": "",
		"":          "",
	} {
		if got := nearestTo(t, d.R, alex, word); got != want {
			t.Errorf("%q: %q, want %q", word, got, want)
		}
	}
}

func TestAWordFromADocumentOutOfReachIsNeverOffered(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "the insurance renews")
		// Out of Sam's reach, and in Sam's only as the start of a longer word.
		addDoc(t, tx, 2, 1, 1, false, "Letter", "the mortgage")
		addDoc(t, tx, 3, 2, 2, false, "Sams", "mortgages and a plain page")
		// More of Alex's hold "pension"; for Sam only the count of Sam's counts.
		addDoc(t, tx, 4, 1, 1, false, "A", "tenant")
		addDoc(t, tx, 5, 1, 1, false, "B", "tenant")
		addDoc(t, tx, 6, 2, 2, false, "C", "tenancy tenants")
		addDoc(t, tx, 7, 2, 2, false, "D", "tenaxt")
		addDoc(t, tx, 8, 2, 2, false, "E", "tenaxt")
		addDoc(t, tx, 9, 2, 2, false, "F", "tenast")
	})
	for _, c := range []struct {
		p          authz.Principal
		word, want string
	}{
		{alex, "insurence", "insurance"}, //nolint:misspell // a slip to mend
		{sam, "insurence", ""},           //nolint:misspell // a slip to mend
		{alex, "mortgaeg", "mortgage"},
		{sam, "mortgaeg", "mortgages"},
		{alex, "tenamt", "tenant"},
		{sam, "tenamt", "tenaxt"},
	} {
		if got := nearestTo(t, d.R, c.p, c.word); got != c.want {
			t.Errorf("user %d, %q: %q, want %q", c.p.UserID, c.word, got, c.want)
		}
	}
}

func TestAWordIsHeldOnlyWholeByADocumentWithinReach(t *testing.T) {
	d := open(t)
	write(t, d, func(tx *sql.Tx) {
		addDoc(t, tx, 1, 1, 1, false, "Letter", "the globe")
		addDoc(t, tx, 2, 2, 2, false, "Sams", "a globex statement")
		addDoc(t, tx, 3, 2, 2, true, "Binned", "a kettle")
	})
	for _, c := range []struct {
		p    authz.Principal
		word string
		want bool
	}{
		{alex, "Globe", true},
		{sam, "globe", false}, // out of Sam's reach, and in Sam's only as a beginning
		{sam, "globex", true},
		{sam, "kettle", false}, // only in the Trash
		{sam, `glo"bex`, false},
	} {
		got, err := search.HoldsWord(ctx, d.R, c.p, c.word)
		if err != nil || got != c.want {
			t.Errorf("user %d, %q: %v %v, want %v", c.p.UserID, c.word, got, err, c.want)
		}
	}
}
