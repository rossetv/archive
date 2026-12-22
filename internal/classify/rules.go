package classify

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/rossetv/archive/internal/db"
)

//go:embed rules/*.md
var builtinFS embed.FS

// Rule is one classification rule.
type Rule struct {
	ID    string // stable: the file name for a built-in, "user-<n>" for a user rule
	Title string // built-in rules only
	Text  string
}

// RuleSet is the rules in force: built-ins that are on, then user rules in order.
type RuleSet struct {
	Builtin []Rule
	User    []Rule
}

// Builtins lists every built-in rule, sorted by id, for the settings screen.
func Builtins() []Rule {
	entries, err := fs.ReadDir(builtinFS, "rules")
	if err != nil {
		panic(err) // embedded files are fixed at build time
	}
	out := make([]Rule, 0, len(entries))
	for _, e := range entries {
		b, err := builtinFS.ReadFile("rules/" + e.Name())
		if err != nil {
			panic(err)
		}
		title, text, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
		out = append(out, Rule{
			ID:    strings.TrimSuffix(e.Name(), ".md"),
			Title: strings.TrimSpace(strings.TrimLeft(title, "# ")),
			Text:  strings.TrimSpace(text),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Load reads the active rule set. A built-in is on unless a row turns it off.
func Load(ctx context.Context, d *db.DB) (RuleSet, error) {
	var rs RuleSet
	off := map[string]bool{}
	rows, err := d.R.QueryContext(ctx, `SELECT id FROM builtin_rules WHERE enabled = 0`)
	if err != nil {
		return rs, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return rs, err
		}
		off[id] = true
	}
	if err := rows.Close(); err != nil {
		return rs, err
	}
	for _, r := range Builtins() {
		if !off[r.ID] {
			rs.Builtin = append(rs.Builtin, r)
		}
	}
	urows, err := d.R.QueryContext(ctx, `SELECT id, text FROM classification_rules WHERE enabled = 1 ORDER BY position, id`)
	if err != nil {
		return rs, err
	}
	defer func() { _ = urows.Close() }()
	for urows.Next() {
		var id int64
		var text string
		if err := urows.Scan(&id, &text); err != nil {
			return rs, err
		}
		if text = strings.TrimSpace(text); text != "" {
			rs.User = append(rs.User, Rule{ID: fmt.Sprintf("user-%d", id), Text: text})
		}
	}
	return rs, urows.Err()
}
