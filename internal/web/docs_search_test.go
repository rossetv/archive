package web

import (
	"context"
	"database/sql"
	"errors"
	"iter"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
	"github.com/rossetv/archive/internal/understand"
)

const hearingModel = "text-embedding-3-small"

// fakeMeaning hears everything as the same vector and keeps what it was sent.
type fakeMeaning struct {
	model string
	err   error
	sent  []string
}

func (f *fakeMeaning) Model(context.Context) (string, bool, error) {
	return f.model, f.model != "", nil
}

func (f *fakeMeaning) Vector(_ context.Context, _ int64, _, text string) ([]float32, error) {
	f.sent = append(f.sent, text)
	return near(1), f.err
}

// near is a vector whose closeness to what fakeMeaning hears is c.
func near(c float64) []float32 {
	return []float32{float32(c), float32(math.Sqrt(1 - c*c)), 0, 0}
}

type searchPaper struct {
	doc        int64
	date, page string
}

func onePage(text string) iter.Seq2[search.PageText, error] {
	return func(yield func(search.PageText, error) bool) { yield(search.PageText{Page: 1, Text: text}, nil) }
}

// shelve gives a document a day, a page and vectors that come close to anything asked.
func (e *docsEnv) shelve(t *testing.T, p searchPaper) {
	t.Helper()
	ctx := context.Background()
	err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE documents SET doc_date = ? WHERE id = ?`, p.date, p.doc); err != nil {
			return err
		}
		if err := search.IndexPages(ctx, tx, p.doc, []search.PageText{{Page: 1, Text: p.page}}); err != nil {
			return err
		}
		if err := search.StoreEmbeddings(ctx, tx, p.doc, hearingModel, []search.Chunk{{Page: 1}}, [][]float32{near(0.9)}); err != nil {
			return err
		}
		passages, err := search.Passages(onePage(p.page))
		if err != nil {
			return err
		}
		vecs := make([][]float32, len(passages))
		for i := range vecs {
			vecs[i] = near(0.9)
		}
		return search.StorePassages(ctx, tx, p.doc, hearingModel, passages, vecs)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// searchEnv has a paper of Alex's that Sam may not see, with a sender of its
// own, and one of Sam's.
func searchEnv(t *testing.T) (*docsEnv, *fakeMeaning) {
	t.Helper()
	e := newDocsEnv(t)
	m := &fakeMeaning{model: hearingModel}
	e.D.Meaning = m
	e.D.Store.Search = func(ctx context.Context, p authz.Principal, q string, f query.Filter) ([]int64, error) {
		f.Q = q
		return search.Rank(ctx, e.DB.R, p, f)
	}
	e.exec(t, `INSERT INTO senders (id, name) VALUES (9002, 'Globex Water')`)
	e.exec(t, `UPDATE documents SET sender_id = 9002 WHERE id = ?`, e.AlexDoc)
	e.shelve(t, searchPaper{e.AlexDoc, "2025-03-01", "The houseboat mooring fee for this year is 120.00 in all."})
	e.shelve(t, searchPaper{e.SamDoc, "2025-04-01", "The water used at your home this spring is shown below."})
	return e, m
}

func (e *docsEnv) read(t *testing.T, user int64, typed, filters string) api.SearchReadResponse {
	t.Helper()
	rec := e.call(user, "GET", "/api/search/read?"+url.Values{"q": {typed}}.Encode()+filters, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("read %q: %d %s", typed, rec.Code, rec.Body)
	}
	return decodeInto[api.SearchReadResponse](t, rec)
}

func (e *docsEnv) close(t *testing.T, user int64, text, filters string) api.SearchCloseResponse {
	t.Helper()
	rec := e.json(user, "POST", "/api/search/close?"+filters, api.SearchCloseRequest{Text: text})
	if rec.Code != http.StatusOK {
		t.Fatalf("close %q: %d %s", text, rec.Code, rec.Body)
	}
	return decodeInto[api.SearchCloseResponse](t, rec)
}

func rowIDs(rows []api.DocumentRow) []int64 {
	var out []int64
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func TestSearchReadingsTellNothingOfADocumentNotToBeSeen(t *testing.T) {
	e, _ := searchEnv(t)
	for _, typed := range []string{"houseboat mooring", "houseboot mooring", "Globex", alexCol, "houseboat"} {
		got := e.read(t, e.Sam, typed, "")
		if len(got.Documents) != 0 || len(got.Mended) != 0 {
			t.Errorf("%q: documents %v, mended %v", typed, rowIDs(got.Documents), got.Mended)
		}
		for _, c := range got.Choices {
			if c.Total != 0 || len(c.Filters) != 0 {
				t.Errorf("%q: reading %+v", typed, c)
			}
		}
	}
	// The same words do say all this to whoever may see the paper.
	if got := e.read(t, e.Alex, "houseboot mooring", ""); len(got.Mended) != 1 || got.Mended[0].To != "houseboat" ||
		!slices.Equal(rowIDs(got.Documents), []int64{e.AlexDoc}) {
		t.Errorf("Alex's slip: %+v", got)
	}
	if got := e.read(t, e.Alex, "Globex Water", ""); len(got.Choices) == 0 || len(got.Choices[0].Filters) != 1 || got.Choices[0].Total != 1 {
		t.Errorf("Alex's sender: %+v", got)
	}
}

func TestSearchReadingsNameNobodyOnAPaperNotToBeSeen(t *testing.T) {
	e, _ := searchEnv(t)
	e.exec(t, `INSERT INTO people (id, name) VALUES (9003, 'Quillon')`)
	e.exec(t, `INSERT INTO document_people (document_id, person_id) VALUES (?, 9003)`, e.AlexDoc)
	// Words on no page leave a reading by meaning, which no count checks.
	const typed = "Quillon about the lagoon"
	named := func(user int64) bool {
		return slices.ContainsFunc(e.read(t, user, typed, "").Choices, func(c understand.Choice) bool {
			return slices.ContainsFunc(c.Filters, func(f understand.Name) bool { return f.Name == "Quillon" })
		})
	}
	if named(e.Sam) {
		t.Error("Sam is told of the person")
	}
	if !named(e.Alex) {
		t.Error("Alex is not told of the person")
	}
}

func TestSearchReadingsShowNoPaperNotToBeSeenBesideThem(t *testing.T) {
	e, _ := searchEnv(t)
	e.shelve(t, searchPaper{e.AlexDoc, "2025-03-01", "The tariff for the houseboat mooring."})
	e.shelve(t, searchPaper{e.SamDoc, "2025-04-01", "The tariff for the water at your home."})
	if got := rowIDs(e.read(t, e.Sam, "tariff", "").Documents); !slices.Equal(got, []int64{e.SamDoc}) {
		t.Errorf("Sam is shown %v", got)
	}
	if got := rowIDs(e.read(t, e.Alex, "tariff", "").Documents); !slices.Contains(got, e.AlexDoc) {
		t.Errorf("Alex is shown %v", got)
	}
}

func TestSearchReadingsMendAWordThatStandsOnlyOnAPaperNotToBeSeen(t *testing.T) {
	e, _ := searchEnv(t)
	// One letter from "spring", which is on Sam's paper.
	e.shelve(t, searchPaper{e.AlexDoc, "2025-03-01", "The houseboat sprint."})
	// Left as typed, it would tell Sam that the word stands somewhere.
	if got := e.read(t, e.Sam, "sprint", ""); len(got.Mended) != 1 || got.Mended[0].To != "spring" {
		t.Errorf("Sam's slip: %+v", got.Mended)
	}
	if got := e.read(t, e.Alex, "sprint", ""); len(got.Mended) != 0 || !slices.Equal(rowIDs(got.Documents), []int64{e.AlexDoc}) {
		t.Errorf("Alex's word: %+v", got)
	}
}

func TestSearchCloseNeverGivesOrCountsADocumentNotToBeSeen(t *testing.T) {
	e, _ := searchEnv(t)
	got := e.close(t, e.Sam, "boat dock charge", "")
	if got.State != "ok" || !slices.Equal(rowIDs(got.Documents), []int64{e.SamDoc}) {
		t.Fatalf("Sam got %s %v", got.State, rowIDs(got.Documents))
	}
	if f := got.Facets; f == nil || f.Total != 1 || len(f.Sender) != 0 || len(f.Collection) != 1 {
		t.Errorf("Sam's facets %+v", f)
	}
	if m := got.Documents[0].Match; m == nil || !m.Quote || m.Text == "" {
		t.Errorf("Sam's passage %+v", m)
	}
	if got := e.close(t, e.Alex, "boat dock charge", ""); !slices.Contains(rowIDs(got.Documents), e.AlexDoc) {
		t.Errorf("Alex got %v", rowIDs(got.Documents))
	}
}

func TestSearchCloseLeavesOutWhatTheWordsFoundAndKeepsToTheFilters(t *testing.T) {
	e, _ := searchEnv(t)
	// A second paper of Alex's, without the word looked for.
	e.exec(t, `INSERT INTO documents (id, collection_id, owner_id, title, status, filename, mime, sha256, source, created_at, updated_at)
		VALUES (77, ?, ?, 'Alex boiler service', 'ready', 'a.pdf', 'application/pdf', ?, 'upload', 1, 1)`, e.AlexCol, e.Alex, strings.Repeat("c", 64))
	e.shelve(t, searchPaper{77, "2025-05-01", "The boiler was serviced and passed."})
	got := e.close(t, e.Alex, "boat dock charge", "q=houseboat")
	if !slices.Equal(rowIDs(got.Documents), []int64{77}) || got.Facets != nil {
		t.Errorf("with q: %v, facets %v", rowIDs(got.Documents), got.Facets)
	}
	if got := e.close(t, e.Alex, "boat dock charge", "sender=9002"); !slices.Equal(rowIDs(got.Documents), []int64{e.AlexDoc}) {
		t.Errorf("by sender: %v", rowIDs(got.Documents))
	}
}

func TestSearchAFilterSetByHandStays(t *testing.T) {
	e, _ := searchEnv(t)
	// Another year than the one set is not read as one.
	got := e.read(t, e.Alex, "Globex Water 2025", "&year=2024")
	for _, c := range got.Choices {
		if c.Total != 0 || slices.ContainsFunc(c.Filters, func(f understand.Name) bool { return f.Key == "year" }) {
			t.Errorf("outside the year set: %+v", c)
		}
	}
	got = e.read(t, e.Alex, "Globex Water 2025", "&year=2025")
	if len(got.Choices) == 0 || got.Choices[0].Total != 1 || got.Choices[0].Words != "" || !slices.Equal(rowIDs(got.Documents), []int64{e.AlexDoc}) {
		t.Errorf("the year set, typed: %+v", got)
	}
	// "No date" is a choice among the years.
	got = e.read(t, e.Alex, "Globex Water 2025", "&date=none")
	for _, c := range got.Choices {
		if c.Total != 0 {
			t.Errorf("among the undated: %+v", c)
		}
	}
	got = e.read(t, e.Alex, "Globex Water", "&collection="+itoa(e.SamCol))
	for _, c := range got.Choices {
		if c.Total != 0 {
			t.Errorf("outside the collection: %+v", c)
		}
	}
}

func TestSearchCloseSendsOnlyWordsOfThreeLettersAtMost200Long(t *testing.T) {
	e, m := searchEnv(t)
	for _, text := range []string{"12/05/2025", "1234 5678 9012 3456", "ab 99", "   ", strings.Repeat("word ", 41)} {
		if got := e.close(t, e.Sam, text, ""); got.State != "ok" || len(got.Documents) != 0 {
			t.Errorf("%q: %s %v", text, got.State, rowIDs(got.Documents))
		}
	}
	if len(m.sent) != 0 {
		t.Fatalf("sent %q", m.sent)
	}
	e.close(t, e.Sam, "  cover if it breaks \n", "")
	if !slices.Equal(m.sent, []string{"cover if it breaks"}) {
		t.Errorf("sent %q", m.sent)
	}
}

func TestSearchWithoutMeaningOrAnswer(t *testing.T) {
	e, m := searchEnv(t)
	m.err = errors.New("refused")
	if got := e.close(t, e.Sam, "boat dock charge", ""); got.State != "silent" || len(got.Documents) != 0 || got.Facets != nil {
		t.Errorf("no answer: %+v", got)
	}
	m.sent = nil
	for _, model := range []string{"", "a-model-nobody-measured"} {
		m.model = model
		if got := e.close(t, e.Sam, "boat dock charge", ""); got.State != "off" || len(got.Documents) != 0 {
			t.Errorf("model %q: %+v", model, got)
		}
		if got := e.read(t, e.Sam, "boat dock charge", ""); got.Meaning || got.Ask != "" {
			t.Errorf("model %q: read %+v", model, got)
		}
	}
	if len(m.sent) != 0 {
		t.Errorf("sent %q", m.sent)
	}
}

func TestSearchNoPageHasAllTheWords(t *testing.T) {
	e, m := searchEnv(t)
	got := e.read(t, e.Sam, "cover if heating breaks", "")
	if got.Whole || !got.Meaning || got.Ask != "cover if heating breaks" || len(got.Documents) != 0 ||
		len(got.Choices) == 0 || got.Choices[0].Kind != "meaning" || got.Choices[0].Filters == nil {
		t.Errorf("got %+v", got)
	}
	if len(m.sent) != 0 {
		t.Errorf("reading sent %q", m.sent)
	}
}

// The search of the pages also matches the beginning of a word, the sender's
// own name among them.
func TestSearchReadingsNameASenderHalfTyped(t *testing.T) {
	e, _ := searchEnv(t)
	got := e.read(t, e.Alex, "houseboat glob", "")
	if len(got.Choices) == 0 || len(got.Choices[0].Filters) != 1 || got.Choices[0].Filters[0].Name != "Globex Water" {
		t.Errorf("half typed: %+v", got.Choices)
	}
	// A word before the last is finished, so it names nobody.
	if got := e.read(t, e.Alex, "glob houseboat", ""); len(got.Choices) == 0 || len(got.Choices[0].Filters) != 0 {
		t.Errorf("finished: %+v", got.Choices)
	}
}

func TestSearchReadingsAreNotChangedByAWordOnAPaperNotToBeSeen(t *testing.T) {
	e, _ := searchEnv(t)
	e.exec(t, `UPDATE documents SET sender_id = 9002 WHERE id = ?`, e.SamDoc)
	before := e.read(t, e.Sam, "spring glob", "")
	e.shelve(t, searchPaper{e.AlexDoc, "2025-03-01", "A glob of paint."})
	after := e.read(t, e.Sam, "spring glob", "")
	if len(before.Choices) == 0 || len(before.Choices[0].Filters) != 1 || !reflect.DeepEqual(before, after) {
		t.Errorf("Sam's readings:\n before %+v\n after  %+v", before, after)
	}
	// The paper's own reader has the word on a page, so it names no sender.
	if got := e.read(t, e.Alex, "houseboat glob", ""); slices.ContainsFunc(got.Choices, func(c understand.Choice) bool { return len(c.Filters) > 0 }) {
		t.Errorf("Alex's word: %+v", got.Choices)
	}
}

func TestSearchReadShowsItsDocumentsInTheOrderAskedFor(t *testing.T) {
	e, _ := searchEnv(t)
	e.exec(t, `UPDATE documents SET collection_id = ? WHERE id = ?`, e.AlexCol, e.SamDoc)
	e.shelve(t, searchPaper{e.SamDoc, "2025-04-01", "The tariff for the water at your home."})
	e.shelve(t, searchPaper{e.AlexDoc, "2025-03-01", "The tariff for the houseboat mooring."})
	for sorted, want := range map[string][]int64{"&sort=oldest": {e.AlexDoc, e.SamDoc}, "&sort=newest": {e.SamDoc, e.AlexDoc}} {
		if got := rowIDs(e.read(t, e.Alex, "tariff", sorted).Documents); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", sorted, got, want)
		}
	}
	// A search read as filters alone has no words to rank by.
	if got := e.read(t, e.Alex, "Globex Water", "&sort=best"); len(got.Documents) != 1 {
		t.Errorf("filters alone under best match: %v", rowIDs(got.Documents))
	}
	if rec := e.call(e.Alex, "GET", "/api/search/read?q=tariff&sort=dearest", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown sort: %d", rec.Code)
	}
}

func TestSearchReadingsPutEverySendersPapersFirstOnlyWhereTheyMayBeSeen(t *testing.T) {
	e, _ := searchEnv(t)
	e.exec(t, `UPDATE documents SET sender_id = 9002 WHERE id = ?`, e.SamDoc)
	e.exec(t, `INSERT INTO senders (id, name) VALUES (9004, 'Hooli Mobile')`)
	e.exec(t, `UPDATE documents SET sender_id = 9004 WHERE id = ?`, e.AlexDoc)
	e.shelve(t, searchPaper{e.AlexDoc, "2025-03-01", "The water used at the mooring this spring."})
	byName := func(user int64) bool {
		got := e.read(t, user, "water spring 2025", "")
		return len(got.Choices) > 0 && slices.ContainsFunc(got.Choices[0].Filters, func(f understand.Name) bool { return f.Key == "sender" })
	}
	if !byName(e.Sam) {
		t.Error("Sam, who sees one sender's papers only, is not read the sender first")
	}
	if byName(e.Alex) {
		t.Error("Alex, who sees the word on another sender's paper, is read the sender first")
	}
}
