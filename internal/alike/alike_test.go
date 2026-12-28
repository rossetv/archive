package alike

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestStemTakesOnlyTheDateOut(t *testing.T) {
	for _, c := range []struct{ title, stem string }{
		{"Electricity bill for March 2025", "electricity bill"},
		{"Electricity bill, January to March 2025", "electricity bill"},
		{"Electricity bill Jan–Mar 2025", "electricity bill"},
		{"Electricity bill March 2025 - April 2025", "electricity bill"},
		{"Statement 2025", "statement"},
		{"Statement 1999", "statement"},
		{"Water bill 2025/26", "water bill"},
		{"Water bill 2025-2026", "water bill"},
		{"Payslip 2025-03-01", "payslip"},
		{"Payslip 2025-03", "payslip"},
		{"Payslip 01.03.2025", "payslip"},
		{"Payslip 01/03/2025", "payslip"},
		{"Payslip 15th March", "payslip"},
		{"Payslip March 15, 2025", "payslip"},
		{"Payslip 2025 March", "payslip"},
		{"Water bill Q3 2026", "water bill"},
		{"Water bill 2026 Q3", "water bill"},
		{"Water bill 3rd quarter 2026", "water bill"},
		{"Payslip week 12 2026", "payslip"},
		{"Stromrechnung für März 2025", "stromrechnung"},
		{"Stromrechnung vom 1. Januar bis 31. März 2025", "stromrechnung"},
		{"Facture d'électricité d'août 2025", "facture d'electricite"},
		{"Facture du 1er avril au 30 juin 2026", "facture"},
		{"Factura de luz de enero a marzo de 2026", "factura de luz"},
		{"Bolletta luce da gennaio a marzo 2026", "bolletta luce"},
		{"Fatura da água de abril de 2025", "fatura da agua"},
		{"Energierekening januari t/m maart 2026", "energierekening"},
		{"Electricity bill March", "electricity bill"},
		{"Electricity bill April", "electricity bill"},
		{"(March 2025) Electricity bill.", "electricity bill"},

		{"Mai Nguyen", "mai nguyen"},
		{"Registration Mai Nguyen", "registration mai nguyen"},
		{"May", "may"},
		{"Letter to May", "letter to may"},
		{"Birthday card for June", "birthday card for june"},
		{"Invoice 1042", "invoice 1042"},
		{"Invoice 2041", "invoice 2041"},
		{"Invoice no. 2042", "invoice no. 2042"},
		{"Invoice #2043", "invoice #2043"},
		{"Water bill Nr. 5 January 2025", "water bill nr. 5"},
		{"Broadband invoice 15 March 2025", "broadband invoice"},
		{"Rechnung Nr. 2044", "rechnung nr. 2044"},
		{"Receipt 2041", "receipt 2041"},
		{"Ticket 1987", "ticket 1987"},
		{"Claim 2050", "claim 2050"},
		{"Order confirmation 2041", "order confirmation 2041"},
		{"Quittung 2041", "quittung 2041"},
		{"Auftragsbestätigung 2041", "auftragsbestatigung 2041"},
		{"Kundennummer 2041", "kundennummer 2041"},
		{"Reçu 2041", "recu 2041"},
		{"Dossier 2041", "dossier 2041"},
		{"Expediente 2041", "expediente 2041"},
		{"Ricevuta 2041", "ricevuta 2041"},
		{"Processo 2041", "processo 2041"},
		{"Kwitantie 2041", "kwitantie 2041"},
		{"Statement 3/2025", "statement"},
		{"Statement 3.2025", "statement"},
		{"Statement 03-2025", "statement"},
		{"Statement 3-2025", "statement"},
		{"Payslip 01-03-2025", "payslip"},
		{"Rechnung 3/2025", "rechnung 3"},
		{"Invoice 12-2025", "invoice 12"},
		{"Price 2,025.50", "price 2,025.50"},
		{"Form 1040 guide", "form 1040 guide"},
		{"Plan A 2025", "plan a"},
		{"Flat 3 report", "flat 3 report"},
		{"Invoice 12 - March 2025", "invoice 12"},
		{"March 2025", ""},
		{"", ""},
	} {
		if got := Stem(c.title); got != c.stem {
			t.Errorf("Stem(%q) = %q, want %q", c.title, got, c.stem)
		}
	}
}

func TestNameKeepsTheLetters(t *testing.T) {
	for title, name := range map[string]string{
		"Electricity bill for March 2025": "Electricity bill",
		"Facture d'électricité mars 2025": "Facture d'électricité",
		"2026-07 Electricity bill":        "Electricity bill",
		"January 2027":                    "January 2027",
	} {
		if got := Name(title); got != name {
			t.Errorf("Name(%q) = %q, want %q", title, got, name)
		}
	}
}

// Made-up titles as the classifier writes them: no pile holds two things, at
// least nine in ten of the regular post is in its pile, and a stem is its own.
func TestPilesOfRealisticTitles(t *testing.T) {
	f, err := os.Open("testdata/titles.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	type paper struct{ block, pile, title string }
	var papers []paper
	block := ""
	for s := bufio.NewScanner(f); s.Scan(); {
		line := s.Text()
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "@ "):
			block = line[2:]
		default:
			pile, title, ok := strings.Cut(line, " | ")
			if !ok {
				t.Fatalf("bad line %q", line)
			}
			papers = append(papers, paper{block, pile, title})
		}
	}
	if len(papers) < 300 {
		t.Fatalf("%d titles", len(papers))
	}

	stems := map[[2]string][]paper{}
	for _, p := range papers {
		stem := Stem(p.title)
		if again := Stem(stem); again != stem {
			t.Errorf("Stem(%q) = %q, whose stem is %q", p.title, stem, again)
		}
		if stem != "" {
			stems[[2]string{p.block, stem}] = append(stems[[2]string{p.block, stem}], p)
		}
	}
	in := map[[2]string]int{} // the most of a pile that stand together
	for key, group := range stems {
		if len(group) < 3 {
			continue
		}
		for _, p := range group {
			if p.pile == "-" || p.pile != group[0].pile {
				t.Errorf("%s: pile %q holds %q and %q", key[0], key[1], group[0].title, p.title)
			}
		}
		of := [2]string{key[0], group[0].pile}
		in[of] = max(in[of], len(group))
	}
	regular, piled := 0, 0
	size := map[[2]string]int{}
	for _, p := range papers {
		if p.pile != "-" {
			size[[2]string{p.block, p.pile}]++
		}
	}
	var outside []string
	for of, n := range size {
		if n < 3 {
			continue
		}
		regular += n
		piled += in[of]
	}
	for _, p := range papers {
		of := [2]string{p.block, p.pile}
		if group := stems[[2]string{p.block, Stem(p.title)}]; size[of] >= 3 && (len(group) < 3 || len(group) != in[of]) {
			outside = append(outside, p.title+" -> "+Stem(p.title))
		}
	}
	slices.Sort(outside)
	t.Logf("%d titles, %d of regular post, %d in their pile; outside:\n%s", len(papers), regular, piled, strings.Join(outside, "\n"))
	if 10*piled < 9*regular {
		t.Errorf("%d of %d regular post in its pile", piled, regular)
	}
}

// A key in a link is stemmed again, so a stem has to be its own.
func FuzzStem(f *testing.F) {
	for _, s := range []string{"Electricity bill for March 2025", "a - 2025 (Q3) March", "Straße 1. März, 2025/26", "İ 5 may 2025"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, title string) {
		stem := Stem(title)
		if again := Stem(stem); again != stem {
			t.Errorf("Stem(%q) = %q, whose stem is %q", title, stem, again)
		}
	})
}
