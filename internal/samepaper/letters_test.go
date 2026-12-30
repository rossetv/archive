package samepaper

import (
	"strings"
	"testing"
)

func TestALetterAfterANumberMayBeADigitOrALetter(t *testing.T) {
	// So short that two words read otherwise make it another paper.
	short := strings.Join(strings.Fields(letter)[:45], " ")
	for _, pair := range [][2]string{
		{"1000 l", "1000l"},
		{"1 000 l", "1 000l"},
		{"45.20 l", "45.20l"},
		{"12º Esq", "12o Esq"},
		{"artigo 41.º", "artigo 41.o"},
		{"90°", "90o"},
		{"212.40 |", "212.40I"},
		{"01/03/2024 |", "01/03/2024I"},
		{"38 S", "38S"},
		{"325000", "32500O"},
		{"12 500", "12 50O"},
		{"2 25 l", "2 25l"},
		{"45.0", "45.O"},
		{"01/10", "01/1O"},
		// One of each in a paper.
		{"1000 l of 32501", "1000l of 325O1"},
		{"12º Esq or 14º Dto", "12o Esq or 14o Dto"},
	} {
		a, b := edit(t, short, "88213", pair[0]), edit(t, short, "88213", pair[1])
		for _, p := range [][2]string{{a, b}, {b, a}} {
			if ok, digits := Same([]string{p[0]}, []string{p[1]}); !ok || digits != nil {
				t.Errorf("%s and %s: same %v, digits %v", pair[0], pair[1], ok, digits)
			}
		}
	}
}

func TestALetterAfterANumberHidesNoOtherNumber(t *testing.T) {
	for _, pair := range [][2]string{
		{"01/O3/2024", "01/O4/2024"},
		{"01/03/2024I", "01/04/2024I"},
		{"01/1O", "01/1l"},
		{"1/1", "1/1l"},
		{"2024030l", "2024040l"},
		{"March 202O", "March 202l"},
		{"March 203O", "March 2020"},
		{"12o de março", "13o de março"},
		{"12º Esq", "120 Esq"},
		{"32500O", "32700l"},
		{"1000l", "2500 l"},
		{"212.40I", "219.60 |"},
	} {
		a, b := edit(t, letter, "40517", pair[0]), edit(t, letter, "40517", pair[1])
		if same(a, b) || same(b, a) {
			t.Errorf("%s and %s taken for one", pair[0], pair[1])
		}
	}
}

func TestADigitReadAsTheLetterAtTheEndIsShownToBeLookedAt(t *testing.T) {
	for _, pair := range [][2]string{{"32500O", "32500l"}, {"4051l", "40517"}, {"1080l", "1000 l"}} {
		a, b := edit(t, letter, "40517", pair[0]), edit(t, letter, "40517", pair[1])
		if ok, digits := Same([]string{a}, []string{b}); !ok || len(digits) != 1 {
			t.Errorf("%s and %s: same %v, digits %v", pair[0], pair[1], ok, digits)
		}
	}
}
