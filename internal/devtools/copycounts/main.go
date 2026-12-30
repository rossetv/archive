//go:build dev

// Command copycounts measures, on a backup, which papers would be taken for
// second scans of each other. It opens the database so that nothing can change
// it, and prints ids and numbers alone: no text, title, name, file name or hash.
//
//	copycounts -db <archive.db> -files <files folder>
package main

import (
	"cmp"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/samepaper"
	"github.com/rossetv/archive/internal/stamps"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

const nearest = 5

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run keeps every error to a fixed sentence: an error from the database or a
// file may quote what must not be printed.
func run(args []string, out, errs io.Writer) int {
	flags := flag.NewFlagSet("copycounts", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dbPath := flags.String("db", "", "")
	root := flags.String("files", "", "")
	if flags.Parse(args) != nil || *dbPath == "" || *root == "" || flags.NArg() > 0 {
		_, _ = fmt.Fprintln(errs, "usage: copycounts -db <archive.db> -files <files folder>")
		return 2
	}
	papers, err := load(*dbPath)
	if err != nil {
		_, _ = fmt.Fprintln(errs, "cannot read the database")
		return 1
	}
	report(out, papers, files.New(*root))
	return 0
}

type paper struct {
	id        int64
	mime, sha string
	pages     []string
}

// load reads the papers out of the Trash, oldest first. It asks for nothing a
// database from before the check lacks.
func load(path string) (papers []*paper, err error) {
	// db.Open would create a missing file and change its mode.
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	esc := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
	d, err := sql.Open("sqlite", "file:"+esc+"?mode=ro&immutable=1")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, d.Close()) }()

	rows, err := d.Query(`SELECT id, mime, sha256 FROM documents WHERE trashed_at IS NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	byID := map[int64]*paper{}
	for rows.Next() {
		p := &paper{}
		if err := rows.Scan(&p.id, &p.mime, &p.sha); err != nil {
			return nil, err
		}
		papers = append(papers, p)
		byID[p.id] = p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	texts, err := d.Query(`SELECT document_id, page, text FROM pages ORDER BY document_id, page`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = texts.Close() }()
	for texts.Next() {
		var id int64
		var page int
		var text string
		if err := texts.Scan(&id, &page, &text); err != nil {
			return nil, err
		}
		p := byID[id]
		if p == nil {
			continue
		}
		for len(p.pages) < page-1 {
			p.pages = append(p.pages, "")
		}
		p.pages = append(p.pages, text)
	}
	return papers, texts.Err()
}

type pair struct {
	older, newer  int64
	runs, numbers float64
}

func report(out io.Writer, papers []*paper, store *files.Store) {
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }

	pdfs, without := 0, 0
	hashes := map[string][]int64{}
	var order []string
	for _, p := range papers {
		if p.mime != "application/pdf" {
			continue
		}
		pdfs++
		sum := hashOf(store, p.sha)
		if sum == stamps.None {
			without++
			continue
		}
		if len(hashes[sum]) == 0 {
			order = append(order, sum)
		}
		hashes[sum] = append(hashes[sum], p.id)
	}
	say("papers: %d", len(papers))
	say("pdfs: %d", pdfs)

	// One print each, as the check stores them: none for a text too short.
	prints := make([][]byte, len(papers))
	for i, p := range papers {
		prints[i], _ = samepaper.PrintOf(p.pages)
	}

	near := 0
	var refused []pair
	for i, a := range papers {
		for j := i + 1; j < len(papers); j++ {
			b := papers[j]
			// The check reads the full texts of near pairs alone.
			if !samepaper.Near(prints[j], prints[i]) {
				continue
			}
			near++
			// The newer paper first, as the check compares them.
			p := pair{older: a.id, newer: b.id}
			p.runs, p.numbers = samepaper.Shares(b.pages, a.pages)
			if same, digits := samepaper.Same(b.pages, a.pages); same {
				say("same: %d/%d runs %.3f numbers %.3f differing digits %d", p.older, p.newer, p.runs, p.numbers, len(digits))
			} else {
				refused = append(refused, p)
				slices.SortStableFunc(refused, func(x, y pair) int {
					return cmp.Or(cmp.Compare(y.runs, x.runs), cmp.Compare(y.numbers, x.numbers))
				})
				refused = refused[:min(len(refused), nearest)]
			}
		}
	}
	say("near pairs: %d", near)
	for _, p := range refused {
		say("refused: %d/%d runs %.3f numbers %.3f", p.older, p.newer, p.runs, p.numbers)
	}

	for _, sum := range order {
		if ids := hashes[sum]; len(ids) > 1 {
			slices.Sort(ids)
			say("equal second hash: %s", strings.Trim(strings.ReplaceAll(fmt.Sprint(ids), " ", "/"), "[]"))
		}
	}
	say("pdfs without a second hash: %d", without)
}

// hashOf is None also for a file that cannot be read.
func hashOf(store *files.Store, sha string) string {
	f, err := store.Open(sha)
	if err != nil {
		return stamps.None
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return stamps.None
	}
	sum, err := stamps.Hash(f, info.Size())
	if err != nil {
		return stamps.None
	}
	return sum
}
