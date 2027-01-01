package store

// Where a sender's papers print the account. A person who says which number on
// a paper is its account says where it stands too, and the sender's other papers
// have theirs in the same place. Nothing of it is stored: the papers that people
// answered are read again each time, so that an answer undone or put right
// leaves nothing behind.

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/idmatch"
)

const (
	// placeWords is how many words of a line tell a place on it.
	placeWords = 6
	// taughtBy is how many of a sender's answered papers are read, the latest,
	// and taughtPages how many pages of each: every new paper reads them again.
	taughtBy, taughtPages = 10, 4
)

// place is where on a line an ID is printed, right after these words, and the
// form it is printed in there.
type place struct{ words, form string }

// places are those a person pointed out, by form and then by words.
type places map[string]map[string]bool

func (p places) add(at place) {
	if p[at.form] == nil {
		p[at.form] = map[string]bool{}
	}
	p[at.form][at.words] = true
}

// kindOf is '9' for a digit, 'A' for a letter, a space or a dash for each kind
// of those, and any other character as it is.
func kindOf(r rune) rune {
	switch {
	case unicode.IsDigit(r):
		return '9'
	case unicode.IsLetter(r):
		return 'A'
	case unicode.Is(unicode.Zs, r):
		return ' '
	case unicode.Is(unicode.Pd, r) || r == '−':
		return '-'
	}
	return r
}

// formsOf are the forms in which an ID printed as id is looked for: its groups
// parted as they are there, or by nothing. Another grouping may be another
// number, or a date beside one.
func formsOf(id string) []string {
	form := strings.Map(kindOf, id)
	if whole := idmatch.Norm(form); whole != form {
		return []string{form, whole}
	}
	return []string{form}
}

var (
	aGroup = regexp.MustCompile(`[\p{L}\p{M}\p{N}]+`)
	// goesOn matches what follows a number that is only the start of a longer
	// one, or of a date or an amount. A tab begins another column.
	goesOn = regexp.MustCompile(`^(?:[\p{Zs}.,:]\d|\p{Zs}\p{Lu}(?:[^\p{L}\p{M}\p{N}]|$)|[/_+\p{Pd}−]\p{L}|\p{Zs}?[/_+\p{Pd}−]\p{Zs}?\d)`)
	// lettered matches a lone letter that makes one ID with the number after it. A
	// small one before a space is a word, and the º of “n.º” no letter.
	lettered = regexp.MustCompile(`^(?:\p{Lu}\p{Zs}+|[^ºª]\p{Zs}?[/_+\p{Pd}−]\p{Zs}?)$`)
)

// idAt is what line prints from byte at on, however its groups are parted, where
// as makes want of its letters and digits and it is no part of something longer,
// else "".
func idAt(line string, at int, want string, as func(norm string) string) string {
	for i, r := range line[at:] {
		if r == utf8.RuneError || r == '\t' {
			return ""
		}
		end := at + i + utf8.RuneLen(r)
		is := as(idmatch.Norm(line[at:end]))
		if !strings.HasPrefix(want, is) {
			return ""
		}
		if is != want {
			continue
		}
		if goesOn.MatchString(line[end:]) || !idmatch.Printed(line, line[at:end]) {
			return ""
		}
		return line[at:end]
	}
	return ""
}

// spots calls found with every place in text right after a word on its line
// where an ID may begin. words are those before it.
func spots(text string, found func(line string, at int, words func() string)) {
	for line := range strings.Lines(text) {
		if !strings.ContainsFunc(line, unicode.IsDigit) {
			continue
		}
		var words []string
		after, lone := false, -1 // whether the group before is a word, and where a lone letter is
		for _, g := range aGroup.FindAllStringIndex(line, -1) {
			if after && (lone < 0 || !lettered.MatchString(line[lone:g[0]])) {
				found(line, g[0], func() string { return db.Fold(strings.Join(words, " ")) })
			}
			group := line[g[0]:g[1]]
			after, lone = !strings.ContainsFunc(group, unicode.IsDigit), -1
			if utf8.RuneCountInString(group) == 1 {
				lone = g[0]
			} else if after {
				words = append(words, group)
				words = words[max(0, len(words)-placeWords):]
			}
		}
	}
}

// each calls found with every ID that text prints at the places, however its
// groups are parted, and whether that is in a form learnt there.
func (p places) each(text string, found func(id, words string, inForm bool)) {
	spots(text, func(line string, at int, words func() string) {
		for form, of := range p {
			if idmatch.Norm(form) != form {
				continue // its ungrouped one is there too
			}
			id := idAt(line, at, form, func(norm string) string { return strings.Map(kindOf, norm) })
			if id == "" {
				continue
			}
			if said := words(); of[said] {
				found(id, said, p[strings.Map(kindOf, id)][said])
			}
		}
	})
}

// spotted is what a document prints at the places: the ID there in a form
// learnt, and whether another stands at one of them too, in whatever form.
type spotted struct {
	id, norm string
	several  bool
}

// look adds what one page prints at the places, and reports whether it does.
func (s *spotted) look(p places, page string) (any bool) {
	p.each(page, func(id, _ string, inForm bool) {
		norm := idmatch.Norm(id)
		s.several = s.several || s.norm != "" && norm != s.norm
		if s.norm, any = norm, true; inForm && s.id == "" {
			s.id = id
		}
	})
	return any
}

// learn adds the places at which text prints id.
func (p places) learn(text, id string) {
	if !idmatch.Searchable(id) {
		return
	}
	norm := idmatch.Norm(id)
	spots(text, func(line string, at int, words func() string) {
		as := idAt(line, at, norm, func(norm string) string { return norm })
		if as == "" {
			return
		}
		if said := words(); aWord.MatchString(said) {
			for _, form := range formsOf(as) {
				p.add(place{said, form})
			}
		}
	})
}

// drop takes away what is learnt of a place.
func (p places) drop(words string) {
	for form, of := range p {
		if delete(of, words); len(of) == 0 {
			delete(p, form)
		}
	}
}

// taught reads, from the latest papers of the sender on which a person said what
// a is, the places that lead to the right ID on every one of them. Claude's
// changes teach nothing, and neither does except.
func taught(ctx context.Context, tx *sql.Tx, a attributes.Attribute, sender, except int64) (places, error) {
	type answer struct {
		doc     int64
		printed string
		text    string
	}
	//nolint:gosec // the condition is fixed text
	rows, err := tx.QueryContext(ctx, `SELECT d.id, COALESCE(v.printed, '') FROM documents d
		JOIN document_by_hand b ON b.document_id = d.id AND b.attribute_id = ?1
		LEFT JOIN document_values v ON v.document_id = d.id AND v.attribute_id = ?1
		WHERE d.sender_id = ?2 AND d.id <> ?3 AND NOT EXISTS (SELECT 1 FROM history h WHERE h.via_claude = 1
			AND h.id = (SELECT MAX(id) FROM history WHERE document_id = d.id AND field = ?4 AND undone_at IS NULL))
			AND NOT `+Guessed("d.id", "'sender'")+`
		ORDER BY d.id DESC LIMIT ?5`, a.ID, sender, except, a.Key, taughtBy)
	if err != nil {
		return nil, err
	}
	var answers []answer
	for rows.Next() {
		var x answer
		if err := rows.Scan(&x.doc, &x.printed); err != nil {
			_ = rows.Close()
			return nil, err
		}
		answers = append(answers, x)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	out := places{}
	for i := range answers {
		x := &answers[i]
		pages, err := column[string](ctx, tx, "SELECT text FROM pages WHERE document_id = ? ORDER BY page LIMIT ?", x.doc, taughtPages)
		if err != nil {
			return nil, err
		}
		x.text = strings.Join(pages, "\n")
		out.learn(x.text, x.printed)
	}
	for _, x := range answers {
		var wrong []string
		out.each(x.text, func(id, words string, _ bool) {
			// A person may have typed right what the scan misread there.
			misread := idmatch.Near(id, x.printed) && !idmatch.Printed(x.text, x.printed)
			if !sameEnd(id, x.printed) && !misread {
				wrong = append(wrong, words)
			}
		})
		for _, words := range wrong {
			out.drop(words)
		}
	}
	return out, nil
}

// sameEnd reports whether two IDs are one, or one the end of the other, as an
// account's number is of its IBAN.
func sameEnd(a, b string) bool {
	a, b = idmatch.Norm(a), idmatch.Norm(b)
	return a == b || min(len(a), len(b)) >= 6 && (strings.HasSuffix(a, b) || strings.HasSuffix(b, a))
}

// PlacedAccount is the ID that the document prints where people pointed it out
// on the sender's other papers, and the account that has it, 0 for a new one. It
// is "" where nobody did, where the place holds none or several, and where a
// person should look: at a number that may be misread or have a known account
// under another writing, at an account that only others' papers are on, and at a
// document that a person took back.
func PlacedAccount(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc int64) (id string, value int64, err error) {
	var sender sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT IIF("+Guessed("documents.id", "'sender'")+", NULL, sender_id) FROM documents WHERE id = ?", doc).Scan(&sender); err != nil || !sender.Valid {
		return "", 0, err
	}
	where, err := taught(ctx, tx, a, sender.Int64, doc)
	if err != nil || len(where) == 0 {
		return "", 0, err
	}
	return where.account(ctx, tx, a, sender.Int64, doc)
}

func (p places) account(ctx context.Context, tx *sql.Tx, a attributes.Attribute, sender, doc int64) (id string, value int64, err error) {
	if undone, err := accountTakenBack(ctx, tx, a, doc); err != nil || undone {
		return "", 0, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT text, source FROM pages WHERE document_id = ? ORDER BY page", doc)
	if err != nil {
		return "", 0, err
	}
	var there spotted
	scanned := false
	for rows.Next() {
		var text, source string
		if err := rows.Scan(&text, &source); err != nil {
			_ = rows.Close()
			return "", 0, err
		}
		if there.look(p, text) && source == "ai" {
			scanned = true
		}
	}
	id = there.id
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || id == "" || there.several || idmatch.BadIBAN(id) {
		return "", 0, err
	}

	err = tx.QueryRowContext(ctx, "SELECT value_id FROM attribute_ids WHERE attribute_id = ? AND norm = ?", a.ID, idmatch.Norm(id)).Scan(&value)
	if err == nil {
		if others, err := OnlyOthers(ctx, tx, a, doc, value); err != nil || others {
			return "", 0, err
		}
		return id, value, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", 0, err
	}
	known, err := column[string](ctx, tx, "SELECT norm FROM attribute_ids WHERE attribute_id = ?", a.ID)
	if err != nil || slices.ContainsFunc(known, func(k string) bool { return sameEnd(k, id) }) {
		return "", 0, err
	}
	if scanned && slices.ContainsFunc(known, func(k string) bool { return idmatch.Near(k, id) }) {
		if again, err := p.again(ctx, tx, sender, doc, id); err != nil || !again {
			return "", 0, err
		}
	}
	return id, 0, nil
}

// again reports whether another live paper of the sender prints id at the
// places: two are not misread alike.
func (p places) again(ctx context.Context, tx *sql.Tx, sender, doc int64, id string) (bool, error) {
	//nolint:gosec // the condition is fixed text
	rows, err := tx.QueryContext(ctx, `SELECT p.text FROM documents d JOIN pages p ON p.document_id = d.id
		WHERE d.sender_id = ? AND d.id <> ? AND d.trashed_at IS NULL AND NOT `+Guessed("d.id", "'sender'"), sender, doc)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return false, err
		}
		yes := false
		p.each(text, func(x, _ string, _ bool) { yes = yes || idmatch.Norm(x) == idmatch.Norm(id) })
		if yes {
			return true, nil
		}
	}
	return false, rows.Err()
}

// OnlyOthers reports whether papers are on the account and none of them is from
// the sender of the document, guesses not counted.
func OnlyOthers(ctx context.Context, tx *sql.Tx, a attributes.Attribute, doc, value int64) (yes bool, err error) {
	// A guessed sender vouches for no account, and is vouched for by none.
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(o.sender_id = d.sender_id AND NOT `+Guessed("d.id", "'sender'")+`) = 0, 0)
		FROM documents d, document_values v JOIN documents o ON o.id = v.document_id
		WHERE d.id = ?1 AND d.sender_id IS NOT NULL AND v.attribute_id = ?2 AND v.value_id = ?3 AND o.id <> ?1 AND o.sender_id IS NOT NULL
			AND NOT `+Guessed("o.id", "'sender'")+` AND NOT `+Guessed("o.id", "?4"),
		doc, a.ID, value, a.Key).Scan(&yes)
	return yes, err
}

const accountRead = "Read where this sender prints it, as answered"

// learnAccounts files, once the edit r of a document is saved, the sender's
// other documents that wait only for the account that r gave this one, and that
// print theirs in the same place. They and the edit are then one batch.
func (e *editor) learnAccounts(id int64, r api.PatchRequest) error {
	if e.p.ViaClaude {
		return nil
	}
	set, err := e.attrs()
	if err != nil || !set.On("sender") {
		return err
	}
	for _, a := range set {
		c, ok := r.Attributes[a.Key]
		if !ok || !a.On() || a.Kind != attributes.ID || clears(c) {
			continue
		}
		if err := e.learnAccount(id, a); err != nil {
			return err
		}
	}
	return nil
}

func (e *editor) learnAccount(id int64, a attributes.Attribute) error {
	waiting, err := column[int64](e.ctx, e.tx, `SELECT id FROM documents WHERE sender_id = (SELECT sender_id FROM documents WHERE id = ?1 AND NOT `+
		Guessed("documents.id", "'sender'")+`)
		AND id <> ?1 AND status = 'needs_look' AND doubt = 1 AND trashed_at IS NULL AND NOT `+Guessed("documents.id", "'sender'")+` ORDER BY id`, id)
	if err != nil {
		return err
	}
	var where places
	for _, other := range waiting {
		d, err := e.load(other, authz.Live)
		if errors.Is(err, ErrNotFound) {
			continue // out of the person's sight
		}
		if err != nil {
			return err
		}
		doubts, alone, err := e.waitsFor(d)
		if err != nil {
			return err
		}
		if !alone || doubts[0].Field != a.Key || !reasonOf(d.reason, doubts[0]) {
			continue
		}
		sender := d.ids["sender"].Int64
		if where == nil {
			if where, err = taught(e.ctx, e.tx, a, sender, 0); err != nil {
				return err
			}
		}
		given, _, err := where.account(e.ctx, e.tx, a, sender, other)
		if err != nil {
			return err
		}
		if given == "" {
			continue
		}
		if err := e.fileWithAccount(d, a, given); err != nil {
			return err
		}
	}
	return nil
}

// accountTakenBack reports whether a person undid the account that an answer had
// filed the document with, which is then theirs to say. Undone together with
// that answer, or after it, it is not.
func accountTakenBack(ctx context.Context, tx *sql.Tx, a attributes.Attribute, id int64) (yes bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM history h
		WHERE h.document_id = ? AND h.field = ? AND h.note IS NOT NULL AND h.undone_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM history a
			WHERE a.batch = h.batch AND a.document_id <> h.document_id AND a.note IS NULL AND a.field IN (h.field, 'confirmed') AND a.undone_at <= h.undone_at))`,
		id, a.Key).Scan(&yes)
	return yes, err
}

// fileWithAccount files d, which waits only for its account, with the one that
// has the ID it prints. Undoing its one entry asks again.
func (e *editor) fileWithAccount(d *docState, a attributes.Attribute, id string) error {
	if e.batch == "" {
		e.batch = NewBatch()
		for _, hid := range e.wrote {
			if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET batch = ? WHERE id = ?", e.batch, hid); err != nil {
				return err
			}
		}
	}
	before, err := e.state(d.id, a)
	if err != nil {
		return err
	}
	put, err := e.changeAccount(d, a, api.AttributeChange{ID: &id})
	if err != nil {
		return err
	}
	if put.nameRef, err = e.account(d.id, a); err != nil {
		return err
	}
	if err := e.log(d.id, a.Key, jsonArg(before), jsonArg(marshal(put))); err != nil {
		return err
	}
	if err := e.markReady(d.id); err != nil {
		return err
	}
	e.kept = nil
	if err := e.logSettled(d.id, a.Key, jsonString(d.reason)); err != nil {
		return err
	}
	if _, err := e.tx.ExecContext(e.ctx, "UPDATE history SET note = ? WHERE id = (SELECT MAX(id) FROM history WHERE document_id = ? AND field = ?)",
		accountRead, d.id, a.Key); err != nil {
		return err
	}
	return e.finish(d)
}
