package money

import "testing"

func TestParseReadsAFigureAndItsCurrency(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		figure, currency string
		want             int64
		code             string
	}{
		{"1,234.56", "", 1234560, ""},
		{"1.234,56", "", 1234560, ""},
		{"1 234,56", "", 1234560, ""},
		{"1\u00a0234\u202f567.8", "", 1234567800, ""},
		{"132.08", "", 132080, ""},
		{"20,5", "", 20500, ""},
		{"1234", "", 1234000, ""},
		{"1,234", "", 1234000, ""},
		{"1.234", "", 1234000, ""},
		{"1,234,567", "", 1234567000, ""},
		{"1.234.567", "", 1234567000, ""},
		{"0,125", "", 125, ""},
		{"1234.567", "", 1234567, ""},
		{"£132.08", "", 132080, "GBP"},
		{"132,08 €", "", 132080, "EUR"},
		{"$ 5", "", 5000, "USD"},
		{"5¥", "", 5000, "JPY"},
		{"CHF 20.00", "", 20000, "CHF"},
		{"20.00CHF", "", 20000, "CHF"},
		{"£132.08 GBP", "", 132080, "GBP"},
		{"-£81.15", "", -81150, "GBP"},
		{"£-81.15", "", -81150, "GBP"},
		{"\u221281,15 EUR", "", -81150, "EUR"},
		{" 7.50 ", "£", 7500, "GBP"},
		{"7.50", "chf", 7500, "CHF"},
		{"$7.50", "AUD", 7500, "AUD"},
		{"$7.50", "MXP", 7500, "MXP"},
		{"¥750", "CNY", 750000, "CNY"},
		{"1.234", "KWD", 1234, "KWD"},
		{"1,234.500", "KWD", 1234500, "KWD"},
		// Swiss grouping, with either apostrophe.
		{"1'234.50", "CHF", 1234500, "CHF"},
		{"CHF 1\u2019234.50", "", 1234500, "CHF"},
		{"-1'234'567,8", "", -1234567800, ""},
		{"12\u2019000", "", 12000000, ""},
		// Currencies withdrawn from use.
		{"20,00 DEM", "", 20000, "DEM"},
		{"ANG 7.50", "", 7500, "ANG"},
		{"99", "HRK", 99000, "HRK"},
		{"12.50 LTL", "", 12500, "LTL"},
		{"ITL 1.500", "", 1500000, "ITL"},
		{"1 234,56 FRF", "", 1234560, "FRF"},
		{"1.234", "YDD", 1234, "YDD"},
		// A code beside the figure in small letters.
		{"84.20 eur", "", 84200, "EUR"},
		{"chf84.20", "", 84200, "CHF"},
		{"84.20 Eur", "EUR", 84200, "EUR"},
		// A round amount closed by a dash in place of its decimals.
		{"120.-", "", 120000, ""},
		{"50,-", "", 50000, ""},
		{"50,—", "", 50000, ""},
		{"CHF 120.–", "", 120000, "CHF"},
		{"120,– €", "", 120000, "EUR"},
		{"120.— CHF", "", 120000, "CHF"},
		{"120.-€", "", 120000, "EUR"},
		{"1'250.-", "CHF", 1250000, "CHF"},
		{"1.250,-", "", 1250000, ""},
		{"1,250.-", "", 1250000, ""},
		{"1 250,-", "", 1250000, ""},
		{"1.250,-", "KWD", 1250000, "KWD"},
		{"-120.-", "", -120000, ""},
		// A credit, by a closing minus or by brackets.
		{"50.00-", "", -50000, ""},
		{"50.00-", "EUR", -50000, "EUR"},
		{"50.00- EUR", "", -50000, "EUR"},
		{"€ 50,00 -", "", -50000, "EUR"},
		{"1.234-", "KWD", -1234, "KWD"},
		{"(50)", "", -50000, ""},
		{"-50", "", -50000, ""},
		{"1.250,50- €", "", -1250500, "EUR"},
		{"EUR 50.00\u2212", "", -50000, "EUR"},
		{"50.00 SEK-", "", -50000, "SEK"},
		{"€50.00-", "", -50000, "EUR"},
		{"-50.00 €", "", -50000, "EUR"},
		{"(50.00)", "", -50000, ""},
		{"($50.00)", "", -50000, "USD"},
		{"CHF (1'250.-)", "", -1250000, "CHF"},
		{"(50.00) NOK", "", -50000, "NOK"},
	} {
		got, code, err := Parse(c.figure, c.currency)
		if err != nil || got != c.want || code != c.code {
			t.Errorf("Parse(%q, %q) = %d %q %v, want %d %q", c.figure, c.currency, got, code, err, c.want, c.code)
		}
	}
}

func TestParseRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ figure, currency string }{
		{"", ""},
		{"  ", "GBP"},
		{"£", ""},
		{"abc", ""},
		{"12a4", ""},
		{"12 pounds", ""},
		{"ABC 12", ""},
		{"12", "pounds"},
		{"A$12", ""},
		{"1,234,56", ""},
		{"1.234.56", ""},
		{"1,234.567,8", ""},
		{"1.234,567.8", ""},
		{"12,34.56", ""},
		{"1,23,456", ""},
		{"1 234.567,8", ""},
		{"12 34", ""},
		{"1  234", ""},
		{"0.234.567", ""},
		{"1.2345", ""},
		{"12.", ""},
		{".50", ""},
		{"--5", ""},
		{"-£-5", ""},
		{"10-20", ""},
		{"12-34", ""},
		// A closing dash or bracket says one thing, once.
		{"-", ""},
		{".-", ""},
		{"(.-)", ""},
		{"()", ""},
		{"(50.00", ""},
		{"50.00)", ""},
		{"50.-.-", ""},
		{"50.00.-", ""},
		{"12,5.-", ""},
		{"1,250,-", ""},
		{"1.250.-", ""},
		{"120.--", ""},
		{"120.- -", ""},
		{"50.00--", ""},
		{"-50.00-", ""},
		// A dash with the currency right after it may mean a round amount.
		{"50-€", ""},
		{"100-€", ""},
		{"50.00-EUR", ""},
		{"50.00\u2212$", ""},
		// Nor does a dash on a figure without decimals say credit for certain.
		{"50-", ""},
		{"50-", "EUR"},
		{"100-", "EUR"},
		{"50\u2212", "EUR"},
		{"€50-", ""},
		{"EUR 50-", ""},
		{"50 - €", ""},
		{"50- EUR", ""},
		{"1.250- €", ""},
		{"1'250-", "CHF"},
		{"-(50.00)", ""},
		{"(-50.00)", ""},
		{"(50.00)-", ""},
		{"((50.00))", ""},
		{"12.00 13.00", ""},
		{"£12", "EUR"},
		{"€12 GBP", ""},
		{"$12", "GBP"},
		{"1234567890123", ""},
		// Three decimals are usual in dinars, so this could be either figure.
		{"1,234", "KWD"},
		{"1,234", "YDD"},
		// An apostrophe groups three digits and does nothing else.
		{"12'34", ""},
		{"1'2345", ""},
		{"1234'567", ""},
		{"1''234", ""},
		{"'234", ""},
		{"1'", ""},
		{"0'234", ""},
		{"12.3'4", ""},
		{"1'234 567", ""},
		{"1'234,567.00", ""},
		{"1.234'567", ""},
		{"84.20 eur", "CHF"},
	} {
		if got, code, err := Parse(c.figure, c.currency); err == nil {
			t.Errorf("Parse(%q, %q) = %d %q, want an error", c.figure, c.currency, got, code)
		}
	}
}

func TestFormatWritesWhatParseReadsBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		figure int64
		code   string
		want   string
	}{
		{132080, "GBP", "£132.08"},
		{1234567890, "EUR", "€1,234,567.89"},
		{5000, "USD", "$5.00"},
		{1000000, "JPY", "¥1,000.00"},
		{20000, "CHF", "CHF 20.00"},
		{-81150, "GBP", "-£81.15"},
		{-500, "CHF", "-CHF 0.50"},
		{1234, "KWD", "KWD 1.234"},
		{125, "", "0.125"},
		{100000, "", "100.00"},
		{0, "", "0.00"},
	} {
		if got := Format(c.figure, c.code); got != c.want {
			t.Errorf("Format(%d, %q) = %q, want %q", c.figure, c.code, got, c.want)
		}
		figure, code, err := Parse(c.want, "")
		if err != nil || figure != c.figure || code != c.code {
			t.Errorf("Parse(%q) = %d %q %v, want %d %q", c.want, figure, code, err, c.figure, c.code)
		}
	}
}
