package attributes

import (
	"embed"
	"strings"
)

//go:embed rules/*.md
var rules embed.FS

// Ready lists the attributes that come ready-made, as a new archive has them and
// in their order. None of them has an ID: that is the database's.
func Ready() Set {
	set := Set{
		{Builtin: "sender", Name: "Sender", Kind: One, Line: "Who it is from, such as Acme Energy", Enabled: true, Ask: true},
		{Builtin: "type", Name: "Type", Kind: One, Line: "What it is, such as a bill, a letter or a contract", Enabled: true, Ask: true},
		{Builtin: "person", Name: "People", Kind: Several, Line: "Who it is about, such as Alex or Sam", Enabled: true, Ask: true},
		{Builtin: "tag", Name: "Tags", Kind: Several, Line: "Subjects to browse by, such as utilities or tax", Enabled: true},
		{Builtin: "note", Name: "Note", Kind: Text, Line: "A line on what matters in it", Enabled: true},
		// The spaces of the example do not break.
		{Builtin: "account", Name: "Account", Kind: ID, Line: "Your number or ID with a provider, such as Acme\u00a0Energy\u00a0·\u00a01234\u00a05678", Ask: true},
		{Builtin: "amount", Name: "Amount", Kind: Amount, Line: "What it comes to, such as €84.20", OnRows: true},
		{Builtin: "due", Name: "Due", Kind: Date, Line: "When to pay or answer by"},
		{Builtin: "expires", Name: "Expires", Kind: Date, Line: "When it runs out, such as a passport or a warranty"},
		{Builtin: "about", Name: "About", Kind: One, Line: "The thing it concerns, such as the car or the flat"},
		{Builtin: "number", Name: "Number", Kind: Text, Line: "The document’s own number, such as an invoice number"},
		{Builtin: "origin", Name: "Origin", Kind: One, Line: "Digital-born, or scanned from paper"},
	}
	for i := range set {
		a := &set[i]
		a.Key, a.Position, a.Everywhere = a.Builtin, i+1, true
		text, err := rules.ReadFile("rules/" + a.Builtin + ".md")
		if err != nil {
			panic(err) // embedded files are fixed at build time
		}
		a.Rule = strings.TrimSpace(string(text))
	}
	return set
}
