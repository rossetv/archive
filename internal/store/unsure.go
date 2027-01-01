package store

// What Archive was unsure of on a paper. A detail it guessed stays a guess until
// a person's mark is on it: only the mark counts, never who wrote an entry.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
)

// Unsure is the keys of the details of a paper, each an attribute's key, "title"
// or "date": those it holds as a guess, those left empty for want of being sure,
// and those Archive is sure of now.
type Unsure struct{ Guessed, Empty, Sure []string }

const fieldUnsure = "unsure"

// handMarked is the SQL condition that a person set the detail key of the paper
// doc, both SQL expressions.
func handMarked(doc, key string) string {
	return fmt.Sprintf(`(EXISTS (SELECT 1 FROM documents gd WHERE gd.id = %[1]s AND gd.set_by_person &
		CASE %[2]s WHEN 'title' THEN %[3]d WHEN 'date' THEN %[4]d WHEN 'sender' THEN %[5]d WHEN 'type' THEN %[6]d
			WHEN 'tag' THEN %[7]d WHEN 'person' THEN %[8]d WHEN 'note' THEN %[9]d ELSE 0 END <> 0)
		OR EXISTS (SELECT 1 FROM document_by_hand gh JOIN attributes ga ON ga.id = gh.attribute_id WHERE gh.document_id = %[1]s AND ga.key = %[2]s))`,
		doc, key, classify.FieldTitle, classify.FieldDate, classify.FieldSender, classify.FieldType,
		classify.FieldTags, classify.FieldPerson, classify.FieldNote)
}

// Guessed is the SQL condition that the detail key of the paper doc is a guess,
// both SQL expressions.
func Guessed(doc, key string) string {
	return fmt.Sprintf(`EXISTS (SELECT 1 FROM document_guessed gg WHERE gg.document_id = %s AND gg.key = %s AND NOT %s)`,
		doc, key, handMarked("gg.document_id", "gg.key"))
}

// SetUnsure records what Archive guessed on a paper, and forgets it of what it
// left empty or is sure of. Details that u does not name stay as they are.
func SetUnsure(ctx context.Context, tx *sql.Tx, doc int64, u Unsure) error {
	for _, key := range u.Guessed {
		if err := SetGuessRow(ctx, tx, doc, key, true); err != nil {
			return err
		}
	}
	for _, key := range slices.Concat(u.Empty, u.Sure) {
		if err := SetGuessRow(ctx, tx, doc, key, false); err != nil {
			return err
		}
	}
	return nil
}

// GuessRow reports whether Archive guessed the detail key of a paper, also where
// a person has set it since.
func GuessRow(ctx context.Context, tx *sql.Tx, doc int64, key string) (yes bool, err error) {
	err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM document_guessed WHERE document_id = ? AND key = ?)", doc, key).Scan(&yes)
	return yes, err
}

// SetGuessRow records that Archive guessed the detail key of a paper, or forgets it.
func SetGuessRow(ctx context.Context, tx *sql.Tx, doc int64, key string, guessed bool) error {
	q := "INSERT OR IGNORE INTO document_guessed (document_id, key) VALUES (?, ?)"
	if !guessed {
		q = "DELETE FROM document_guessed WHERE document_id = ? AND key = ?"
	}
	_, err := tx.ExecContext(ctx, q, doc, key)
	return err
}

// ReadUnsure is what is guessed on a paper, by key, without what a person has set.
func ReadUnsure(ctx context.Context, q db.Queryer, doc int64) (u Unsure, err error) {
	rows, err := q.QueryContext(ctx, `SELECT gg.key FROM document_guessed gg WHERE gg.document_id = ? AND NOT `+ //nolint:gosec // the condition is fixed text
		handMarked("gg.document_id", "gg.key")+` ORDER BY gg.key`, doc)
	if err != nil {
		return u, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return u, err
		}
		u.Guessed = append(u.Guessed, key)
	}
	return u, errors.Join(rows.Err(), rows.Close())
}

// AskedAbout are the details that a document waits to be told about, or all of
// them after a poor reading that asks about none. They go on record as guesses
// only once the question goes without a person's answer. The doubts that a
// document keeps while it waits for something else, or for nothing, are answered.
func AskedAbout(ctx context.Context, tx *sql.Tx, doc int64) (keys []string, all bool, err error) {
	var step, reason, stored, missed string
	var doubt bool
	err = tx.QueryRowContext(ctx, `SELECT step, reason, doubts, doubt, missed_pages FROM documents WHERE id = ? AND status = 'needs_look'`, doc).
		Scan(&step, &reason, &stored, &doubt, &missed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	pages, err := AsksPages(missed, reason)
	if err != nil || !doubt && !pages && step != "date" && step != "sender" {
		return nil, false, err
	}
	var doubts []classify.Doubt
	if stored != "" {
		if err := json.Unmarshal([]byte(stored), &doubts); err != nil {
			slog.Warn("could not read a document's questions", "document", doc, "err", err)
		}
	}
	for _, q := range doubts {
		keys = append(keys, q.Field)
	}
	return keys, doubt && len(keys) == 0, nil
}

// Unconfirmed are the details of a document that hold a value no person has set.
func Unconfirmed(ctx context.Context, tx *sql.Tx, doc int64) (keys []string, err error) {
	set, err := attributes.Load(ctx, tx)
	if err != nil {
		return nil, err
	}
	var collection sql.NullInt64
	var title, date bool
	if err := tx.QueryRowContext(ctx, "SELECT collection_id, title <> '', doc_date IS NOT NULL FROM documents WHERE id = ?", doc).Scan(&collection, &title, &date); err != nil {
		return nil, err
	}
	if date {
		edited, err := DateEdited(ctx, tx, doc)
		if err != nil {
			return nil, err
		}
		date = !edited
	}
	held := map[string]bool{"title": title, "date": date}
	for _, a := range set {
		if !a.On() || a.ByArchive() || !a.Applies(collection.Int64) {
			continue
		}
		var has bool
		if err := tx.QueryRowContext(ctx, "SELECT ? IN ("+carriers(a)+")", doc).Scan(&has); err != nil { //nolint:gosec // carriers is fixed text and an id of ours
			return nil, err
		}
		held[a.Key] = has
	}
	for _, key := range slices.Sorted(maps.Keys(held)) {
		if !held[key] {
			continue
		}
		var marked bool
		if err := tx.QueryRowContext(ctx, "SELECT "+handMarked("?1", "?2"), doc, key).Scan(&marked); err != nil {
			return nil, err
		}
		if !marked {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// UnconfirmedAsked are, of the Unconfirmed, those that the document waits to be
// told about.
func UnconfirmedAsked(ctx context.Context, tx *sql.Tx, doc int64) ([]string, error) {
	asked, all, err := AskedAbout(ctx, tx, doc)
	if err != nil || !all && len(asked) == 0 {
		return nil, err
	}
	keys, err := Unconfirmed(ctx, tx, doc)
	if all {
		return keys, err
	}
	return slices.DeleteFunc(keys, func(key string) bool { return !slices.Contains(asked, key) }), err
}

// Guesses are, of the Unconfirmed, those on record as a guess.
func Guesses(ctx context.Context, tx *sql.Tx, doc int64) ([]string, error) {
	u, err := ReadUnsure(ctx, tx, doc)
	if err != nil || len(u.Guessed) == 0 {
		return nil, err
	}
	keys, err := Unconfirmed(ctx, tx, doc)
	return slices.DeleteFunc(keys, func(key string) bool { return !slices.Contains(u.Guessed, key) }), err
}

// DateEdited reports whether the history holds a person's edit of the date. One
// with a note is Archive's, by what a person answered about another document.
func DateEdited(ctx context.Context, q db.Queryer, doc int64) (edited bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ? AND field = 'date' AND undone_at IS NULL
		AND note IS NULL AND (user_id IS NOT NULL OR via_claude = 1))`, doc).Scan(&edited)
	return edited, err
}

// unsureNote is the history value of an "unsure" entry.
type unsureNote struct {
	Guessed []string `json:"guessed"`
	Empty   []string `json:"empty"`
	Sure    []string `json:"sure"`
}

// LogUnsure records in the History of a paper, as Archive, what u names. It is
// for the reader: nothing acts on it.
func LogUnsure(ctx context.Context, tx *sql.Tx, doc int64, u Unsure, at int64) error {
	if len(u.Guessed)+len(u.Empty)+len(u.Sure) == 0 {
		return nil
	}
	note := unsureNote{append([]string{}, u.Guessed...), append([]string{}, u.Empty...), append([]string{}, u.Sure...)}
	_, err := tx.ExecContext(ctx, "INSERT INTO history (document_id, at, field, new) VALUES (?, ?, ?, ?)",
		doc, at, fieldUnsure, marshal(note).String)
	return err
}

// nameGuesses records in the History of a paper that an answer filed what it
// holds as a guess, unless the latest entry names it all. What Archive settles by
// itself as it files the paper goes in the entry of that filing.
func (e *editor) nameGuesses(doc int64) error {
	keys, err := Guesses(e.ctx, e.tx, doc)
	if err != nil || len(keys) == 0 {
		return err
	}
	var filed bool
	if err := e.tx.QueryRowContext(e.ctx, "SELECT "+reopenable+" FROM documents WHERE id = ?", doc).Scan(&filed); err != nil || !filed {
		return err
	}
	var last, at int64
	var said string
	var note unsureNote
	err = e.tx.QueryRowContext(e.ctx, "SELECT id, at, new FROM history WHERE document_id = ? AND field = ? AND undone_at IS NULL ORDER BY id DESC LIMIT 1", doc, fieldUnsure).
		Scan(&last, &at, &said)
	if err == nil {
		err = json.Unmarshal([]byte(said), &note)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	unnamed := slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return slices.Contains(note.Guessed, key) })
	if len(unnamed) == 0 {
		return nil
	}
	if last != 0 && at == e.now && e.p.UserID == 0 {
		note.Guessed = append(note.Guessed, unnamed...)
		_, err := e.tx.ExecContext(e.ctx, "UPDATE history SET new = ? WHERE id = ?", marshal(note).String, last)
		return err
	}
	return LogUnsure(e.ctx, e.tx, doc, Unsure{Guessed: keys}, e.now)
}

// unnameGuesses takes back what nameGuesses recorded with the answer hid, where
// undoing that has the paper wait again. What a filing wrote is no answer, and its
// line stands.
func (e *editor) unnameGuesses(doc, hid int64) error {
	_, err := e.tx.ExecContext(e.ctx, `UPDATE history SET undone_at = ?1 WHERE document_id = ?2 AND field = ?3 AND undone_at IS NULL
		AND id > ?4 AND at = (SELECT at FROM history WHERE id = ?4 AND (user_id IS NOT NULL OR via_claude = 1 OR note IS NOT NULL))
		AND EXISTS (SELECT 1 FROM documents WHERE id = ?2 AND NOT `+reopenable+")", e.now, doc, fieldUnsure, hid)
	return err
}

// unsureWords says what an "unsure" entry recorded, by the names the attributes
// have now, without those that are off. It is "" where that leaves nothing.
func unsureWords(set attributes.Set, note unsureNote) string {
	var sentences []string
	say := func(keys []string, before, one, several string) {
		var names []string
		for _, key := range keys {
			if a, ok := set.ByKey(key); !ok || a.On() {
				names = append(names, set.Word(attributes.HistoryField(key)))
			}
		}
		if len(names) == 0 {
			return
		}
		after := one
		if len(names) > 1 {
			after = several
		}
		sentences = append(sentences, before+joined(names)+after)
	}
	say(note.Guessed, "Wasn’t sure of ", ", so used its best guess", ", so used its best guess")
	say(note.Empty, "Wasn’t sure of ", ", so left it empty", ", so left them empty")
	say(note.Sure, "Is now sure of ", "", "")
	return strings.Join(sentences, ". ")
}

// guessed reports whether the detail key of the paper is a guess.
func (e *editor) guessed(doc int64, key string) (yes bool, err error) {
	err = e.tx.QueryRowContext(e.ctx, "SELECT "+Guessed("?1", "?2"), doc, key).Scan(&yes)
	return yes, err
}

// answer marks a detail saved with the value it has where that value is a guess,
// as the person has now said it is right. Claude saying so confirms nothing.
func (e *editor) answer(d *docState, key string) error {
	if e.p.ViaClaude {
		return nil
	}
	if yes, err := e.guessed(d.id, key); err != nil || !yes {
		return err
	}
	a, ok, err := e.attr(attributes.HistoryField(key))
	if err != nil {
		return err
	}
	if ok && added(a) {
		return e.hand(d.id, a.ID, true)
	}
	bit := markOf(attributes.HistoryField(key))
	d.bits |= bit
	_, err = e.tx.ExecContext(e.ctx, "UPDATE documents SET set_by_person = set_by_person | ? WHERE id = ?", int64(bit), d.id)
	return err
}
