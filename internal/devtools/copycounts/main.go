//go:build dev

// Command copycounts measures, on a backup, which papers would be taken for
// second scans of each other. It opens the database so that nothing can change
// it, and prints ids and numbers alone: no text, title, name, file name or hash.
//
//	copycounts -db <archive.db> -files <files folder>
//
// With -choices it replays, on every answered question of which of two scans to
// keep, what Archive would now keep by itself. -looks <file>, a JSON object of
// pair id to api.CopyLook, replaces the stored looks.
//
//	copycounts -db <archive.db> -files <files folder> -choices [-looks <file>]
package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/copylook"
	"github.com/rossetv/archive/internal/files"
	"github.com/rossetv/archive/internal/imaging"
	"github.com/rossetv/archive/internal/pdf"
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
	choices := flags.Bool("choices", false, "")
	looksPath := flags.String("looks", "", "")
	if flags.Parse(args) != nil || *dbPath == "" || *root == "" || flags.NArg() > 0 || *looksPath != "" && !*choices {
		_, _ = fmt.Fprintln(errs, "usage: copycounts -db <archive.db> -files <files folder> [-choices [-looks <file>]]")
		return 2
	}
	var looks map[int64]api.CopyLook
	if *looksPath != "" {
		data, err := os.ReadFile(*looksPath)
		if err == nil {
			err = json.Unmarshal(data, &looks)
		}
		if err != nil {
			_, _ = fmt.Fprintln(errs, "cannot read the looks")
			return 1
		}
	}
	if err := read(out, *dbPath, files.New(*root), *choices, looks); err != nil {
		_, _ = fmt.Fprintln(errs, "cannot read the database")
		return 1
	}
	return 0
}

func read(out io.Writer, path string, store *files.Store, choices bool, looks map[int64]api.CopyLook) (err error) {
	// db.Open would create a missing file and change its mode.
	if _, err := os.Stat(path); err != nil {
		return err
	}
	esc := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
	d, err := sql.Open("sqlite", "file:"+esc+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()

	papers, err := load(d, choices)
	if err != nil {
		return err
	}
	if choices {
		return replay(out, d, papers, store, looks)
	}
	report(out, papers, store)
	return nil
}

type paper struct {
	id        int64
	mime, sha string
	created   int64
	pages     []string
}

// load reads the papers, oldest first, those in the Trash only if trashed. It
// asks for nothing a database from before the check lacks.
func load(d *sql.DB, trashed bool) (papers []*paper, err error) {
	rows, err := d.Query(`SELECT id, mime, sha256, created_at FROM documents WHERE ? OR trashed_at IS NULL ORDER BY created_at, id`, trashed)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	byID := map[int64]*paper{}
	for rows.Next() {
		p := &paper{}
		if err := rows.Scan(&p.id, &p.mime, &p.sha, &p.created); err != nil {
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

// answered is a pair a person has said which scan to keep of.
type answered struct {
	id, older, newer, at int64
	answer, look, undo   string
}

// dropped is the paper the answer put in the Trash, 0 where both were kept.
func (a answered) dropped() int64 {
	switch a.answer {
	case "new":
		return a.older
	case "old":
		return a.newer
	}
	return 0
}

func replay(out io.Writer, d *sql.DB, papers []*paper, store *files.Store, looks map[int64]api.CopyLook) error {
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }
	byID := map[int64]*paper{}
	for _, p := range papers {
		byID[p.id] = p
	}
	pairs, err := answers(d, byID)
	if err != nil {
		return err
	}
	held, err := column(d, `SELECT id, '' FROM documents WHERE held = 1`)
	if err != nil {
		return err
	}
	locked, err := column(d, `SELECT document_id, locked_sha FROM unlocked_papers`)
	if err != nil {
		return err
	}

	heavy := imaging.NewHeavy()
	engine := pdf.New(pdf.WithHeavy(heavy))
	defer func() { _ = engine.Close() }()
	looker := copylook.Looker{PDF: engine, Heavy: heavy}

	// hashes are all a file of the paper is known by.
	hashes := func(id int64) []string {
		out := []string{byID[id].sha}
		if sum := hashOf(store, byID[id].sha); sum != stamps.None {
			out = append(out, sum)
		}
		if sha, ok := locked[id]; ok {
			out = append(out, sha)
		}
		return out
	}
	droppedBefore := func(a answered) bool {
		mine := a.dropped()
		if mine == 0 {
			return false
		}
		return slices.ContainsFunc(pairs, func(e answered) bool {
			theirs := e.dropped()
			return theirs != 0 && theirs != mine && e.at <= byID[mine].created &&
				slices.ContainsFunc(hashes(theirs), func(h string) bool { return slices.Contains(hashes(mine), h) })
		})
	}

	if looks == nil {
		say("the stored looks do not say whether the AI is certain: taken as yes")
	}
	refused, asWanted, otherwise, asked := 0, 0, 0, 0
	for _, a := range pairs {
		if droppedBefore(a) {
			refused++
			say("pair %d answered %s: refused, that file was dropped before", a.id, a.answer)
			continue
		}
		older, newer := byID[a.older], byID[a.newer]
		keep, why := "", "there is no look"
		look, ok := looks[a.id]
		if looks == nil {
			ok = json.Unmarshal([]byte(a.look), &look) == nil
			look.Certain = true
			if ok {
				why = measureAgain(looker, store, &look, newer, older)
				ok = why == ""
			}
		} else if ok && (len(look.New.Later) < look.New.Pages-1 || len(look.Old.Later) < look.Old.Pages-1) {
			// A saved look may tell of the first pages alone.
			why = measureAgain(looker, store, &look, newer, older)
			ok = why == ""
		}
		if ok {
			same, digits := samepaper.Same(newer.pages, older.pages)
			if looks == nil {
				// A look made now would see this much.
				look.Whole = copylook.ShowsEveryPage(look.New.Pages, look.Old.Pages, len(digits))
			}
			before := a.heldBefore(held)
			newFiled, oldFiled := !before[a.newer], !before[a.older]
			keep = copylook.Choose(look, same, len(digits), newFiled, oldFiled)
			if keep == "" {
				why = whyAsked(look, same, len(digits), newFiled, oldFiled)
			}
		}
		switch keep {
		case "":
			asked++
			say("pair %d answered %s: would ask, %s", a.id, a.answer, why)
			continue
		case a.answer:
			asWanted++
		default:
			otherwise++
		}
		say("pair %d answered %s: would keep %s", a.id, a.answer, keep)
	}
	say("answered pairs: %d", len(pairs))
	say("refused: %d", refused)
	say("kept as answered: %d", asWanted)
	say("kept otherwise: %d", otherwise)
	say("asked: %d", asked)
	return nil
}

// answers are the answered pairs whose two papers are still there, by id.
func answers(d *sql.DB, byID map[int64]*paper) ([]answered, error) {
	rows, err := d.Query(`SELECT id, old_id, new_id, COALESCE(answered_at, 0), answer, COALESCE(look, ''), COALESCE(undo, '')
		FROM copy_pairs WHERE state = 'answered' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []answered
	for rows.Next() {
		var a answered
		if err := rows.Scan(&a.id, &a.older, &a.newer, &a.at, &a.answer, &a.look, &a.undo); err != nil {
			return nil, err
		}
		if byID[a.older] != nil && byID[a.newer] != nil {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

// column reads rows of a paper's id and a text.
func column(d *sql.DB, query string) (map[int64]string, error) {
	rows, err := d.Query(query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, err
		}
		out[id] = text
	}
	return out, rows.Err()
}

// heldBefore tells which of the two papers waited unfiled before the answer.
// An answer that was since changed by hand recorded nothing: then it is as now.
func (a answered) heldBefore(now map[int64]string) map[int64]bool {
	out := map[int64]bool{}
	for _, id := range []int64{a.older, a.newer} {
		_, out[id] = now[id]
	}
	var undo struct {
		Docs []struct {
			Doc    int64 `json:"doc"`
			Before struct {
				Held bool `json:"held"`
			} `json:"before"`
		} `json:"docs"`
	}
	if json.Unmarshal([]byte(a.undo), &undo) == nil {
		for _, d := range undo.Docs {
			out[d.Doc] = d.Before.Held
		}
	}
	return out
}

// measureAgain puts what the files show now into a stored look, and gives why the
// person must be asked where that cannot stand beside what the AI was told.
func measureAgain(looker copylook.Looker, store *files.Store, look *api.CopyLook, newer, older *paper) (why string) {
	scan := func(p *paper) copylook.Scan {
		// A name that is no file's gives an empty path, which cannot be measured.
		path, _ := store.Path(p.sha)
		kind, _ := imaging.KindOfMIME(p.mime)
		return copylook.Scan{Path: path, Kind: kind}
	}
	x, y, err := looker.Measure(context.Background(), scan(newer), scan(older))
	if err != nil {
		return "a file cannot be measured"
	}
	if x.DPI != look.New.DPI || y.DPI != look.Old.DPI {
		return "the resolution now measured differs from the stored one"
	}
	for _, side := range []struct {
		into *api.CopySeen
		from api.CopySeen
	}{{&look.New, x}, {&look.Old, y}} {
		side.into.Pages, side.into.Pixels, side.into.Typed, side.into.Later = side.from.Pages, side.from.Pixels, side.from.Typed, side.from.Later
	}
	return ""
}

// whyAsked words the first thing that keeps Choose from choosing.
func whyAsked(l api.CopyLook, same bool, digits int, newFiled, oldFiled bool) string {
	keep := l.New
	if l.Better == "old" || l.Better == "same" && (oldFiled || !newFiled) {
		keep = l.Old
	}
	switch {
	case !l.Judged:
		return "the AI gave no verdict"
	case l.Other:
		return "the AI takes them for different documents"
	case !l.Certain:
		return "the AI is not certain"
	case !same:
		return "the texts differ"
	case digits != 0:
		return "a number differs"
	case l.New.Pages != l.Old.Pages:
		return "different page counts"
	case !l.Whole:
		return "the AI was not shown every page"
	case l.Better != "new" && l.Better != "old" && l.Better != "same":
		return "neither scan is judged the better"
	case keep.Cut != "":
		return "the scan to keep is cut off"
	}
	return "the scan to keep lacks something or is much smaller"
}
