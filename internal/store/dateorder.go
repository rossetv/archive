package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/wholeword"
)

// figureDate is a date printed in figures alone, such as 04/02/2022.
type figureDate struct {
	first, second, year int
	form                string // see formOf
}

// read is the date taken with its day, or else its month, printed first.
func (f figureDate) read(dayFirst bool) string {
	day, month := f.first, f.second
	if !dayFirst {
		day, month = month, day
	}
	return time.Date(f.year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

var (
	inFigures = regexp.MustCompile(`([0-9]{1,2})([./-])([0-9]{1,2})([./-])([0-9]{4})`)
	aWord     = regexp.MustCompile(`\p{L}{3}`)
)

// maxFormRunes is more than a stamp or a line of a printed form holds. A longer
// line is running text, which no other document repeats.
const maxFormRunes = 200

// formOf is what a line prints around its figures, by which one stamp or printed
// form is told from another. It is "" for a line with no word on it.
func formOf(line string) string {
	form := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) {
			return -1
		}
		return r
	}, db.Fold(line))), " ")
	if !aWord.MatchString(form) || utf8.RuneCountInString(form) > maxFormRunes {
		return ""
	}
	return form
}

// printedDates is the text of a document, for what it shows of its dates.
type printedDates struct {
	pages  []string
	folded []wholeword.Text // of pages, made on first use
	dates  []figureDate
}

func datesOf(pages []string) *printedDates {
	t := &printedDates{pages: pages}
	for _, page := range pages {
		for line := range strings.Lines(page) {
			found := inFigures.FindAllStringSubmatch(line, -1)
			if found == nil {
				continue
			}
			whole, form := wholeword.New(line), formOf(line)
			for _, m := range found {
				f := figureDate{form: form}
				f.first, _ = strconv.Atoi(m[1])
				f.second, _ = strconv.Atoi(m[3])
				f.year, _ = strconv.Atoi(m[5])
				low, high := min(f.first, f.second), max(f.first, f.second)
				if _, _, ok := whole.Find(m[0]); ok && m[2] == m[4] && low >= 1 && low <= 12 && high <= 31 {
					t.dates = append(t.dates, f)
				}
			}
		}
	}
	return t
}

// says reports whether the text prints the date in a way that reads only one
// way: with the month's name, or the year first.
func (t *printedDates) says(date string) bool {
	if t.folded == nil {
		for _, page := range t.pages {
			t.folded = append(t.folded, wholeword.New(page))
		}
	}
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return false
	}
	year := strconv.Itoa(d.Year())
	forms := wholeword.Prepare(slices.DeleteFunc(dateForms(d), func(f string) bool {
		return !strings.HasPrefix(f, year) && (!strings.HasSuffix(f, year) || !strings.ContainsFunc(f, unicode.IsLetter))
	}))
	return slices.ContainsFunc(t.folded, func(page wholeword.Text) bool { _, _, ok := page.FindAny(forms); return ok })
}

// orders are those in which a text shows its dates in figures to be printed.
type orders struct{ dayFirst, monthFirst bool }

func (o orders) has(dayFirst bool) bool { return dayFirst && o.dayFirst || !dayFirst && o.monthFirst }

// one is the order where there is only one.
func (o orders) one() (dayFirst, ok bool) { return o.dayFirst, o.dayFirst != o.monthFirst }

// shows adds what the text says of f: by a part that can be no month, or by
// printing the date again so that it reads only one way.
func (t *printedDates) shows(f figureDate, o *orders) {
	switch {
	case f.first > 12:
		o.dayFirst = true
	case f.second > 12:
		o.monthFirst = true
	case f.first != f.second:
		day, month := t.says(f.read(true)), t.says(f.read(false))
		o.dayFirst, o.monthFirst = o.dayFirst || day && !month, o.monthFirst || month && !day
	}
}

// showsOf is shows for all the dates printed in one form.
func (t *printedDates) showsOf(form string, o *orders) {
	for _, f := range t.dates {
		if f.form == form {
			t.shows(f, o)
		}
	}
}

// dateQuestion is whether the date of a document is printed day or month first.
type dateQuestion struct {
	date  string // as the document has it
	print figureDate
	shown orders
	asked bool // a person was asked it
}

// swapped is the date with its day and month exchanged, where that is another date.
func swapped(date string) (string, bool) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil || d.Day() > 12 || d.Day() == int(d.Month()) {
		return "", false
	}
	return time.Date(d.Year(), time.Month(d.Day()), int(d.Month()), 0, 0, 0, 0, time.UTC).Format(time.DateOnly), true
}

// readQuestion finds how the date of d is printed. It is nil where that does not
// read two ways, or the document prints both. Only a date whose every place is on
// lines of one form has a form.
func (e *editor) readQuestion(d *docState) (*dateQuestion, error) {
	other, ok := swapped(d.date.String)
	if !ok {
		return nil, nil
	}
	pages, err := column[string](e.ctx, e.tx, "SELECT text FROM pages WHERE document_id = ? ORDER BY page", d.id)
	if err != nil {
		return nil, err
	}
	text := datesOf(pages)
	var q *dateQuestion
	for _, f := range text.dates {
		if one := f.read(true); one != d.date.String && one != other || f.first > 12 || f.second > 12 {
			continue
		}
		switch {
		case q == nil:
			q = &dateQuestion{date: d.date.String, print: f}
		case q.print.first != f.first:
			return nil, nil
		case q.print.form != f.form:
			q.print.form = ""
		}
	}
	if q == nil {
		return nil, nil
	}
	text.shows(q.print, &q.shown)
	if q.print.form != "" {
		text.showsOf(q.print.form, &q.shown)
	}
	return q, nil
}

// waitsForOrder is the question of a document that waits to be told whether its
// date is day or month first, else nil. With only, it waits for nothing else.
func (e *editor) waitsForOrder(d *docState, only bool) (*dateQuestion, error) {
	other, ok := swapped(d.date.String)
	if !ok || d.status != "needs_look" || d.awaiting || !d.doubt && d.step != "sender" {
		return nil, nil
	}
	var stored, missed string
	var blocked int
	if err := e.tx.QueryRowContext(e.ctx, "SELECT doubts, missed_pages, ai_blocked FROM documents WHERE id = ?", d.id).
		Scan(&stored, &missed, &blocked); err != nil || stored == "" {
		return nil, err
	}
	var doubts []classify.Doubt
	if err := json.Unmarshal([]byte(stored), &doubts); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(doubts, func(q classify.Doubt) bool { return q.Field == "date" })
	if i < 0 || !slices.ContainsFunc(doubts[i].Others, func(o classify.Alternative) bool { return o.Value == other }) ||
		slices.ContainsFunc(doubts[i].Others, func(o classify.Alternative) bool { return o.Value != other && o.Value != d.date.String }) {
		return nil, nil
	}
	if only {
		if len(doubts) > 1 || missed != "[]" || blocked != 0 || !d.doubt {
			return nil, nil
		}
		// Its reason may be about something that no question names.
		set, err := e.attrs()
		if err != nil {
			return nil, err
		}
		left := classify.Stored(set, d.reason, doubts)
		if left.Settle(func(string) bool { return true }, func(string) bool { return false }) {
			return nil, nil
		}
	}
	q, err := e.readQuestion(d)
	if q != nil {
		q.asked = true
	}
	return q, err
}

// answers are the orders people gave for the dates of a sender printed in a
// form, and whether they were asked.
func (e *editor) answers(sender int64, form string) (o orders, asked bool, err error) {
	err = e.tx.QueryRowContext(e.ctx, `SELECT COALESCE(MAX(a.day_first), 0), COALESCE(MAX(1 - a.day_first), 0), COALESCE(MAX(a.asked), 0)
		FROM date_answers a JOIN documents d ON d.id = a.document_id WHERE a.form = ? AND d.sender_id = ?`, form, sender).
		Scan(&o.dayFirst, &o.monthFirst, &asked)
	return o, asked, err
}

// learnt is the order in which a sender's dates in a form are printed, as people
// answered. There is none where one answer, or any document of the sender, those
// out of the person's sight included, speaks against another.
func (e *editor) learnt(sender sql.NullInt64, form string) (dayFirst, ok bool, err error) {
	set, err := e.attrs()
	if err != nil || !sender.Valid || form == "" || !set.On("sender") {
		return false, false, err
	}
	given, asked, err := e.answers(sender.Int64, form)
	if err != nil {
		return false, false, err
	}
	if dayFirst, ok = given.one(); !ok || !asked {
		return false, false, nil
	}
	rows, err := e.tx.QueryContext(e.ctx, `SELECT p.document_id, p.text FROM documents d JOIN pages p ON p.document_id = d.id
		WHERE d.sender_id = ? ORDER BY p.document_id, p.page`, sender.Int64)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = rows.Close() }()
	var doc int64
	var pages []string
	for more := true; more; {
		var id int64
		var page string
		if more = rows.Next(); more {
			if err := rows.Scan(&id, &page); err != nil {
				return false, false, err
			}
		}
		if id != doc {
			var shown orders
			datesOf(pages).showsOf(form, &shown)
			if shown.has(!dayFirst) {
				return false, false, nil
			}
			doc, pages = id, nil
		}
		pages = append(pages, page)
	}
	return dayFirst, true, rows.Err()
}

// tookBack reports whether a person undid what Archive took the date of the
// document to be, which is then theirs to say.
func (e *editor) tookBack(id int64) (yes bool, err error) {
	err = e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history
		WHERE document_id = ? AND note IS NOT NULL AND batch IS NULL AND undone_at IS NOT NULL)`, id).Scan(&yes)
	return yes, err
}

// fileInOrder files d, which waits only for q, with the date read in the order
// given. Undoing its one entry asks again.
func (e *editor) fileInOrder(d *docState, q *dateQuestion, dayFirst bool, because string) error {
	date, field := q.print.read(dayFirst), "confirmed"
	if date == q.date {
		if err := e.markReady(d.id); err != nil {
			return err
		}
		if err := e.log(d.id, field, marshal(confirmation{Step: d.step, Reason: d.reason, Doubt: d.doubt}), nil); err != nil {
			return err
		}
	} else {
		field = "date"
		marks := d.bits
		if err := e.setColumn(d, field, date); err != nil {
			return err
		}
		// Archive's own reading is not marked as set by a person.
		if e.p.UserID == 0 {
			d.bits = marks
		}
		if err := e.log(d.id, field, jsonString(q.date), jsonString(date)); err != nil {
			return err
		}
		if err := e.markReady(d.id); err != nil {
			return err
		}
		e.kept = nil
		if err := e.logSettled(d.id, field, jsonString(d.reason)); err != nil {
			return err
		}
	}
	order := "month first"
	if dayFirst {
		order = "day first"
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET note = ? WHERE id = (SELECT MAX(id) FROM history WHERE document_id = ? AND field = ?)",
		"Date read "+order+", "+because, d.id, field); err != nil {
		return err
	}
	return e.finish(d)
}

const (
	asPrinted  = "as the paper itself shows"
	asAnswered = "as answered for this sender"
)

// SettleDateOrder files a document that waits only to be told whether its date is
// day or month first, where the document itself shows it or a person has
// answered it for the sender's dates in that form. p is who files it.
func SettleDateOrder(ctx context.Context, tx *sql.Tx, p authz.Principal, id int64, now time.Time) error {
	return settleDateOrder(ctx, tx, p, id, now, false)
}

// SettlePrintedOrder is SettleDateOrder for a document that shows the order
// itself: no answer about another one files it.
func SettlePrintedOrder(ctx context.Context, tx *sql.Tx, p authz.Principal, id int64, now time.Time) error {
	return settleDateOrder(ctx, tx, p, id, now, true)
}

func settleDateOrder(ctx context.Context, tx *sql.Tx, p authz.Principal, id int64, now time.Time, printed bool) error {
	e := &editor{ctx: ctx, tx: tx, p: p, now: now.Unix()}
	d, err := e.load(id, authz.Live)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	q, err := e.waitsForOrder(d, true)
	if err != nil || q == nil {
		return err
	}
	if undone, err := e.tookBack(id); err != nil || undone {
		return err
	}
	if q.shown != (orders{}) {
		dayFirst, ok := q.shown.one()
		if !ok {
			return nil
		}
		if d.ids["sender"].Valid && q.print.form != "" {
			given, _, err := e.answers(d.ids["sender"].Int64, q.print.form)
			if err != nil || given.has(!dayFirst) {
				return err
			}
		}
		return e.fileInOrder(d, q, dayFirst, asPrinted)
	}
	if printed {
		return nil
	}
	dayFirst, ok, err := e.learnt(d.ids["sender"], q.print.form)
	if err != nil || !ok {
		return err
	}
	return e.fileInOrder(d, q, dayFirst, asAnswered)
}

// orderAnswered is the question that the edit r of a document answers, or nil: it
// waits for that answer, or r exchanges the day and month of its date.
func (e *editor) orderAnswered(id int64, r api.PatchRequest) (*dateQuestion, error) {
	// Only a person's answer is one.
	if e.p.ViaClaude {
		return nil, nil
	}
	d, err := e.load(id, authz.Live)
	if err != nil {
		return nil, err
	}
	var q *dateQuestion
	if r.Confirm {
		q, err = e.waitsForOrder(d, false)
	}
	if err == nil && q == nil && r.Date != nil {
		if other, ok := swapped(d.date.String); ok && strings.TrimSpace(*r.Date) == other {
			q, err = e.readQuestion(d)
		}
	}
	if err != nil || q == nil || q.print.form == "" {
		return nil, err
	}
	return q, nil
}

// learnOrder keeps the answer that an edit gave to q and, where that settles it,
// files the sender's other documents that wait only for the same question about a
// date in the same form, under the batch of the edit.
func (e *editor) learnOrder(id int64, q *dateQuestion) error {
	d, err := e.load(id, authz.Live)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	sender, dayFirst := d.ids["sender"], d.date.String == q.print.read(true)
	if d.status == "needs_look" && d.step != "collection" || !sender.Valid || !dayFirst && d.date.String != q.print.read(false) {
		return nil
	}
	if _, err := e.tx.ExecContext(e.ctx, "INSERT OR REPLACE INTO date_answers (document_id, form, day_first, asked, batch) VALUES (?, ?, ?, ?, ?)",
		id, q.print.form, dayFirst, q.asked, e.batch); err != nil || !q.asked {
		return err
	}
	if known, ok, err := e.learnt(sender, q.print.form); err != nil || !ok || known != dayFirst {
		return err
	}
	others, err := column[int64](e.ctx, e.tx, `SELECT id FROM documents WHERE sender_id = ? AND id <> ? AND status = 'needs_look' AND doubt = 1
		AND trashed_at IS NULL ORDER BY id`, sender.Int64, id)
	if err != nil {
		return err
	}
	for _, other := range others {
		d, err := e.load(other, authz.Live)
		if errors.Is(err, ErrNotFound) {
			continue // out of the person's sight
		}
		if err != nil {
			return err
		}
		q2, err := e.waitsForOrder(d, true)
		if err != nil {
			return err
		}
		if q2 == nil || q2.print.form != q.print.form {
			continue
		}
		if undone, err := e.tookBack(other); err != nil {
			return err
		} else if undone {
			continue
		}
		if err := e.fileInOrder(d, q2, dayFirst, asAnswered); err != nil {
			return err
		}
	}
	return nil
}

// dateOrder is what the last answer about the document's date filed along with
// it, counting only what p may see, or nil for nothing.
func (s *Store) dateOrder(ctx context.Context, p authz.Principal, id int64) (*api.DateOrder, error) {
	if !p.Has(authz.Edit) {
		return nil, nil
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	var out api.DateOrder
	//nolint:gosec // vis is a condition with placeholders
	err := s.db.R.QueryRowContext(ctx, `SELECT a.batch, a.day_first, COUNT(DISTINCT d.id) FROM date_answers a
		JOIN history h ON h.batch = a.batch AND h.document_id <> a.document_id AND h.undone_at IS NULL
		JOIN documents d ON d.id = h.document_id
		WHERE a.rowid = (SELECT MAX(rowid) FROM date_answers WHERE document_id = ?) AND `+vis+` GROUP BY a.rowid`, append([]any{id}, args...)...).
		Scan(&out.Batch, &out.DayFirst, &out.Others)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &out, err
}
