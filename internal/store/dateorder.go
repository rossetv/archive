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

var aWord = regexp.MustCompile(`\p{L}{3}`)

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

// datesIn finds the dates in figures on a page that keep wants, asked before
// their line is read more closely, and those alone printed in form unless that is "".
func datesIn(page, form string, keep func(figureDate) bool) []figureDate {
	var out []figureDate
	for line := range strings.Lines(page) {
		var on []figureDate
		var printed []string
		for i := range len(line) {
			if c := line[i]; c != '/' && c != '.' && c != '-' {
				continue
			}
			if f, as, ok := figuresAt(line, i); ok && keep(f) {
				on, printed = append(on, f), append(printed, as)
			}
		}
		if on == nil {
			continue
		}
		of := formOf(line)
		if form != "" && of != form {
			continue
		}
		whole := wholeword.New(line)
		for i, f := range on {
			if _, _, ok := whole.Find(printed[i]); ok {
				f.form = of
				out = append(out, f)
			}
		}
	}
	return out
}

// figuresAt is the date in figures whose first separator is byte i of the line,
// and how it is printed.
func figuresAt(line string, i int) (f figureDate, printed string, ok bool) {
	digits := func(from, most int) int {
		n := 0
		for n < most && from+n < len(line) && line[from+n] >= '0' && line[from+n] <= '9' {
			n++
		}
		return n
	}
	start := i
	for start > 0 && start > i-2 && line[start-1] >= '0' && line[start-1] <= '9' {
		start--
	}
	next := i + 1 + digits(i+1, 2)
	if start == i || next == i+1 || next == len(line) || line[next] != line[i] || digits(next+1, 4) < 4 {
		return f, "", false
	}
	f.first, _ = strconv.Atoi(line[start:i])
	f.second, _ = strconv.Atoi(line[i+1 : next])
	f.year, _ = strconv.Atoi(line[next+1 : next+5])
	low, high := min(f.first, f.second), max(f.first, f.second)
	return f, line[start : next+5], low >= 1 && low <= 12 && high <= 31
}

// orders are those in which a text shows its dates in figures to be printed.
type orders struct{ dayFirst, monthFirst bool }

func (o orders) has(dayFirst bool) bool { return dayFirst && o.dayFirst || !dayFirst && o.monthFirst }

// one is the order where there is only one.
func (o orders) one() (dayFirst, ok bool) { return o.dayFirst, o.dayFirst != o.monthFirst }

// shownBy is what the dates printed in form show, by a part that can be no month.
// A date in words, or in another form, may be another date.
func shownBy(dates []figureDate, form string) (o orders) {
	for _, f := range dates {
		if form != "" && f.form == form {
			o.dayFirst = o.dayFirst || f.first > 12
			o.monthFirst = o.monthFirst || f.second > 12
		}
	}
	return o
}

// dateQuestion is whether the date of a document is printed day or month first.
type dateQuestion struct {
	date  string // as the document has it
	print figureDate
	shown orders
	said  orders // as which the document has the date in words or in ISO form too
	asked bool   // a person was asked it
}

// spelled reports whether a page has the date in words, or what may be it in
// another language, or in ISO form.
func spelled(pages []string, date string) bool {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return false
	}
	want := wholeword.Prepare(append(slices.DeleteFunc(dateForms(d), func(form string) bool {
		return !strings.ContainsFunc(form, unicode.IsUpper)
	}), date))
	return slices.ContainsFunc(pages, func(page string) bool {
		_, _, ok := wholeword.New(page).FindAny(want)
		return ok || maySpell(page, d)
	})
}

// A day, words and a year, as a date is written in most languages, and a word, a day and a year. A gap holds one line
// break at most.
var (
	dayWordsYear = regexp.MustCompile(`(?:^|[^\p{L}\p{N}])` + dayNumber + `((?:` + wordGap + `[\p{L}\p{M}]+){1,3})` + wordGap + `(\d{4})(?:\D|$)`)
	wordDayYear  = regexp.MustCompile(`([\p{L}\p{M}]{3,})\.?[\p{Zs}\t]+` + dayNumber + `,?[\p{Zs}\t]+(\d{4})(?:\D|$)`)
)

const (
	dayNumber = `(\d{1,2})(?:\.?[ºª°]|\p{L}{1,2})?`
	wordGap   = `(?:[\p{Zs}\t\r.,/'’–-]+\n?|\n)[\p{Zs}\t\r.,/'’–-]*`
)

// maySpell reports whether page has the day of d and its year with words between
// or before them that may be its month in any language: all but another month in
// English. It holds more than dates, so it may stop a filing and never settle one.
func maySpell(page string, d time.Time) bool {
	is := func(day, year, words string) bool {
		n, _ := strconv.Atoi(day)
		return n == d.Day() && year == strconv.Itoa(d.Year()) && !slices.ContainsFunc(strings.FieldsFunc(words, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsMark(r)
		}), func(word string) bool {
			m, ok := englishMonth(word)
			return ok && m != d.Month()
		})
	}
	for at := 0; ; {
		m := dayWordsYear.FindStringSubmatchIndex(page[at:])
		if m == nil {
			break
		}
		if is(page[at+m[2]:at+m[3]], page[at+m[6]:at+m[7]], page[at+m[4]:at+m[5]]) {
			return true
		}
		at += m[6] // what ends one may begin the next
	}
	return slices.ContainsFunc(wordDayYear.FindAllStringSubmatch(page, -1), func(m []string) bool { return is(m[2], m[3], m[1]) })
}

// englishMonth is the month that word names in English, whole or shortened.
func englishMonth(word string) (time.Month, bool) {
	for m := time.January; m <= time.December; m++ {
		if strings.EqualFold(word, m.String()) || strings.EqualFold(word, m.String()[:3]) || m == time.September && strings.EqualFold(word, "sept") {
			return m, true
		}
	}
	return 0, false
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
	var dates []figureDate
	for _, page := range pages {
		dates = append(dates, datesIn(page, "", func(figureDate) bool { return true })...)
	}
	var q *dateQuestion
	for _, f := range dates {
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
	q.shown = shownBy(dates, q.print.form)
	q.said = orders{dayFirst: spelled(pages, q.print.read(true)), monthFirst: spelled(pages, q.print.read(false))}
	return q, nil
}

// waitsForOrder is the question of a document that waits to be told whether its
// date is day or month first, else nil. With only, it waits for nothing else.
func (e *editor) waitsForOrder(d *docState, only bool) (*dateQuestion, error) {
	other, ok := swapped(d.date.String)
	if !ok || d.status != "needs_look" || d.held || d.awaiting || !d.doubt && d.step != "sender" {
		return nil, nil
	}
	doubts, alone, err := e.waitsFor(d)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(doubts, func(q classify.Doubt) bool { return q.Field == "date" })
	if i < 0 || !slices.ContainsFunc(doubts[i].Others, func(o classify.Alternative) bool { return o.Value == other }) ||
		slices.ContainsFunc(doubts[i].Others, func(o classify.Alternative) bool { return o.Value != other && o.Value != d.date.String }) {
		return nil, nil
	}
	if only {
		if !alone {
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

// waitsFor lists the questions that a document waits for, and says whether it
// waits for one alone and for nothing else but what its reason may be about.
func (e *editor) waitsFor(d *docState) (doubts []classify.Doubt, alone bool, err error) {
	var stored, missed string
	var blocked int
	if err := e.tx.QueryRowContext(e.ctx, "SELECT doubts, missed_pages, ai_blocked FROM documents WHERE id = ?", d.id).
		Scan(&stored, &missed, &blocked); err != nil || stored == "" {
		return nil, false, err
	}
	if err := json.Unmarshal([]byte(stored), &doubts); err != nil {
		return nil, false, err
	}
	return doubts, len(doubts) == 1 && missed == "[]" && blocked == 0 && d.doubt && !d.held && !d.awaiting, nil
}

// answers are the orders people gave for the dates of a sender printed in a
// form, and whether they were asked.
func (e *editor) answers(sender int64, form string) (o orders, asked bool, err error) {
	err = e.tx.QueryRowContext(e.ctx, `SELECT COALESCE(MAX(a.day_first), 0), COALESCE(MAX(1 - a.day_first), 0), COALESCE(MAX(a.asked), 0)
		FROM date_answers a JOIN documents d ON d.id = a.document_id WHERE a.form = ? AND d.sender_id = ? AND NOT `+Guessed("d.id", "'sender'"), form, sender).
		Scan(&o.dayFirst, &o.monthFirst, &asked)
	return o, asked, err
}

// learnt is the order in which a sender's dates in a form are printed, as people
// answered. There is none where one answer, or any document of the sender, those
// out of the person's sight included, speaks against another. One whose sender is
// a guess does not.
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
	//nolint:gosec // the condition is fixed text
	rows, err := e.tx.QueryContext(e.ctx, `SELECT p.text FROM documents d JOIN pages p ON p.document_id = d.id
		WHERE d.sender_id = ? AND NOT `+Guessed("d.id", "'sender'"), sender.Int64)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = rows.Close() }()
	against := func(f figureDate) bool { return dayFirst && f.second > 12 || !dayFirst && f.first > 12 }
	for rows.Next() {
		var page string
		if err := rows.Scan(&page); err != nil {
			return false, false, err
		}
		if shownBy(datesIn(page, form, against), form).has(!dayFirst) {
			return false, false, nil
		}
	}
	return dayFirst, true, rows.Err()
}

// tookBack reports whether a person undid what Archive took the date of the
// document to be, which is then theirs to say. Undone together with the answer
// that filed it, or after that, it is not. Where the date was only accepted, the
// answer stands while a correction given with it still settles its document.
func (e *editor) tookBack(id int64) (yes bool, err error) {
	err = e.tx.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM history h
		WHERE h.document_id = ? AND h.field IN ('date', 'confirmed') AND h.note IS NOT NULL AND h.undone_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM history a
			WHERE a.batch = h.batch AND a.document_id <> h.document_id AND a.note IS NULL AND a.undone_at <= h.undone_at
				AND NOT EXISTS (SELECT 1 FROM history o WHERE o.batch = a.batch AND o.document_id = a.document_id
					AND (o.undone_at IS NULL OR o.undone_at > h.undone_at) AND (o.field IN ('date', 'confirmed')
						OR EXISTS (SELECT 1 FROM history s WHERE s.document_id = o.document_id AND s.field = ? AND s.new = o.id)
							AND NOT EXISTS (SELECT 1 FROM history x WHERE x.batch = o.batch AND x.document_id = o.document_id
								AND x.field IN ('date', 'confirmed'))))))`, id, fieldSettled).Scan(&yes)
	return yes, err
}

// fileInOrder files d, which waits only for q, with the date read in the order
// given. Undoing its one entry asks again. One whose words say the opposite is
// left waiting; words that agree settle nothing, as they may be of another date.
func (e *editor) fileInOrder(d *docState, q *dateQuestion, dayFirst bool, because string) error {
	if q.said.has(!dayFirst) {
		return nil
	}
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
	if err := e.settleGuess(d.id, field); err != nil {
		return err
	}
	note := readMonthFirst
	if dayFirst {
		note = readDayFirst
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET note = ? WHERE id = (SELECT MAX(id) FROM history WHERE document_id = ? AND field = ?)",
		note+", "+because, d.id, field); err != nil {
		return err
	}
	return e.finish(d)
}

// settleGuess takes the date, now filed in a known order, off what is on record
// as guessed, and notes that under the entry of field for its undo.
func (e *editor) settleGuess(doc int64, field string) error {
	guessed, err := GuessRow(e.ctx, e.tx, doc, "date")
	if err != nil || !guessed {
		return err
	}
	if err := SetGuessRow(e.ctx, e.tx, doc, "date", false); err != nil {
		return err
	}
	var hid int64
	if err := e.tx.QueryRowContext(e.ctx, "SELECT MAX(id) FROM history WHERE document_id = ? AND field = ?", doc, field).Scan(&hid); err != nil {
		return err
	}
	return e.logBookkeeping(doc, marshal(keptMarks{By: hid, DateGuessed: true}).String, nil)
}

const (
	readDayFirst   = "Date read day first"
	readMonthFirst = "Date read month first"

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
	// Nothing is taken from the papers of a sender that is only a guess.
	guessed, err := e.guessed(id, "sender")
	if err != nil {
		return err
	}
	if q.shown != (orders{}) {
		dayFirst, ok := q.shown.one()
		if !ok {
			return nil
		}
		if d.ids["sender"].Valid && !guessed && q.print.form != "" {
			given, _, err := e.answers(d.ids["sender"].Int64, q.print.form)
			if err != nil || given.has(!dayFirst) {
				return err
			}
		}
		return e.fileInOrder(d, q, dayFirst, asPrinted)
	}
	if printed || guessed {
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
	// Confirmed over another detail, the date was not what the person looked at.
	if r.Confirm && (r.Date != nil || r.Seen != nil && r.Seen.Date != nil) {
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
	if guessed, err := e.guessed(id, "sender"); err != nil || guessed {
		return err
	}
	if known, ok, err := e.learnt(sender, q.print.form); err != nil || !ok || known != dayFirst {
		return err
	}
	others, err := column[int64](e.ctx, e.tx, `SELECT id FROM documents WHERE sender_id = ? AND id <> ? AND status = 'needs_look' AND doubt = 1
		AND trashed_at IS NULL AND NOT `+Guessed("documents.id", "'sender'")+` ORDER BY id`, sender.Int64, id)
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

// filedAlong is what the last answer about the document's date or account filed
// along with it and still holds, counting only what p may see, or nil for
// nothing. The answer itself may be undone or put right by now.
func (s *Store) filedAlong(ctx context.Context, p authz.Principal, id int64) (*api.FiledAlong, error) {
	if !p.Has(authz.Edit) {
		return nil, nil
	}
	vis, args := authz.Visible(p, "d", authz.Live)
	var out api.FiledAlong
	var fields string
	//nolint:gosec // vis is a condition with placeholders
	err := s.db.R.QueryRowContext(ctx, `SELECT h.batch, IIF(MIN(h.note LIKE 'Date read %'), MAX(h.note LIKE ? || '%'), NULL),
			COUNT(DISTINCT d.id), group_concat(DISTINCT IIF(h.field = 'confirmed', 'date', h.field)) FROM history a
		JOIN history h ON h.batch = a.batch AND h.document_id <> a.document_id AND h.note IS NOT NULL AND h.undone_at IS NULL
		JOIN documents d ON d.id = h.document_id
		WHERE a.document_id = ? AND a.note IS NULL
			AND NOT EXISTS (SELECT 1 FROM history o WHERE o.document_id = h.document_id AND o.field = IIF(h.field = 'confirmed', 'date', h.field)
				AND o.id > h.id AND o.undone_at IS NULL)
			AND `+vis+` GROUP BY h.batch ORDER BY MAX(a.id) DESC LIMIT 1`, append([]any{readDayFirst, id}, args...)...).
		Scan(&out.Batch, &out.DayFirst, &out.Others, &fields)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for field := range strings.SplitSeq(fields, ",") {
		if out.Against, err = s.against(ctx, out.Batch, id, field); err != nil || out.Against {
			break
		}
	}
	return &out, err
}

// against reports whether a document reads otherwise by now than the answer of
// the batch had its date, or its account under that key.
func (s *Store) against(ctx context.Context, batch string, id int64, field string) (yes bool, err error) {
	// What it was given, or, where that was only accepted, what a later change found there.
	const givenIn = `COALESCE((SELECT json_extract(new, ?4) FROM history WHERE batch = ?1 AND document_id = ?2 AND field = ?3),
		(SELECT json_extract(old, ?4) FROM history WHERE document_id = ?2 AND field = ?3
			AND id > (SELECT MIN(id) FROM history WHERE batch = ?1 AND document_id = ?2) ORDER BY id LIMIT 1), '')`
	if field != "date" {
		err = s.db.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM document_values v JOIN attributes x ON x.id = v.attribute_id
			WHERE v.document_id = ?2 AND x.key = ?3 AND `+givenIn+` NOT IN ('', v.value_id))`, batch, id, field, "$.id").Scan(&yes)
		return yes, err
	}
	var given, now string
	if err := s.db.R.QueryRowContext(ctx, `SELECT `+givenIn+`, COALESCE(doc_date, '') FROM documents WHERE id = ?2`, batch, id, field, "$").
		Scan(&given, &now); err != nil {
		return false, err
	}
	other, ok := swapped(given)
	return ok && other == now, nil
}
