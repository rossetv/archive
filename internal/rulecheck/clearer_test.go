package rulecheck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/attributes"
)

var dateRules = []string{
	"Titles: Keep them short.",
	"Document date: Use the date of the letter. If unsure, leave it empty and say so.",
}

const clearerDate = "Document date: Use the day the letter was written, not the day it was stamped. If unsure, leave it empty and say so."

func dateQuestions() Questions {
	return Questions{Field: "date", Name: "Date", Rules: dateRules, Whys: []Why{{Paper: 3, Text: "A stamp gives another date."}}}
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
			d, p := open(t), &provider{reply: c.reply}
			client := p.client(t)
			for range 2 {
				if _, err := AskClearer(ctx, d, client, "m", c.q); err != nil {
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

func TestARefusedRequestForClearerWordsIsNotTakenForAnAnswer(t *testing.T) {
	ctx := context.Background()
	d, p := open(t), &provider{status: http.StatusTooManyRequests}
	var e *ai.Error
	if _, err := AskClearer(ctx, d, p.client(t), "m", dateQuestions()); !errors.As(err, &e) {
		t.Fatalf("err = %v", err)
	}
	if _, known, err := FindClearer(ctx, d, "date", dateRules); known || err != nil {
		t.Errorf("known %v, %v", known, err)
	}
}

func TestALineKeptForOneDetailIsNotRewordedForAnother(t *testing.T) {
	ctx := context.Background()
	d, p := open(t), &provider{reply: clearerReply(2, clearerDate, "It leaves two dates open.")}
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
	if err := KeepClearer(ctx, d, o); err != nil {
		t.Fatal(err)
	}
	if _, err := AskClearer(ctx, d, c, "m", title); err != nil {
		t.Fatal(err)
	}
	if o, known, err := FindClearer(ctx, d, "title", dateRules); o.ID != 0 || !known || err != nil {
		t.Errorf("offered %+v, known %v, %v", o, known, err)
	}
}
