//go:build dev

package main

// The Trash the -trash flag makes, to look at the Trash page with. With
// -household its papers are filed and then thrown away; with -many, papers
// already there are.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"slices"
	"strings"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
)

// trashDays is how long a paper stays in the Trash.
const trashDays = int(limits.TrashRetention / (24 * time.Hour))

// binned is a paper as the Trash holds it: who threw it away, whether through
// Claude, and how many days it has left (which dates it even where Claude's
// papers show none).
type binned struct {
	title, date, sender, kind string
	col                       int
	by                        string
	claude                    bool
	left                      int
	photo                     bool
}

// trashDrawn are the eleven of the design, newest first.
var trashDrawn = []binned{
	{"Car service receipt Jan 2023", "2023-01-03", "Stark Motors", "Receipt", car, "alex", false, 30, false},
	{"Boiler service record Mar 2023", "2023-03-18", "O’Example Plumbing", "Certificate", home, "alex", false, 30, false},
	{"Notice of tax code Feb 2023", "2023-02-09", "Wayne Tax Office", "Notice", home, "alex", false, 30, false},
	{"Car insurance quote Nov 2026", "2026-11-21", "Initech Insurance", "Insurance", car, "sam", true, 29, false},
	{"Mobile invoice Nov 2026", "2026-11-07", "Hooli Mobile", "Invoice", home, "alex", true, 29, false},
	{"Appointment letter Nov 2022", "2022-11-27", "Example Clinic", "Letter", medical, "sam", false, 24, false},
	{"Under-12s fixtures 17 Nov 2026", "2026-11-17", "Example School", "Letter", school, "sam", false, 22, false},
	{"scan0133.pdf", "", "", "", home, "robin", false, 16, false},
	{"The plot in June", "2026-06-14", "", "Photo", allotment, "robin", false, 10, true},
	{"Home insurance renewal Aug 2022", "2022-08-01", "Initech Insurance", "Insurance", home, "alex", false, 5, false},
	{"Mobile phone invoice Oct 2022", "2022-10-21", "Hooli Mobile", "Invoice", home, "alex", false, 2, false},
}

// trashPlan is what -trash n holds: the drawn papers, or some of them, and past
// eleven copies of them spread over the thirty days.
func trashPlan(n int) []binned {
	if n <= 0 {
		return nil
	}
	out := slices.Clone(trashDrawn)
	switch {
	case n == 8: // all thrown away today, by Alex
		out = slices.DeleteFunc(out, func(b binned) bool { return b.claude })[:8]
		for i := range out {
			out[i].by, out[i].left = "alex", trashDays
		}
	case n < len(trashDrawn):
		out = out[5:min(5+n, len(trashDrawn))]
	}
	for i := len(out); i < n; i++ {
		b := trashDrawn[(i*7)%len(trashDrawn)]
		b.claude, b.left = false, trashDays-(i*13+i>>5)%trashDays
		out = append(out, b)
	}
	return out
}

func (o options) trashFlags() error {
	switch {
	case o.trash < 0:
		return errors.New("-trash takes a number of papers")
	case o.trash > 0 && !o.household && o.many == 0:
		return errors.New("-trash goes with -household or -many")
	case o.many > 0 && o.trash > o.many:
		return errors.New("-trash takes no more papers than -many makes")
	}
	return nil
}

// plotPhoto is a picture of an allotment bed; n makes each copy's its own.
func plotPhoto(n int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 1200, 900))
	paint := func(x0, y0, x1, y1 int, r, g, b uint8) {
		draw.Draw(img, image.Rect(x0, y0, x1, y1), image.NewUniform(color.RGBA{r, g, b, 255}), image.Point{}, draw.Src)
	}
	paint(0, 0, 1200, 260, 168, 196, 214)
	paint(0, 260, 1200, 900, 98, 122, 64)
	for bed := range 4 {
		x := 90 + bed*270
		paint(x, 340, x+210, 840, 104, 76, 52)
		for plant := range 7 {
			y := 370 + plant*66
			paint(x+35, y, x+85, y+38, 118, 158, 72)
			paint(x+125, y+10, x+175, y+44, 86, 134, 66)
		}
	}
	paint(1130, 20, 1150, 40+n%200, 240, 232, 200)
	return toJPEG(img)
}

// throwAway puts n papers in the Trash as the people who did it, each as long
// ago as its days left say.
func (l *library) throwAway(ctx context.Context, o options, ids map[string]int64) {
	plan := trashPlan(o.trash)
	if len(plan) == 0 {
		return
	}
	var docs []int64
	if o.many > 0 {
		docs = l.oldest(ctx, len(plan))
	} else {
		docs = l.filePlan(ctx, plan, ids["alex"])
	}

	now := time.Now()
	for i, b := range plan {
		p, err := l.a.Auth.PrincipalFor(ctx, ids[b.by])
		must(err)
		// Robin may only view, but did throw papers away.
		p.Perms, p.AllCollections, p.ViaClaude = p.Perms|authz.Trash, true, b.claude
		must(l.a.Store.MoveToTrash(ctx, p, docs[i]))

		// A second apart, so that they list in the order of the plan.
		back := now.Sub(now.AddDate(0, 0, b.left-trashDays)) + time.Duration(i)*time.Second
		must(l.a.DB.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE documents SET trashed_at = trashed_at - ? WHERE id = ?`, int64(back.Seconds()), docs[i]); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE history SET at = at - ? WHERE document_id = ? AND field = 'trash'`, int64(back.Seconds()), docs[i])
			return err
		}))
	}
}

// oldest are the n papers written last by -many, which are the furthest down the Library.
func (l *library) oldest(ctx context.Context, n int) (ids []int64) {
	rows, err := l.a.DB.R.QueryContext(ctx, `SELECT id FROM documents WHERE trashed_at IS NULL ORDER BY id DESC LIMIT ?`, n)
	must(err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		must(rows.Scan(&id))
		ids = append(ids, id)
	}
	must(rows.Err())
	if len(ids) < n {
		must(fmt.Errorf("-trash %d: only %d papers to throw away", n, len(ids)))
	}
	return ids
}

// filePlan files a paper for each of the plan, as any other, and returns their ids.
func (l *library) filePlan(ctx context.Context, plan []binned, alex int64) (ids []int64) {
	names, datas := make([]string, len(plan)), make([][]byte, len(plan))
	copies := map[string]int{}
	for i, b := range plan {
		copies[b.title]++
		d := homePaper{title: b.title, date: b.date, sender: b.sender, pages: 1, text: "kept for reference"}
		name := d.file()
		switch {
		case b.photo:
			name = strings.TrimSuffix(name, ".pdf") + ".jpg"
		case strings.HasSuffix(b.title, ".pdf"):
			name = b.title
		}
		if n := copies[b.title]; n > 1 { // the same bytes would be a duplicate
			ext := name[strings.LastIndex(name, "."):]
			name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(name, ext), n, ext)
			d.text = fmt.Sprintf("%s, copy %d", d.text, n)
		}
		names[i] = name
		if b.photo {
			datas[i] = plotPhoto(i)
		} else {
			datas[i] = d.drawn()
		}
		// All before the first is added: the fake AI reads this while filing.
		householdPapers = append(householdPapers, kept{file: name, col: b.col,
			answer: filing(b.title, b.date, b.sender, b.kind, nil, "")})
	}
	add := l.adder(ctx, alex)
	for i, b := range plan {
		ids = append(ids, add(datas[i], names[i], l.cols[b.col]))
	}
	l.wait(ctx, 10*time.Minute)
	return ids
}
