//go:build dev

package main

import (
	"os"
	"path/filepath"
)

// stampedPapers are for a test to upload, from samples: papers of one sender,
// stamped alike with a date that reads two ways, which the AI is unsure of.
var stampedPapers = []kept{
	stamped("parking-permit.pdf", "Parking permit"),
	stamped("library-card.pdf", "Library card"),
	stamped("garden-waste.pdf", "Garden waste collection"),
}

func stamped(file, title string) kept {
	const sender, date, why = "Example Parish Council", "12/04/2022", "Its date can be read two ways"
	return kept{file: file, lines: []string{sender, "1 Example Street", title, "Received " + date + " by post"},
		answer: unsure(filing(title, "2022-12-04", sender, "Letter", nil, ""), why,
			doubtAbout("date", why, date, alternative("2022-04-12", date)))}
}

func writeStamped(samples string) {
	for _, p := range stampedPapers {
		must(os.WriteFile(filepath.Join(samples, p.file), pagesPDF([][]string{p.lines}, nil, ""), 0o600))
	}
}
