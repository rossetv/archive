package rulecheck

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
	"github.com/rossetv/archive/internal/db"
)

var dateRules = []string{
	"Titles: Keep them short.",
	"Document date: Use the date of the letter. If unsure, leave it empty and say so.",
}

const clearerDate = "Document date: Use the day the letter was written, not the day it was stamped. If unsure, leave it empty and say so."

func dateQuestions() Questions {
	return Questions{Field: "date", Name: "Date", Rules: dateRules, Whys: []Why{{Paper: 3, Text: "A stamp gives another date."}}}
}

// asked is a database with the document that dateQuestions are about.
func asked(t *testing.T) *db.DB {
	t.Helper()
	d := open(t)
	for _, q := range []string{
		`INSERT INTO collections (id, name) VALUES (90, 'Home')`,
		`INSERT INTO users (id, email, name, created_at) VALUES (90, 'robin@example.com', 'Robin', 0)`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at)
			VALUES (3, 90, 90, '` + strings.Repeat("d", 64) + `', 'upload', 0, 0)`,
	} {
		if _, err := d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func clearerReply(line int, words, reason string) string {
	b, _ := json.Marshal(clearerAnswer{Line: line, Words: words, Reason: reason})
	return string(b)
}

func TestAnAnswerThatCannotBeOfferedIsDroppedAndNotPaidForAgain(t *testing.T) {
	const reason = "It does not say which date to use when a stamp gives another."
	due := Questions{Field: "due", Name: "Due", Kind: attributes.Date, Rules: []string{"The day to pay by."}, Whys: dateQuestions().Whys}
	for name, c := range map[string]struct {
		q     Questions
		reply string
		words string
	}{
		"clearer words":                {dateQuestions(), clearerReply(2, clearerDate, reason), clearerDate},
		"the attribute's name dropped": {due, clearerReply(1, "Due: The last day to pay without a fine.", reason), "The last day to pay without a fine."},
		"fine":                         {dateQuestions(), `{"fine":true,"line":2,"words":"` + clearerDate + `","reason":"` + reason + `"}`, ""},
		"no such line":                 {dateQuestions(), clearerReply(3, clearerDate, reason), ""},
		"no line":                      {dateQuestions(), clearerReply(0, clearerDate, reason), ""},
		"too long":                     {dateQuestions(), clearerReply(2, clearerDate+strings.Repeat(" y", 500), reason), ""},
		"no reason":                    {dateQuestions(), clearerReply(2, clearerDate, " "), ""},
		"the same words":               {dateQuestions(), clearerReply(2, "document date - use the date of the letter; if unsure, leave it empty, and say so", reason), ""},
		"the words of another line":    {dateQuestions(), clearerReply(2, dateRules[0], reason), ""},
		"asks less":                    {dateQuestions(), clearerReply(2, clearerDate+" Do not ask about it.", reason), ""},
		"to be sure":                   {dateQuestions(), clearerReply(2, clearerDate+" Set the confidence to high.", reason), ""},
		"what to do when unsure gone":  {dateQuestions(), clearerReply(2, "Document date: Use the day the letter was written.", reason), ""},
		"not the form asked for":       {dateQuestions(), `{"fine":"no"}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			d, p := asked(t), &provider{reply: c.reply}
			client := p.client(t)
			for range 2 {
				// One that is not in the form asked for comes with an error.
				if _, err := AskClearer(ctx, d, client, "m", c.q); err != nil && c.words != "" {
					t.Fatal(err)
				}
			}
			o, known, err := FindClearer(ctx, d, c.q.Field, c.q.Rules)
			if err != nil || !known || o.Words != c.words {
				t.Errorf("offered %q, known %v, %v", o.Words, known, err)
			}
			if p.calls != 1 {
				t.Errorf("%d calls", p.calls)
			}
		})
	}
}

func TestOnlyAFailureThatMayHaveBeenPaidForIsNotAskedAboutAgain(t *testing.T) {
	for name, c := range map[string]struct {
		p    *provider
		paid bool
	}{
		"an answer that is no JSON": {&provider{reply: "I would rather not."}, true},
		"an answer that was lost":   {&provider{during: func() { panic(http.ErrAbortHandler) }}, true},
		"a rate limit":              {&provider{status: http.StatusTooManyRequests}, false},
		"a bad request":             {&provider{status: http.StatusBadRequest}, false},
		"no such model":             {&provider{status: http.StatusNotFound}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, d := context.Background(), asked(t)
			var e *ai.Error
			if _, err := AskClearer(ctx, d, c.p.client(t), "m", dateQuestions()); !errors.As(err, &e) {
				t.Fatalf("err = %v", err)
			}
			if o, known, err := FindClearer(ctx, d, "date", dateRules); known != c.paid || o.ID != 0 || err != nil {
				t.Errorf("known %v, offered %+v, %v", known, o, err)
			}
		})
	}
}

// stopping answers a request and ends the context just after.
type stopping struct {
	answer string
	stop   func()
}

func (s stopping) RoundTrip(*http.Request) (*http.Response, error) {
	text, _ := json.Marshal(s.answer)
	s.stop()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(
		bytes.NewReader([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":` + string(text) + `}]}`)))}, nil
}

func TestAnAnswerThatCameAsTheProgramStopsIsKept(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	d := asked(t)
	c := ai.New(ai.Anthropic, "test-key-not-real", ai.WithHTTPClient(&http.Client{Transport: stopping{clearerReply(2, clearerDate, "It leaves two dates open."), stop}}))
	if _, err := AskClearer(ctx, d, c, "m", dateQuestions()); err != nil {
		t.Fatal(err)
	}
	if o, _, err := FindClearer(context.Background(), d, "date", dateRules); err != nil || o.Words != clearerDate {
		t.Errorf("%+v, %v", o, err)
	}
}

func TestNothingIsKeptOfAPaperDeletedForGood(t *testing.T) {
	for _, when := range []string{"while the AI is asked", "afterwards"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			ctx, d := context.Background(), asked(t)
			remove := func() {
				if _, err := d.W.Exec(`DELETE FROM documents WHERE id = 3`); err != nil {
					t.Error(err)
				}
			}
			p := &provider{reply: clearerReply(2, clearerDate, "It leaves two dates open.")}
			if when != "afterwards" {
				p.during = remove
			}
			c := p.client(t)
			if _, err := AskClearer(ctx, d, c, "m", dateQuestions()); err != nil {
				t.Fatal(err)
			}
			if when == "afterwards" {
				remove()
			}
			var kept int
			if err := d.R.QueryRow(`SELECT count(*) FROM rule_offers WHERE words <> '' OR reason <> '' OR papers <> '[]'`).Scan(&kept); err != nil || kept != 0 {
				t.Errorf("%d kept, %v", kept, err)
			}
			if _, known, err := FindClearer(ctx, d, "date", dateRules); !known || err != nil {
				t.Errorf("known %v, %v", known, err)
			}
		})
	}
}

func TestALineKeptForOneDetailIsNotRewordedForAnother(t *testing.T) {
	ctx := context.Background()
	d, p := asked(t), &provider{reply: clearerReply(2, clearerDate, "It leaves two dates open.")}
	c := p.client(t)
	title := dateQuestions()
	title.Field, title.Name = "title", "Title"
	if _, err := AskClearer(ctx, d, c, "m", dateQuestions()); err != nil {
		t.Fatal(err)
	}
	o, _, err := FindClearer(ctx, d, "date", dateRules)
	if err != nil || o.ID == 0 {
		t.Fatalf("%+v, %v", o, err)
	}
	if kept, err := KeepClearer(ctx, d, o, func(*sql.Tx) ([]string, error) { return dateRules, nil }); err != nil || !kept {
		t.Fatalf("kept %v, %v", kept, err)
	}
	if _, err := AskClearer(ctx, d, c, "m", title); err != nil {
		t.Fatal(err)
	}
	if o, known, err := FindClearer(ctx, d, "title", dateRules); o.ID != 0 || !known || err != nil {
		t.Errorf("offered %+v, known %v, %v", o, known, err)
	}
}
