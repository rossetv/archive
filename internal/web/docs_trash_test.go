package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A page lists the Trash and later empties it. A page that says nothing about what it listed keeps it in a
// cookie instead, which a page that does say leaves alone.
func TestDocsEmptyTrashDeletesOnlyWhatThePageListed(t *testing.T) {
	e := newDocsEnv(t)
	docs := 0
	add := func() int64 {
		docs++
		id := e.addDoc(t, e.Alex, e.AlexCol, fmt.Sprintf("Old receipt %d", docs), "application/pdf", strings.Repeat(fmt.Sprint(docs), 64))
		e.trashDoc(t, id)
		return id
	}
	list := func(hdr string, kept ...*http.Cookie) (seen string, cookies []*http.Cookie) {
		r := e.as(e.Robin, "GET", "/api/trash", nil)
		r.Header.Del("Cookie")
		r.AddCookie(e.robinC)
		if hdr != "" {
			r.Header.Set(TrashSeenHeader, hdr)
		}
		for _, c := range kept {
			r.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		e.H.ServeHTTP(rec, r)
		var out struct{ Seen string }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Seen, rec.Result().Cookies()
	}
	asked := 0
	empty := func(body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		asked++
		hdr := e.stepUp(e.Robin, fmt.Sprintf("tok-%d", asked), "empty_trash")
		r := e.as(e.Robin, "POST", "/api/trash/empty", bytes.NewReader([]byte(body)))
		r.Header.Del("Cookie")
		r.AddCookie(e.robinC)
		r.Header.Set(hdr[0], hdr[1])
		r.AddCookie(&http.Cookie{Name: StepupCookie, Value: fakeNonce})
		for _, c := range cookies {
			r.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		e.H.ServeHTTP(rec, r)
		return rec
	}
	left := func() int { return e.count(t, `SELECT COUNT(*) FROM documents WHERE trashed_at IS NOT NULL`) }
	refused := func(rec *httptest.ResponseRecorder, want int) {
		t.Helper()
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"stale":true`) || left() != want {
			t.Fatalf("got %d %s with %d left, want a stale refusal with %d left", rec.Code, rec.Body, left(), want)
		}
	}

	add()
	_, old := list("")
	seen, set := list("1")
	if seen == "" || len(set) != 0 {
		t.Fatalf("a page that keeps the mark itself got %q and cookies %v", seen, set)
	}
	add()
	refused(empty(`{}`, old), 2)
	refused(empty(`{"seen":"`+seen+`"}`, old), 2)
	// Nothing was ever listed to this one.
	refused(empty(`{}`, nil), 2)

	seen, _ = list("1")
	if rec := empty(`{"seen":"`+seen+`"}`, nil); rec.Code != http.StatusOK || left() != 0 {
		t.Fatalf("after listing again: %d %s", rec.Code, rec.Body)
	}
	add()
	_, old = list("")
	if rec := empty(`{}`, old); rec.Code != http.StatusOK || left() != 0 {
		t.Fatalf("a page that sends nothing, with nothing new: %d %s", rec.Code, rec.Body)
	}
	// Two such pages share the cookie, so once they were listed different things neither is believed.
	add()
	_, first := list("")
	add()
	_, second := list("", first...)
	refused(empty(`{}`, second), 2)
	_, third := list("", second...)
	refused(empty(`{}`, third), 2)
}
