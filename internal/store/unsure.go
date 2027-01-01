package store

// What Archive was unsure of on a paper. A detail it guessed stays a guess until
// a person's mark is on it: only the mark counts, never who wrote an entry.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

// Unguess puts the guess of a detail back as it was before the merge of attributes
// under batch, which left it as wrote says. A paper filed since has its own say in
// what is a guess.
func Unguess(ctx context.Context, tx *sql.Tx, batch string, doc int64, key string, wrote, before bool) error {
	var filed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history WHERE document_id = ?1 AND field IN ('reread', 'reclassify', 'unsure')
		AND id > (SELECT MIN(id) FROM history WHERE batch = ?2 AND document_id = ?1))`, doc, batch).Scan(&filed); err != nil || filed {
		return err
	}
	if guessed, err := GuessRow(ctx, tx, doc, key); err != nil || guessed != wrote {
		return err
	}
	return SetGuessRow(ctx, tx, doc, key, before)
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
// as the person has now said it is right.
func (e *editor) answer(d *docState, key string) error {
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
