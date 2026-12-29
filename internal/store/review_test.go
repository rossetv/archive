package store

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/ai"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
)

func TestReviewAsksForTheMissingFieldFirstAndPlacesEachValueOnItsPage(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.db.W.Exec(`UPDATE documents SET doubts = '[{"field":"title","why":"cut off","printed":"BETA   BILL","others":[{"value":"gamma"},{"value":"alpha"}]},
		{"field":"date","why":"two dates","others":[{"value":"2026-02-02","printed":"2 February 2026"}]}]' WHERE id = 9;
		INSERT INTO pages (document_id, page, text, source) VALUES (9, 1, 'nothing here', 'layer'), (9, 2, 'A beta bill of 2 February 2026, gamma', 'layer')`); err != nil {
		t.Fatal(err)
	}
	r, err := s.Review(ctx, alex, 9)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(r)
	want := `{"cause":"no_date","can_retry":false,"reason":"why","doubts":[` +
		`{"field":"date","why":"two dates","guess":{"value":"2026-01-10"},"others":[{"value":"2026-02-02","page":2}]},` +
		`{"field":"title","why":"cut off","guess":{"value":"alpha","page":2},"others":[{"value":"gamma","page":2}]}]}`
	if string(got) != want {
		t.Errorf("review = %s\nwant     %s", got, want)
	}
	sam := authz.Principal{UserID: 2, Collections: []int64{2}, Perms: authz.View}
	if _, err := s.Review(ctx, sam, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("a hidden document: %v", err)
	}
	if r, err := s.Review(ctx, alex, 1); err != nil || r.Cause != "" || len(r.Doubts) != 0 {
		t.Errorf("a ready document: %+v, %v", r, err)
	}
}

func TestCauseSaysWhetherReadingAgainCanHelp(t *testing.T) {
	for _, c := range []struct {
		step, reason  string
		blocked       int
		doubt, unread bool
		cause         string
		retry         bool
	}{
		{"retry", "Set a model and its key in Settings", 1, false, false, "no_key", false},
		{"retry", "OpenAI key was refused", 1, false, false, "key_refused", false},
		{"retry", "OpenAI refused access to this model or project", 1, false, false, "key_refused", false},
		{"retry", ReasonProviderDown, 1, false, false, "ai_down", true},
		{"retry", "the request was too large for the AI provider", 1, false, false, "too_large", false},
		{"retry", "Page 2 could not be read", 2, false, true, "unread_pages", true},
		{"retry", "two dates", 0, true, false, "doubt", true},
		{"", "Password protected", 0, false, false, "locked", false},
		{"sender", "no sender", 0, false, false, "no_sender", false},
	} {
		if cause, retry := cause(c.step, c.reason, c.blocked, c.doubt, c.unread); cause != c.cause || retry != c.retry {
			t.Errorf("%q: %s %v, want %s %v", c.reason, cause, retry, c.cause, c.retry)
		}
	}
}

func TestEachWayAProviderStopsADocumentHasItsOwnCause(t *testing.T) {
	for status, want := range map[int]string{401: "key_refused", 402: "no_credit", 403: "key_refused", 413: "too_large"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		defer srv.Close()
		for _, provider := range []ai.Provider{ai.Anthropic, ai.OpenAI} {
			err := ai.New(provider, "k", ai.WithBaseURL(srv.URL)).CheckKey(context.Background())
			if got, retry := cause("retry", err.Error(), blockedByAI, false, false); got != want || retry != (want == "no_credit") {
				t.Errorf("%q: %s %v, want %s", err, got, retry, want)
			}
		}
	}
}

func TestASpendCapIsACauseOfItsOwnKindAsAnEmptyAccountIs(t *testing.T) {
	got, retry := cause("retry", "OpenAI"+ai.SpendCapped+" you set.", blockedByAI, false, false)
	if got != "no_credit" || !retry {
		t.Errorf("%s %v", got, retry)
	}
}

func TestAddedThisWeekListsAndCountsOnlyWhatTheReaderSees(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.db.W.Exec(`UPDATE documents SET created_at = ? WHERE id IN (1, 6, 8)`, time.Now().Add(-6*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	alexOwn := authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View}
	week, err := query.Parse(url.Values{"added": {"7d"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := listAll(t, s, alexOwn, week, "", 100); len(got) != 1 || got[0] != 1 {
		t.Errorf("listed %v", got)
	}
	f, err := s.Facets(ctx, alexOwn, week)
	if err != nil || f.AddedWeek != 1 || f.Total != 1 {
		t.Errorf("added_week %d of %d, %v", f.AddedWeek, f.Total, err)
	}
}

func TestReviewShowsNoDoubtLeftFromAnEarlierReading(t *testing.T) {
	s := newStore(t)
	// The document has since failed for another reason.
	if _, err := s.db.W.Exec(`UPDATE documents SET step = 'retry', reason = 'Filing failed', doubts = '[{"field":"title","why":"cut off"}]' WHERE id = 9`); err != nil {
		t.Fatal(err)
	}
	r, err := s.Review(context.Background(), alex, 9)
	if err != nil || r.Cause != "failed" || len(r.Doubts) != 0 {
		t.Errorf("review = %+v, %v", r, err)
	}
}

func TestADocumentInTheTrashIsNotReviewed(t *testing.T) {
	s := newStore(t)
	if _, err := s.db.W.Exec(`UPDATE documents SET trashed_at = 1 WHERE id = 9`); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Review(context.Background(), alex, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("review = %+v, %v", r, err)
	}
}

func TestADoubtOffersOneSpellingOfAName(t *testing.T) {
	s := withPeople(t)
	exec(t, s, `UPDATE people SET name = 'O''Brien' WHERE name = 'Alex'`)
	exec(t, s, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'unsure', doubts =
		'[{"field":"person","why":"w","others":[{"value":"O’Brien"},{"value":"Kim O’Dell"},{"value":"kim o''dell","printed":"KIM O''DELL"}]}]' WHERE id = 1`)
	exec(t, s, `UPDATE documents SET doubt = 1 WHERE id = 1`)
	r, err := s.Review(context.Background(), boss, 1)
	if err != nil || len(r.Doubts) != 1 {
		t.Fatalf("review = %+v, %v", r, err)
	}
	others := r.Doubts[0].Others
	if len(others) != 1 || others[0].Value != "Kim O’Dell" || others[0].Printed != "KIM O'DELL" {
		t.Errorf("others = %+v", others)
	}
}

func TestReviewFindsANameThePagePrintsWithAnotherApostrophe(t *testing.T) {
	s := newStore(t)
	exec(t, s, `UPDATE documents SET doubt = 1, doubts = '[{"field":"title","why":"w","others":[
		{"value":"Kim O''Dell"},{"value":"Sam O’Brien"},{"value":"Alex`+"\u0d4d"+` D''Example"}]}]' WHERE id = 9`)
	exec(t, s, `INSERT INTO pages (document_id, page, text, source) VALUES
		(9, 1, 'Ann’s note to KIM  O’DELL, paid', 'layer'), (9, 2, 'From Sam O''Brien.', 'layer'),
		(9, 3, 'By Alex`+"\u0d4d\u200d"+` D’Example', 'layer')`)
	r, err := s.Review(context.Background(), alex, 9)
	if err != nil || len(r.Doubts) != 2 {
		t.Fatalf("review = %+v, %v", r, err)
	}
	// The mark on the page is searched for in the page's own spelling.
	want := []string{"KIM O’DELL", "Sam O'Brien", "Alex\u0d4d\u200d D’Example"}
	for i, c := range r.Doubts[1].Others {
		if c.Page != i+1 || c.Printed != want[i] {
			t.Errorf("%q: page %d, printed %q, want page %d, %q", c.Value, c.Page, c.Printed, i+1, want[i])
		}
	}
}

func TestAMissingDateIsNotAskedWithAnotherQuestionsReason(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.db.W.Exec(`UPDATE attributes SET enabled = 1 WHERE key = 'account'`); err != nil {
		t.Fatal(err)
	}
	const account = `{"field":"account","why":"Two numbers are printed on it.","accounts":[{"value":0,"ids":["1234 5678"]}]}`
	for name, tc := range map[string]struct{ reason, doubts, want string }{
		"the reason of an account":           {"Two numbers are printed on it.", account, ""},
		"an account's line kept from others": {ReasonCheckAccount, account, ""},
		"a date with a doubt of its own":     {"Two numbers are printed on it.", account + `,{"field":"date","why":"two dates"}`, "two dates"},
		"a reason about no one question":     {"The scan is faint", account, "The scan is faint"},
	} {
		if _, err := s.db.W.Exec(`UPDATE documents SET reason = ?, doubts = ? WHERE id = 9`, tc.reason, "["+tc.doubts+"]"); err != nil {
			t.Fatal(err)
		}
		r, err := s.Review(ctx, alex, 9)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Doubts) == 0 || r.Doubts[0].Field != "date" || r.Doubts[0].Why != tc.want {
			t.Errorf("%s: %+v, want the date asked with %q", name, r.Doubts, tc.want)
		}
	}
}

func TestOpeningADocumentInReviewReadsNoneOfItsPagesText(t *testing.T) {
	s := attrStore(t)
	inReview(t, s, 9, `[{"field":"account","why":"two","accounts":[{"ids":["AE-20417"]}]}]`)
	exec(t, s, "ALTER TABLE pages RENAME COLUMN text TO unread")
	if got := document(t, s, 9); got.Reason != "unsure" {
		t.Errorf("reason = %q", got.Reason)
	}
}
