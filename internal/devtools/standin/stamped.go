//go:build dev

package main

import (
	"os"
	"path/filepath"
	"slices"
	"time"
)

// stampedPapers are for a test to upload, from samples: papers of one sender,
// stamped alike with a date that reads two ways, which the AI is unsure of.
var stampedPapers = []kept{
	stamped("parking-permit.pdf", "Parking permit"),
	stamped("library-card.pdf", "Library card"),
	stamped("garden-waste.pdf", "Garden waste collection"),
}

// plannedPapers are for a test to upload too, from samples: letters of the
// household's Stark Motors that print two numbers where its service plan does.
var plannedPapers = []kept{
	planned("stark-tyres.pdf", "Your tyre plan", "5530 7742", "SM-81336"),
	planned("stark-battery.pdf", "Your battery plan", "5530 1188", "SM-44019"),
}

// toUpload is every paper that writeStamped puts among the samples.
var toUpload = slices.Concat(stampedPapers, plannedPapers)

func planned(file, title, account, customer string) kept {
	return letter{file, "Stark Motors", title, "Letter", "Alex", day(2026, time.November, 25), []string{"car"}}.
		paper(0, "Account number: "+account, "Customer number: "+customer, "Your plan starts on 1 January.")
}

func stamped(file, title string) kept {
	const sender, date, why = "Example Parish Council", "12/04/2022", "Its date can be read two ways"
	return kept{file: file, lines: []string{sender, "1 Example Street", title, "Received " + date + " by post"},
		answer: unsure(filing(title, "2022-12-04", sender, "Letter", nil, ""), why,
			doubtAbout("date", why, date, alternative("2022-04-12", date)))}
}

func writeStamped(samples string) {
	for _, p := range toUpload {
		must(os.WriteFile(filepath.Join(samples, p.file), pagesPDF([][]string{p.lines}, nil, ""), 0o600))
	}
}
