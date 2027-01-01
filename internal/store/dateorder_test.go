package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
)

const stampLine = "Letter of thanks\nRECEIVED 04/02/2022 by post"

// stamped adds a document of sender 10 with this text, which waits only to be
// told whether its date is 2 April or 4 February 2022: guess is the one it has.
// more is run on it, with its id as ?1.
func stamped(t *testing.T, s *Store, id int64, guess, text string, more ...string) int64 {
	t.Helper()
	other, _ := classify.Exchanged(guess)
	for _, q := range append([]string{
		`INSERT INTO documents (id, collection_id, owner_id, title, doc_date, sender_id, status, step, reason, doubts, sha256, source, created_at, updated_at)
			VALUES (?1, 1, 1, 'Letter', '` + guess + `', 10, 'needs_look', 'retry', 'The date reads two ways',
			'[{"field":"date","why":"The date reads two ways","others":[{"value":"` + other + `"}]}]', printf('%064d', ?1), 'upload', 1, 1)`,
		`UPDATE documents SET doubt = 1 WHERE id = ?1`,
		`INSERT INTO pages (document_id, page, text, source) VALUES (?1, 1, '` + text + `', 'ai')`,
	}, more...) {
		if _, err := s.db.W.Exec(q, id); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return id
}

func dated(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	s.Now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC) }
	return s
}

// answer says, as p does on the Review card, which date a document has.
func answer(t *testing.T, s *Store, p authz.Principal, id int64, date string) api.DocumentResponse {
	t.Helper()
	out, err := s.Edit(context.Background(), p, id, api.PatchRequest{Date: &date, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// arrives is what the pipeline does with a document that it left waiting.
func arrives(t *testing.T, s *Store, id int64) string {
	t.Helper()
	err := s.db.Write(context.Background(), func(tx *sql.Tx) error {
		return SettleDateOrder(context.Background(), tx, authz.Principal{Perms: authz.View | authz.Edit, AllCollections: true}, id, s.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	return filedNow(t, s, id)
}

func filedNow(t *testing.T, s *Store, id int64) string {
	t.Helper()
	return one[string](t, s, "SELECT status || ' ' || COALESCE(doc_date, '') FROM documents WHERE id = ?", id)
}

// everything is all that undoing an answer has to bring back.
func everything(t *testing.T, s *Store) string {
	t.Helper()
	return one[string](t, s, `SELECT group_concat(id || status || step || reason || doubts || doubt || COALESCE(doc_date, '') || set_by_person, char(10)) FROM documents`) +
		one[string](t, s, "SELECT COUNT(*) FROM date_answers")
}

const (
	april, february           = "2022-04-02", "2022-02-04"
	waitsApril, waitsFebruary = "needs_look " + april, "needs_look " + february
	isApril, isFebruary       = "ready " + april, "ready " + february
)

func TestAnAnswerFilesTheSendersPapersPrintedAlikeAndOneUndoTakesAllOfItBack(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct{ says, is string }{
		"as it was read": {april, isApril},
		"the other way":  {february, isFebruary},
	} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			stamped(t, s, 101, april, stampLine)
			stamped(t, s, 102, april, "Another one\nReceived 04/02/2022  by post")
			stamped(t, s, 103, february, stampLine)
			stamped(t, s, 110, april, "Dated 04/02/2022")
			stamped(t, s, 111, april, stampLine, `UPDATE documents SET sender_id = 11 WHERE id = ?1`)
			stamped(t, s, 112, april, stampLine, `UPDATE documents SET doubts = json_insert(doubts, '$[#]', json('{"field":"tag","why":"Two fit"}')) WHERE id = ?1`)
			stamped(t, s, 113, april, stampLine, `UPDATE documents SET missed_pages = '[2]' WHERE id = ?1`)
			stamped(t, s, 114, april, stampLine, `UPDATE documents SET status = 'ready' WHERE id = ?1`)
			stamped(t, s, 115, april, stampLine, `UPDATE documents SET reason = 'The name on it is smudged' WHERE id = ?1`, `UPDATE documents SET doubt = 1 WHERE id = ?1`)
			was := everything(t, s)

			got := answer(t, s, boss, 101, c.says)
			if o := got.FiledAlong; o == nil || o.Others != 2 || *o.DayFirst != (c.says == february) {
				t.Fatalf("filed_along = %+v", o)
			}
			for id, want := range map[int64]string{101: c.is, 102: c.is, 103: c.is,
				110: waitsApril, 111: waitsApril, 112: waitsApril, 113: waitsApril, 114: isApril, 115: waitsApril} {
				if now := filedNow(t, s, id); now != want {
					t.Errorf("document %d is %q, want %q", id, now, want)
				}
			}
			for _, id := range []int64{102, 103} {
				doc, err := s.Get(ctx, boss, id)
				if err != nil {
					t.Fatal(err)
				}
				if h := doc.History; len(h) != 1 || h[0].Who != "Alex" || !h[0].CanUndo || !strings.Contains(h[0].What, "as answered for this sender") {
					t.Errorf("history of %d: %+v", id, h)
				}
			}

			out, err := s.UndoBatch(ctx, boss, got.FiledAlong.Batch)
			if err != nil || out.Count != 3 {
				t.Fatalf("undone %d, %v", out.Count, err)
			}
			if now := everything(t, s); now != was {
				t.Errorf("undone it is\n%s\nwant\n%s", now, was)
			}
			if doc, err := s.Get(ctx, boss, 101); err != nil || doc.FiledAlong != nil {
				t.Errorf("still offered: %+v, %v", doc.FiledAlong, err)
			}
		})
	}
}

func TestAnAnswerNeitherChangesNorCountsWhatThePersonMayNotSee(t *testing.T) {
	s := dated(t)
	stamped(t, s, 101, april, stampLine)
	stamped(t, s, 102, april, stampLine)
	stamped(t, s, 103, april, stampLine, `UPDATE documents SET collection_id = 2, owner_id = 2 WHERE id = ?1`)
	if o := answer(t, s, boss, 101, april).FiledAlong; o == nil || o.Others != 1 {
		t.Errorf("filed_along = %+v", o)
	}
	if now := filedNow(t, s, 103); now != waitsApril {
		t.Errorf("the hidden document is %q", now)
	}
	seen, err := s.Get(context.Background(), authz.Principal{UserID: 3, Collections: []int64{1}, Perms: authz.View}, 101)
	if err != nil || seen.FiledAlong != nil {
		t.Errorf("a reader who cannot undo is offered %+v, %v", seen.FiledAlong, err)
	}
	exec(t, s, `UPDATE documents SET collection_id = 2, owner_id = 2 WHERE id = 102`)
	if doc, err := s.Get(context.Background(), boss, 101); err != nil || doc.FiledAlong != nil {
		t.Errorf("one moved out of sight since is counted: %+v, %v", doc.FiledAlong, err)
	}
}

func TestAPaperThatShowsItsOrderIsNotAskedAbout(t *testing.T) {
	s, id := dated(t), int64(100)
	for name, c := range map[string]struct{ guess, text, want string }{
		"a month over 12 in the form":    {february, stampLine + "\nRECEIVED 04/15/2022 by post", isApril},
		"the month by name":              {april, stampLine + "\nYour visit of 4 February 2022", waitsApril},
		"the year first":                 {february, stampLine + "\n2022-04-02 08:15", waitsFebruary},
		"a day over 12 in the form":      {april, stampLine + "\nRECEIVED 15/02/2022 by post", isFebruary},
		"on the same line":               {april, "From 04/02/2022 to 28/02/2022", isFebruary},
		"a part over 12 in either place": {april, stampLine + "\nRECEIVED 04/15/2022 by post\nRECEIVED 15/02/2022 by post", waitsApril},
		"a day over 12 in another form":  {april, stampLine + "\nDue 28/02/2022", waitsApril},
		"part of a longer number":        {april, stampLine + "\nRECEIVED 15/02/20227 by post", waitsApril},
		"figures that are no date":       {april, stampLine + "\nRECEIVED 45/02/2022 by post", waitsApril},
		"two kinds of stroke in one":     {april, "RECEIVED 04/02/2022 by post, 15-02.2022", waitsApril},
		"printed both ways round":        {april, stampLine + "\nSent 02/04/2022\nRECEIVED 15/02/2022 by post", waitsApril},
		"not printed in figures":         {april, "4 February 2022", waitsApril},
		"no word beside any of the days": {april, "04/02/2022\n28/02/2022", waitsApril},
	} {
		id++
		if now := arrives(t, s, stamped(t, s, id, c.guess, c.text)); now != c.want {
			t.Errorf("%s: it is %q, want %q", name, now, c.want)
		}
	}
}

func TestAnAnswerHoldsForLaterPapersOfTheSenderPrintedInTheSameForm(t *testing.T) {
	s, id := dated(t), int64(101)
	answer(t, s, boss, stamped(t, s, id, april, stampLine), february)
	for name, c := range map[string]struct{ text, more, want string }{
		"the same form":           {"RECEIVED 04/02/2022 by post", "", isFebruary},
		"another form":            {"Dated 04/02/2022", "", waitsApril},
		"dots for strokes":        {"RECEIVED 04.02.2022 by post", "", waitsApril},
		"in another form as well": {stampLine + "\nSigned 04/02/2022", "", waitsApril},
		"alone on a line as well": {stampLine + "\n04/02/2022", "", waitsApril},
		"another sender":          {stampLine, `UPDATE documents SET sender_id = 11 WHERE id = ?1`, waitsApril},
		"no sender":               {stampLine, `UPDATE documents SET sender_id = NULL WHERE id = ?1`, waitsApril},
		"the sender in doubt":     {stampLine, `UPDATE documents SET doubts = json_insert(doubts, '$[#]', json('{"field":"sender","why":"Two fit"}')) WHERE id = ?1`, waitsApril},
		"a third date in doubt":   {stampLine, `UPDATE documents SET doubts = json_insert(doubts, '$[0].others[#]', json('{"value":"2022-05-05"}')) WHERE id = ?1`, isFebruary},
	} {
		more := []string{}
		if c.more != "" {
			more = append(more, c.more)
		}
		id++
		if now := arrives(t, s, stamped(t, s, id, april, c.text, more...)); now != c.want {
			t.Errorf("%s: it is %q, want %q", name, now, c.want)
		}
	}
}

func TestAnAnswerHoldsWhetherTheYearIsPrintedInTwoDigitsOrFour(t *testing.T) {
	for _, c := range []struct{ asked, later, want string }{
		{"Received 4.2.26 by post", "Received 5.3.26 by post", "ready 2026-03-05"},
		{"Received 4.2.26 by post", "Received 05.03.2026 by post", "ready 2026-03-05"},
		{"Received 04.02.2026 by post", "Received 5.3.26 by post", "ready 2026-03-05"},
		{"Received 4.2.26 by post", "Received 5.3.26 by post\nRECEIVED 3.25.26 by post", "ready 2026-03-05"},
		{"Received 4.2.26 by post", "Received 5.3.26.17 by post", "needs_look 2026-05-03"},
	} {
		s := dated(t)
		answer(t, s, boss, stamped(t, s, 101, "2026-04-02", c.asked), "2026-02-04")
		if now := arrives(t, s, stamped(t, s, 102, "2026-05-03", c.later)); now != c.want {
			t.Errorf("%q answered, %q is %q, want %q", c.asked, c.later, now, c.want)
		}
	}
}

func TestAReferenceBesideTheDateIsNoProofOfItsOrder(t *testing.T) {
	for _, line := range []string{
		"Statement date 05/03/2026 Sort code 12-20-30",
		"Statement date 05/03/2026 Ref 11.24.10",
		"Statement date 05/03/26 Sort code 12-20-30",
	} {
		s := dated(t)
		if now := arrives(t, s, stamped(t, s, 101, "2026-05-03", line)); now != "needs_look 2026-05-03" {
			t.Errorf("%q, unanswered, is %q", line, now)
			continue
		}
		answer(t, s, boss, 101, "2026-03-05")
		if now := arrives(t, s, stamped(t, s, 102, "2026-05-03", line)); now != "ready 2026-03-05" {
			t.Errorf("%q, answered, is %q", line, now)
		}
	}
}

func TestADatePrintedInFullGoesByThatFormWhateverAStampPrintsInTwoDigits(t *testing.T) {
	for text, want := range map[string]string{
		"Invoice date 05/03/2026\nPrinted 05/03/26 10:33":                 "ready 2026-03-05",
		"Printed 05/03/26 10:33\nSent 05/03/26\nInvoice date 05/03/2026":  "ready 2026-03-05",
		"Invoice date 05/03/2026\nPrinted 03/05/26 10:33":                 "needs_look 2026-05-03",
		"Invoice date 05/03/2026\nDue 05/03/2026\nPrinted 05/03/26 10:33": "needs_look 2026-05-03",
	} {
		s := dated(t)
		answer(t, s, boss, stamped(t, s, 101, "2026-04-02", "Invoice date 04/02/2026"), "2026-02-04")
		if now := arrives(t, s, stamped(t, s, 102, "2026-05-03", text)); now != want {
			t.Errorf("%q is %q, want %q", text, now, want)
		}
	}
}

func TestADateFiledByAnEarlierAnswerIsAskedAboutOnceThatIsUndone(t *testing.T) {
	ctx := context.Background()
	for name, guess := range map[string]string{"as it was read": february, "the other way": april} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			answer(t, s, boss, stamped(t, s, 101, april, stampLine), february)
			stamped(t, s, 102, guess, stampLine)
			was := everything(t, s)
			if now := arrives(t, s, 102); now != isFebruary {
				t.Fatalf("it is %q", now)
			}
			doc, err := s.Get(ctx, boss, 102)
			if err != nil || len(doc.History) != 1 || doc.History[0].Who != "Archive" {
				t.Fatalf("history = %+v, %v", doc.History, err)
			}
			if one[int](t, s, "SELECT set_by_person FROM documents WHERE id = 102") != 0 {
				t.Error("marked as set by a person")
			}
			if _, err := s.Undo(ctx, boss, doc.History[0].ID); err != nil {
				t.Fatal(err)
			}
			if now := everything(t, s); now != was {
				t.Errorf("undone it is\n%s\nwant\n%s", now, was)
			}
			// Read again, or with another paper answered, it stays the person's to say.
			if now := arrives(t, s, 102); now != "needs_look "+guess {
				t.Errorf("read again it is %q", now)
			}
			answer(t, s, boss, stamped(t, s, 103, april, stampLine), february)
			if now := filedNow(t, s, 102); now != "needs_look "+guess {
				t.Errorf("after another answer it is %q", now)
			}
		})
	}
}

func TestAFormWithOneWordAgainstItIsAlwaysAskedAbout(t *testing.T) {
	ctx := context.Background()
	date := func(id int64, date string) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) {
			if _, err := s.Edit(ctx, boss, id, api.PatchRequest{Date: &date}); err != nil {
				t.Fatal(err)
			}
		}
	}
	ready := `UPDATE documents SET status = 'ready' WHERE id = ?1`
	for name, against := range map[string]func(*testing.T, *Store){
		"an answer the other way": func(t *testing.T, s *Store) {
			// Added since by somebody else, it was not filed by the first answer.
			answer(t, s, boss, stamped(t, s, 120, april, stampLine), april)
		},
		"a filed date put right": func(t *testing.T, s *Store) {
			stamped(t, s, 120, february, stampLine, ready)
			date(120, april)(t, s)
		},
		"its own paper put right": date(101, april),
		"the later paper itself": func(t *testing.T, s *Store) {
			stamped(t, s, 102, april, stampLine+"\nRECEIVED 04/15/2022 by post")
		},
		"a paper that shows it": func(t *testing.T, s *Store) {
			stamped(t, s, 120, "2022-04-02", "RECEIVED 04/15/2022 by post", ready)
		},
		"one that nobody here sees, in the Trash": func(t *testing.T, s *Store) {
			stamped(t, s, 120, april, stampLine+"\nRECEIVED 04/15/2022 by post", ready, `UPDATE documents SET collection_id = 2, owner_id = 2, trashed_at = 1 WHERE id = ?1`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			answer(t, s, boss, stamped(t, s, 101, april, stampLine), february)
			against(t, s)
			if one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 102") == 0 {
				stamped(t, s, 102, april, stampLine)
			}
			if now := arrives(t, s, 102); now != waitsApril {
				t.Errorf("a later paper is %q", now)
			}
			// Nor does another answer settle it for more than its own paper.
			if o := answer(t, s, boss, stamped(t, s, 103, april, stampLine), february).FiledAlong; o != nil {
				t.Errorf("filed_along = %+v", o)
			}
			if now := filedNow(t, s, 102); now != waitsApril {
				t.Errorf("after another answer it is %q", now)
			}
		})
	}
}

func TestAPaperWhoseWordsSayTheOppositeIsLeftWaiting(t *testing.T) {
	for name, tc := range map[string]struct{ says, words, want string }{
		"in words":                       {february, "Meeting of 2 April 2022", waitsApril},
		"month first in words":           {february, "April 2nd, 2022", waitsApril},
		"in ISO form":                    {february, "Printed 2022-04-02", waitsApril},
		"against the other order":        {april, "Meeting of 4 February 2022", waitsApril},
		"agreeing words stop nothing":    {february, "Meeting of 4 February 2022", isFebruary},
		"another date in words does not": {february, "Meeting of 3 April 2022", isFebruary},
		"nor part of a longer number":    {february, "Ref 2022-04-021", isFebruary},
		"in Portuguese":                  {february, "Lisboa, 2 de abril de 2022", waitsApril},
		"in French":                      {february, "Fait le 2 avril 2022", waitsApril},
		"in German":                      {february, "Berlin, den 02. April 2022", waitsApril},
		"in German, shortened":           {february, "2.Apr.2022", waitsApril},
		"in Polish":                      {february, "Kraków, 2 kwietnia 2022 r.", waitsApril},
		"over two lines":                 {february, "Lisboa, 2 de abril\nde 2022", waitsApril},
		"with an ordinal sign":           {february, "Lisboa, 2.º de abril de 2022", waitsApril},
		"with spaces that do not break":  {february, "Fait le 2\u00a0avril\u00a02022", waitsApril},
		"month first in Spanish":         {february, "Abril 2, 2022", waitsApril},
		"the other order in Portuguese":  {april, "Lisboa, 4 de fevereiro de 2022", waitsApril},
		"after another date in words":    {february, "2 March 2022 2 avril 2022", waitsApril},
		"the answered day in French":     {february, "Fait le 4 février 2022", isFebruary},
		"another day in French":          {february, "Fait le 12 avril 2022", isFebruary},
		"another year in French":         {february, "Fait le 2 avril 2021", isFebruary},
		"another month in English":       {february, "Meeting of 2 March 2022, not March 2, 2022", isFebruary},
		"an ordinary paper": {february, "Page 1 of 2\n\nExample Council 2022\nFlat 2, 12 Example Street\nPlease send 2 copies of this letter by 30 June 2022.\n" +
			"Your permit A2 was renewed in 2022 for 2 years.", isFebruary},
	} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			text := stampLine + "\n" + tc.words
			stamped(t, s, 102, april, text)
			answer(t, s, boss, stamped(t, s, 101, april, stampLine), tc.says)
			if now := filedNow(t, s, 102); now != tc.want {
				t.Errorf("filed along it is %q, want %q", now, tc.want)
			}
			if now := arrives(t, s, stamped(t, s, 103, april, text)); now != tc.want {
				t.Errorf("a later paper is %q, want %q", now, tc.want)
			}
		})
	}
	// Nor does another date of its own in the same form file it against its words.
	s := dated(t)
	if now := arrives(t, s, stamped(t, s, 102, april, stampLine+"\nRECEIVED 15/02/2022 by post\nMeeting of 2 April 2022")); now != waitsApril {
		t.Errorf("shown one order and told the other it is %q", now)
	}
}

func TestOnlyAPersonsAnswerToTheQuestionIsLearnt(t *testing.T) {
	ctx := context.Background()
	claude := boss
	claude.ViaClaude = true
	title, feb, may := "A letter", february, "2022-05-05"
	for name, say := range map[string]func(s *Store) error{
		"Claude's":         func(s *Store) error { _, err := s.Edit(ctx, claude, 101, api.PatchRequest{Confirm: true}); return err },
		"another detail's": func(s *Store) error { _, err := s.Edit(ctx, boss, 101, api.PatchRequest{Title: &title}); return err },
		"about another detail, that files it": func(s *Store) error {
			was := "Letter"
			_, err := s.Edit(ctx, boss, 101, api.PatchRequest{Title: &title, Seen: &api.Seen{Title: &was}, Confirm: true})
			return err
		},
		"a third date": func(s *Store) error {
			_, err := s.Edit(ctx, boss, 101, api.PatchRequest{Date: &may, Confirm: true})
			return err
		},
		"a correction, unasked": func(s *Store) error { _, err := s.Edit(ctx, boss, 101, api.PatchRequest{Date: &feb}); return err },
	} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			stamped(t, s, 101, april, stampLine)
			stamped(t, s, 102, april, stampLine)
			if err := say(s); err != nil {
				t.Fatal(err)
			}
			if status := one[string](t, s, "SELECT status FROM documents WHERE id = 101"); status != "ready" {
				t.Fatalf("the document itself is %q", status)
			}
			if now := arrives(t, s, 102); now != waitsApril {
				t.Errorf("the other is %q", now)
			}
		})
	}
}

func TestAnAnswerAboutTheOrderPassesBetweenPapersThatOfferAThirdDateWhichStaysAGuess(t *testing.T) {
	const may = "2022-05-06"
	for name, c := range map[string]struct{ says, other string }{
		"the other way":  {february, isFebruary},
		"as it was read": {april, isApril},
		"the third date": {may, waitsApril},
	} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			for _, id := range []int64{101, 102} {
				stamped(t, s, id, april, stampLine+"\nPay by 06/05/2022",
					`UPDATE documents SET doubts = json_insert(doubts, '$[0].others[#]', json('{"value":"`+may+`"}')) WHERE id = ?1`)
			}
			was := everything(t, s)
			got := answer(t, s, boss, 101, c.says)
			if now := filedNow(t, s, 102); now != c.other {
				t.Errorf("the other is %q, want %q", now, c.other)
			}
			if got.FiledAlong == nil {
				return
			}
			doc, err := s.Get(context.Background(), boss, 102)
			if err != nil {
				t.Fatal(err)
			}
			if h := doc.History; guesses(t, s, 102) != "date" || len(h) != 2 || h[0].What != "Wasn’t sure of date, so used its best guess" || !strings.HasSuffix(h[1].What, "as answered for this sender") {
				t.Errorf("guesses %q, history %+v", guesses(t, s, 102), h)
			}
			if _, err := s.UndoBatch(context.Background(), boss, got.FiledAlong.Batch); err != nil {
				t.Fatal(err)
			}
			if now := everything(t, s); now != was {
				t.Errorf("undone it is\n%s\nwant\n%s", now, was)
			}
			if got := guesses(t, s, 102); got != "" {
				t.Errorf("undone, guesses %q", got)
			}
		})
	}
}

func TestADateFiledAlongAsAGuessIsOneAgainOnceAPersonsIsUndone(t *testing.T) {
	s, may := dated(t), "2022-05-06"
	for _, id := range []int64{101, 102} {
		stamped(t, s, id, april, stampLine,
			`UPDATE documents SET doubts = json_insert(doubts, '$[0].others[#]', json('{"value":"`+may+`"}')) WHERE id = ?1`)
	}
	answer(t, s, boss, 101, february)
	if _, err := s.Edit(context.Background(), boss, 102, api.PatchRequest{Date: &may}); err != nil {
		t.Fatal(err)
	}
	takeBack(t, s, 102, "date")
	if now, got := filedNow(t, s, 102), guesses(t, s, 102); now != isFebruary || got != "date" {
		t.Errorf("it is %q, guesses %q", now, got)
	}
}

func TestUndoingAnAcceptanceLeavesAGuessThatAnEarlierUndoBroughtBack(t *testing.T) {
	s := dated(t)
	stamped(t, s, 101, april, "A letter")
	exec(t, s, `INSERT INTO history (document_id, at, field, old, new, was_set, was_guess) VALUES (101, 1, 'date', '"`+february+`"', '"`+april+`"', 0, 1)`)
	if _, err := s.Edit(context.Background(), boss, 101, api.PatchRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	takeBack(t, s, 101, "date")
	takeBack(t, s, 101, "confirmed")
	if now, got := filedNow(t, s, 101), guesses(t, s, 101); now != waitsFebruary || got != "date" {
		t.Errorf("it is %q, guesses %q", now, got)
	}
}

func TestUndoingOnePartOfAnAnswerIsEnoughToAskAgain(t *testing.T) {
	ctx := context.Background()
	for _, id := range []int64{101, 102} {
		t.Run(fmt.Sprint(id), func(t *testing.T) {
			s := dated(t)
			stamped(t, s, 102, april, stampLine)
			answer(t, s, boss, stamped(t, s, 101, april, stampLine), april)
			if _, err := s.Undo(ctx, boss, one[int64](t, s, "SELECT id FROM history WHERE document_id = ? AND field = 'confirmed'", id)); err != nil {
				t.Fatal(err)
			}
			if now := arrives(t, s, stamped(t, s, 103, april, stampLine)); now != waitsApril {
				t.Errorf("a later paper is %q", now)
			}
		})
	}
}

func TestAnAnswerThatGoesWithItsPaperDoesNotLeaveTheOtherOneStanding(t *testing.T) {
	s := dated(t)
	answer(t, s, boss, stamped(t, s, 101, april, stampLine), february)
	answer(t, s, boss, stamped(t, s, 102, april, stampLine), april)
	exec(t, s, "DELETE FROM documents WHERE id = 102")
	if now := arrives(t, s, stamped(t, s, 103, april, stampLine)); now != waitsApril {
		t.Errorf("a later paper is %q", now)
	}
}

// takeBack undoes the last entry of this field on a document, alone.
func takeBack(t *testing.T, s *Store, id int64, field string) {
	t.Helper()
	if _, err := s.Undo(context.Background(), boss, one[int64](t, s, "SELECT MAX(id) FROM history WHERE document_id = ? AND field = ? AND undone_at IS NULL", id, field)); err != nil {
		t.Fatal(err)
	}
}

func TestAHeldPaperIsNotFiledByTheOrderOfItsDate(t *testing.T) {
	const hold = `UPDATE documents SET held = 1 WHERE id = ?1`
	for name, c := range map[string]struct {
		text string
		file func(*testing.T, *Store)
	}{
		"an answer about another paper": {stampLine, func(t *testing.T, s *Store) {
			stamped(t, s, 101, april, stampLine)
			answer(t, s, boss, 101, april)
		}},
		"the order it shows itself": {stampLine + "\nRECEIVED 15/02/2022 by post", func(t *testing.T, s *Store) { arrives(t, s, 102) }},
	} {
		s := dated(t)
		stamped(t, s, 102, april, c.text, hold)
		c.file(t, s)
		if now := filedNow(t, s, 102); now != waitsApril {
			t.Errorf("%s: it is %q", name, now)
		}
		if n := one[int](t, s, "SELECT COUNT(*) FROM history WHERE document_id = 102"); n != 0 {
			t.Errorf("%s: %d entries", name, n)
		}
	}
}

func TestAcceptingTheDateThatIsShownIsAnAnswer(t *testing.T) {
	s, seen := dated(t), april
	stamped(t, s, 101, april, stampLine)
	stamped(t, s, 102, february, stampLine)
	if _, err := s.Edit(context.Background(), boss, 101, api.PatchRequest{Seen: &api.Seen{Date: &seen}, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if now := filedNow(t, s, 102); now != isApril {
		t.Errorf("the other is %q", now)
	}
}

func TestAPaperTakenBackAloneStaysWithThePersonAndItsAnswerSpeaksAgainstAnOppositeOne(t *testing.T) {
	s := dated(t)
	stamped(t, s, 102, april, stampLine)
	first := answer(t, s, boss, stamped(t, s, 101, april, stampLine), february)
	takeBack(t, s, 102, "date")
	stamped(t, s, 104, april, stampLine)
	if o := answer(t, s, boss, stamped(t, s, 103, april, stampLine), april).FiledAlong; o != nil {
		t.Errorf("the opposite answer filed %+v", o)
	}
	if now := filedNow(t, s, 104); now != waitsApril {
		t.Errorf("after the opposite answer another paper is %q", now)
	}

	// The same answer again files the others, but not that one, not even with the first answer taken back since.
	takeBack(t, s, 103, "confirmed")
	for _, id := range []int64{105, 106} {
		answer(t, s, boss, stamped(t, s, id, april, stampLine), february)
		if one, other := filedNow(t, s, 102), filedNow(t, s, 104); one != waitsApril || other != isFebruary {
			t.Errorf("after the same answer it is %q, want %q, and the other %q, want %q", one, waitsApril, other, isFebruary)
		}
		s.Now = func() time.Time { return time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC) }
		if id == 105 {
			if _, err := s.UndoBatch(context.Background(), boss, first.FiledAlong.Batch); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestAPaperTakenBackAloneStaysWhateverElseOfTheAnsweredPaperIsUndone(t *testing.T) {
	s := dated(t)
	title, feb := "A letter", february
	stamped(t, s, 101, april, stampLine)
	stamped(t, s, 102, april, stampLine)
	if _, err := s.Edit(context.Background(), boss, 101, api.PatchRequest{Title: &title, Date: &feb, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	takeBack(t, s, 101, "title")
	takeBack(t, s, 102, "date")
	answer(t, s, boss, stamped(t, s, 103, april, stampLine), february)
	if now := filedNow(t, s, 102); now != waitsApril {
		t.Errorf("after another answer it is %q", now)
	}
}

func TestAPaperTakenBackAloneStaysWhileTheAnsweredOneIsFiled(t *testing.T) {
	title, seen, feb := "A letter", april, february
	accepted := api.PatchRequest{Title: &title, Type: &api.SetRef{Name: "Notice"}, Seen: &api.Seen{Date: &seen}, Confirm: true}
	given := api.PatchRequest{Type: &api.SetRef{Name: "Notice"}, Date: &feb, Confirm: true}
	for name, c := range map[string]struct {
		says   api.PatchRequest
		undone []string // of the answered paper, before the other is taken back
		again  string   // the same answer, given on a third paper
		want   string
	}{
		"one of two corrections undone":        {accepted, []string{"title"}, april, waitsFebruary},
		"both undone":                          {accepted, []string{"title", "type"}, april, isApril},
		"the date undone, not what was beside": {given, []string{"date"}, february, isFebruary},
	} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			stamped(t, s, 101, april, stampLine)
			stamped(t, s, 102, february, stampLine)
			if _, err := s.Edit(context.Background(), boss, 101, c.says); err != nil {
				t.Fatal(err)
			}
			for _, field := range c.undone {
				takeBack(t, s, 101, field)
			}
			takeBack(t, s, 102, one[string](t, s, "SELECT field FROM history WHERE document_id = 102 AND note IS NOT NULL"))
			answer(t, s, boss, stamped(t, s, 103, april, stampLine), c.again)
			if now := filedNow(t, s, 102); now != c.want {
				t.Errorf("after the same answer it is %q, want %q", now, c.want)
			}
		})
	}
}

func TestAnAnswerTakenBackWholeCanBeGivenAgain(t *testing.T) {
	s := dated(t)
	stamped(t, s, 102, april, stampLine)
	got := answer(t, s, boss, stamped(t, s, 101, april, stampLine), april)
	if _, err := s.UndoBatch(context.Background(), boss, got.FiledAlong.Batch); err != nil {
		t.Fatal(err)
	}
	if o := answer(t, s, boss, 101, february).FiledAlong; o == nil || o.Others != 1 || filedNow(t, s, 102) != isFebruary {
		t.Errorf("filed_along = %+v, the other is %q", o, filedNow(t, s, 102))
	}
}

func TestTheOthersCanBeTakenBackAfterTheAnsweredPaperChanged(t *testing.T) {
	ctx := context.Background()
	date := func(id int64, date string) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) {
			if _, err := s.Edit(ctx, boss, id, api.PatchRequest{Date: &date}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, change := range map[string]func(*testing.T, *Store){
		"undone":          func(t *testing.T, s *Store) { takeBack(t, s, 101, "date") },
		"corrected":       date(101, april),
		"another date":    date(101, "2022-05-05"),
		"answered anew":   func(t *testing.T, s *Store) { takeBack(t, s, 101, "date"); answer(t, s, boss, 101, april) },
		"one put right":   date(103, "2022-05-05"),
		"its title alone": func(t *testing.T, s *Store) { takeBack(t, s, 101, "title") },
	} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			stamped(t, s, 101, april, stampLine)
			stamped(t, s, 102, april, stampLine)
			stamped(t, s, 103, april, stampLine)
			title, feb := "A letter", february
			if _, err := s.Edit(ctx, boss, 101, api.PatchRequest{Title: &title, Date: &feb, Confirm: true}); err != nil {
				t.Fatal(err)
			}
			change(t, s)
			want := 2
			if name == "one put right" {
				want = 1
			}
			doc, err := s.Get(ctx, boss, 101)
			if err != nil || doc.FiledAlong == nil || doc.FiledAlong.Others != want || !*doc.FiledAlong.DayFirst {
				t.Fatalf("filed_along = %+v, %v, want %d others", doc.FiledAlong, err, want)
			}
			if against := doc.Date == april; doc.FiledAlong.Against != against {
				t.Errorf("dated %s, against = %v", doc.Date, doc.FiledAlong.Against)
			}
			s.Now = func() time.Time { return time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC) }
			if _, err := s.UndoBatch(ctx, boss, doc.FiledAlong.Batch); err != nil {
				t.Fatal(err)
			}
			if now := filedNow(t, s, 102); now != waitsApril {
				t.Errorf("taken back, the other is %q", now)
			}
			if doc, err := s.Get(ctx, boss, 101); err != nil || doc.FiledAlong != nil {
				t.Errorf("still offered: %+v, %v", doc.FiledAlong, err)
			}
			if name == "undone" {
				answer(t, s, boss, 101, february)
				if now := filedNow(t, s, 102); now != isFebruary {
					t.Errorf("answered again, the other is %q", now)
				}
			}
		})
	}
}

func TestTheOthersAloneAreTakenBackFromACorrectedPaper(t *testing.T) {
	ctx, s := context.Background(), dated(t)
	for id := int64(101); id <= 103; id++ {
		stamped(t, s, id, april, stampLine)
	}
	title, feb, apr := "A letter", february, april
	if _, err := s.Edit(ctx, boss, 101, api.PatchRequest{Title: &title, Date: &feb, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	doc, err := s.Edit(ctx, boss, 101, api.PatchRequest{Date: &apr})
	if err != nil || doc.FiledAlong == nil {
		t.Fatalf("corrected: %+v, %v", doc.FiledAlong, err)
	}
	out, left, err := s.UndoBatchSkips(ctx, boss, doc.FiledAlong.Batch, 101)
	if err != nil || out.Count != 2 || len(left) != 0 {
		t.Fatalf("took back %d, left %v, %v", out.Count, left, err)
	}
	if doc, err = s.Get(ctx, boss, 101); err != nil || doc.Title != title || filedNow(t, s, 101) != "ready "+april {
		t.Errorf("the corrected paper is %q, %q, %v", doc.Title, filedNow(t, s, 101), err)
	}
	for id := int64(102); id <= 103; id++ {
		if now := filedNow(t, s, id); now != waitsApril {
			t.Errorf("%d is %q", id, now)
		}
	}
	if now := arrives(t, s, stamped(t, s, 104, april, stampLine)); now == isFebruary {
		t.Errorf("a later paper is still read by the answer put right: %q", now)
	}
}

func TestAnAcceptedDateReadTheOtherWaySinceIsAgainstWhatItFiledUntilPutBack(t *testing.T) {
	ctx, s := context.Background(), dated(t)
	stamped(t, s, 101, april, stampLine)
	stamped(t, s, 102, april, stampLine)
	doc := answer(t, s, boss, 101, april)
	for i, date := range []string{april, february, april} {
		if i > 0 {
			var err error
			if doc, err = s.Edit(ctx, boss, 101, api.PatchRequest{Date: &date}); err != nil {
				t.Fatal(err)
			}
		}
		if o := doc.FiledAlong; o == nil || o.Others != 1 || o.Against != (date == february) {
			t.Errorf("dated %s, filed_along = %+v", date, o)
		}
	}
}

func TestTheAnswerStandsWhenAnotherDetailGivenWithItIsTakenBack(t *testing.T) {
	s := dated(t)
	title, feb := "A letter", february
	stamped(t, s, 101, april, stampLine)
	if _, err := s.Edit(context.Background(), boss, 101, api.PatchRequest{Title: &title, Date: &feb, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	takeBack(t, s, 101, "title")
	if now := arrives(t, s, stamped(t, s, 102, april, stampLine)); now != isFebruary {
		t.Errorf("a later paper is %q", now)
	}
}

func TestAPaperWaitingForAnotherReasonIsNotFiled(t *testing.T) {
	s, id := dated(t), int64(100)
	for reason, want := range map[string]string{
		"The date reads two ways":                         isFebruary,
		"Day and month of the issue date are not certain": isFebruary,
		"The name on it is smudged":                       waitsApril,
		"The details may be wrong":                        waitsApril,
	} {
		id++
		stamped(t, s, id, april, stampLine+"\nRECEIVED 15/02/2022 by post", `UPDATE documents SET reason = '`+reason+`' WHERE id = ?1`, `UPDATE documents SET doubt = 1 WHERE id = ?1`)
		if now := arrives(t, s, id); now != want {
			t.Errorf("%q: it is %q, want %q", reason, now, want)
		}
	}
}

func TestADateAcceptedAlongWithAnotherCorrectionIsUndoneWithIt(t *testing.T) {
	ctx := context.Background()
	accept := func(t *testing.T, s *Store) string {
		t.Helper()
		title, was, seen := "A letter", "Letter", april
		out, err := s.Edit(ctx, boss, 101, api.PatchRequest{Title: &title, Seen: &api.Seen{Title: &was, Date: &seen}, Confirm: true})
		if err != nil {
			t.Fatal(err)
		}
		if n := one[int](t, s, "SELECT COUNT(*) FROM history WHERE document_id = 101 AND field IN ('date', 'confirmed')"); n != 0 {
			t.Fatalf("%d entries about the date itself", n)
		}
		if out.FiledAlong == nil || out.FiledAlong.Others != 1 || filedNow(t, s, 102) != isApril {
			t.Fatalf("filed_along = %+v, the other is %q", out.FiledAlong, filedNow(t, s, 102))
		}
		return out.FiledAlong.Batch
	}
	s := dated(t)
	stamped(t, s, 101, april, stampLine)
	stamped(t, s, 102, april, stampLine)
	accept(t, s)
	takeBack(t, s, 101, "title")
	if now := arrives(t, s, stamped(t, s, 103, april, stampLine)); now != waitsApril {
		t.Errorf("after the undo a later paper is %q", now)
	}
	exec(t, s, "DELETE FROM documents WHERE id = 103")
	doc, err := s.Get(ctx, boss, 101)
	if err != nil || doc.FiledAlong == nil {
		t.Fatalf("filed_along = %+v, %v", doc.FiledAlong, err)
	}

	// The others taken back after it, the answer can be given again.
	s.Now = func() time.Time { return time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC) }
	if _, err := s.UndoBatch(ctx, boss, doc.FiledAlong.Batch); err != nil {
		t.Fatal(err)
	}
	batch := accept(t, s)
	if _, err := s.UndoBatch(ctx, boss, batch); err != nil {
		t.Fatal(err)
	}
	accept(t, s)
}

const guessedSender = `INSERT INTO document_guessed VALUES (?1, 'sender')`

// knownSender is the person saying that the sender of a paper is right.
const knownSender = `UPDATE documents SET set_by_person = set_by_person | 4 WHERE id = %d`

func TestAGuessedSenderTeachesNoDateOrderUntilAPersonSetsIt(t *testing.T) {
	s := dated(t)
	stamped(t, s, 101, april, stampLine, guessedSender)
	stamped(t, s, 102, april, stampLine)
	answer(t, s, boss, 101, february)
	if now := filedNow(t, s, 102); now != waitsApril {
		t.Errorf("filed along by a guess: %q", now)
	}
	if now := arrives(t, s, 102); now != waitsApril {
		t.Errorf("filed on a guess: %q", now)
	}
	exec(t, s, fmt.Sprintf(knownSender, 101))
	if now := arrives(t, s, 102); now != isFebruary {
		t.Errorf("with the sender set: %q", now)
	}
}

func TestAPaperWithAGuessedSenderSpeaksAgainstNoAnswer(t *testing.T) {
	s := dated(t)
	stamped(t, s, 101, april, stampLine)
	answer(t, s, boss, 101, february)
	stamped(t, s, 102, april, stampLine)
	stamped(t, s, 103, april, "RECEIVED 12/25/2022 by post", guessedSender)
	if now := arrives(t, s, 102); now != isFebruary {
		t.Errorf("held up by a guess: %q", now)
	}
	stamped(t, s, 104, april, stampLine)
	exec(t, s, fmt.Sprintf(knownSender, 103))
	if now := arrives(t, s, 104); now != waitsApril {
		t.Errorf("with the sender set: %q", now)
	}
}

func TestAPaperWithAGuessedSenderTakesNoDateOrderUntilAPersonSetsIt(t *testing.T) {
	s := dated(t)
	stamped(t, s, 101, april, stampLine)
	stamped(t, s, 102, april, stampLine, guessedSender)
	answer(t, s, boss, 101, february)
	if now := filedNow(t, s, 102); now != waitsApril {
		t.Errorf("filed along: %q", now)
	}
	if now := arrives(t, s, 102); now != waitsApril {
		t.Errorf("filed as answered: %q", now)
	}
	exec(t, s, fmt.Sprintf(knownSender, 102))
	if now := arrives(t, s, 102); now != isFebruary {
		t.Errorf("with the sender set: %q", now)
	}
}

func TestAPaperWithAGuessedSenderThatShowsItsOrderIsFiledByIt(t *testing.T) {
	s := dated(t)
	stamped(t, s, 101, april, stampLine)
	// Its other stamp can only be day first, against what was answered for the sender.
	stamped(t, s, 102, april, stampLine+"\nRECEIVED 25/02/2022 by post", guessedSender)
	answer(t, s, boss, 101, april)
	if now := arrives(t, s, 102); now != isFebruary {
		t.Errorf("not filed by what it shows: %q", now)
	}
}

func TestAnAnswerOnAPaperWithAGuessedSenderFilesNoOtherByItsDate(t *testing.T) {
	s := dated(t)
	stamped(t, s, 101, april, stampLine)
	answer(t, s, boss, 101, february)
	stamped(t, s, 102, april, stampLine, guessedSender)
	stamped(t, s, 103, april, stampLine)
	answer(t, s, boss, 102, february)
	if now := filedNow(t, s, 103); now != waitsApril {
		t.Errorf("filed along: %q", now)
	}
}

func TestADateSettledByItsOrderIsNoGuessUntilThatIsUndone(t *testing.T) {
	const guessedDate = `INSERT INTO document_guessed VALUES (?1, 'date')`
	for name, c := range map[string]struct {
		answered, has, prints, filed, field string
	}{
		"as the date it had":           {april, april, stampLine, isApril, "confirmed"},
		"with day and month exchanged": {april, february, stampLine, isApril, "date"},
		"as the paper shows":           {"", april, stampLine + "\nRECEIVED 25/02/2022 by post", isFebruary, "date"},
	} {
		t.Run(name, func(t *testing.T) {
			s := dated(t)
			if c.answered != "" {
				answer(t, s, boss, stamped(t, s, 101, april, stampLine), c.answered)
			}
			stamped(t, s, 102, c.has, c.prints, guessedDate)
			if now := arrives(t, s, 102); now != c.filed {
				t.Fatalf("filed %q", now)
			}
			if got := guesses(t, s, 102); got != "" {
				t.Errorf("filed, guessed %q", got)
			}
			takeBack(t, s, 102, c.field)
			if got := guesses(t, s, 102); got != "date" {
				t.Errorf("undone, guessed %q", got)
			}
		})
	}
}
