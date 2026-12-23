package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/search"
)

// addPages adds a document of Alex's with one page per text, indexed.
func (e *docsEnv) addPages(t *testing.T, sha string, texts ...string) int64 {
	t.Helper()
	id := e.addDoc(t, e.Alex, e.AlexCol, "Boiler papers", "application/pdf", strings.Repeat(sha, 32))
	ctx := context.Background()
	pages := make([]search.PageText, len(texts))
	for i, text := range texts {
		pages[i] = search.PageText{Page: i + 1, Text: text}
		e.exec(t, `INSERT INTO pages (document_id, page, text, source) VALUES (?, ?, ?, 'layer')`, id, i+1, text)
	}
	e.exec(t, `UPDATE documents SET pages = ? WHERE id = ?`, len(texts), id)
	if err := e.DB.Write(ctx, func(tx *sql.Tx) error { return search.IndexPages(ctx, tx, id, pages) }); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *docsEnv) matching(t *testing.T, id int64, q string) []int {
	t.Helper()
	rec := e.call(e.Alex, "GET", docPath(id, "/matches?q="+url.QueryEscape(q)), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("%.40q: %d %s", q, rec.Code, rec.Body.String())
	}
	pages := decodeInto[api.MatchesResponse](t, rec).Pages
	if pages == nil {
		t.Fatalf("%.40q: pages is not a list: %s", q, rec.Body.String())
	}
	return pages
}

var matchPages = []string{
	"nothing to see here",
	"the boiler was serviced",
	"reference 34 56 78",
	"two BOILERS, one invoice",
	"a water-\nproof seal from Łódź",
}

func TestTheMatchingPagesAreThoseOfThisDocumentHoldingAnyWord(t *testing.T) {
	e := newDocsEnv(t)
	// The neighbours' index rows sit either side of this document's.
	e.addPages(t, "a1", "boiler", "boiler", "boiler", "boiler", "boiler", "boiler")
	id := e.addPages(t, "a2", matchPages...)
	e.addPages(t, "a3", "boiler")
	for q, want := range map[string][]int{
		"boiler":          {2, 4},
		"345678":          {3}, // printed in groups, so only another spelling finds it
		"invoice 345678":  {3, 4},
		"waterproof lodz": {5},
		"gasket":          {},
	} {
		if got := e.matching(t, id, q); !slices.Equal(got, want) {
			t.Errorf("%q matches %v, want %v", q, got, want)
		}
	}
}

func TestTheMatchingPagesAreThoseTheTextMarks(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addPages(t, "a1", matchPages...)
	for _, q := range []string{"boiler", "serv", "345678", "34 56 78", "water proof", "waterproof", "lodz invoices", "the"} {
		var marked []int
		for n := 1; n <= len(matchPages); n++ {
			rec := e.call(e.Alex, "GET", docPath(id, "/text?page="+strconv.Itoa(n)+"&q="+url.QueryEscape(q)), nil)
			if len(decodeInto[api.TextResponse](t, rec).Ranges) > 0 {
				marked = append(marked, n)
			}
		}
		if got := e.matching(t, id, q); len(marked) == 0 || !slices.Equal(got, marked) {
			t.Errorf("%q matches %v, the text marks %v", q, got, marked)
		}
	}
}

func TestNoUsableWordsAndStrangeOnesAreNotErrors(t *testing.T) {
	e := newDocsEnv(t)
	id := e.addPages(t, "a1", matchPages...)
	for _, q := range []string{"", "   ", "!?…", `"`, `-*()^:`, "\x00\xff"} {
		if got := e.matching(t, id, q); len(got) != 0 {
			t.Errorf("%q matches %v, want none", q, got)
		}
	}
	for _, q := range []string{`boiler" OR (`, "NEAR(boiler*, 2)", "text:boiler AND NOT", strings.Repeat("boiler ", 2000), "boiler " + strings.Repeat("x", 20000)} {
		if got := e.matching(t, id, q); !slices.Contains(got, 2) {
			t.Errorf("%.40q matches %v, want page 2 among them", q, got)
		}
	}
}
