package search

import "strings"

// smallWords are the articles, prepositions and conjunctions that almost any
// paper holds, so that finding one in a title says nothing of what the paper is
// about. Words that also name a thing in another language ("car", "van",
// "war", "us") are left out.
//
//nolint:misspell // words of other languages
var smallWords = func() map[string]bool {
	m := map[string]bool{}
	for _, list := range []string{
		// English
		`a an and are as at be but by for from her his i in is it its my of on or our s that the their this to was we with your`,
		// German
		`am an auf aus bei das dem den der des die ein eine einem einen einer eines für im in ist mit oder und über von vom zu zum zur`,
		// French
		`à au aux avec d dans de des du en est et l la le les ou par pour sur un une`,
		// Spanish
		`a al con de del e el en la las los o para por un una unas unos y`,
		// Italian
		`a al alla con d da dal dei degli del della delle dello di e ed gli i il in l la le lo nel nella o per su un una uno`,
		// Portuguese
		`a ao as com da das de do dos e em na no o os ou para por um uma`,
		// Dutch
		`aan bij de een en het in met of op te uit voor`,
	} {
		for _, w := range strings.Fields(list) {
			m[w] = true
		}
	}
	return m
}()

func small(w string) bool { return smallWords[strings.ToLower(w)] }
