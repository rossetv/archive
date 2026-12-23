package classify

import (
	"context"
	"embed"
	"io/fs"
	"strings"

	"github.com/rossetv/archive/internal/db"
)

//go:embed rules/*.md
var defaultFS embed.FS

// Defaults lists the rules the app ships with as "Title: text", sorted by file name.
func Defaults() []string {
	entries, err := fs.ReadDir(defaultFS, "rules") // sorted by name
	if err != nil {
		panic(err) // embedded files are fixed at build time
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		b, err := defaultFS.ReadFile("rules/" + e.Name())
		if err != nil {
			panic(err)
		}
		title, text, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
		out = append(out, strings.TrimSpace(strings.TrimLeft(title, "# "))+": "+strings.TrimSpace(text))
	}
	return out
}

// Load reads the rules in their order.
func Load(ctx context.Context, d *db.DB) ([]string, error) {
	rows, err := d.R.QueryContext(ctx, `SELECT text FROM classification_rules ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, rows.Err()
}
