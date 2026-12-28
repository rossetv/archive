package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/limits"
	"github.com/rossetv/archive/internal/query"
	"github.com/rossetv/archive/internal/search"
)

var (
	alex = authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Download | authz.Edit | authz.Trash}
	sam  = authz.Principal{UserID: 2, Collections: []int64{2}, Perms: authz.View | authz.Restore | authz.EmptyTrash}
)

func newStore(t *testing.T) *Store {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	x := func(q string, a ...any) {
		if _, err := d.W.Exec(q, a...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	x(`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 1), (2, 'sam@example.com', 'Sam', 1)`)
	x(`INSERT INTO collections (id, name) VALUES (1, 'Household'), (2, 'Sam private')`)
	x(`INSERT INTO senders (id, name) VALUES (10, 'Acme Energy'), (11, 'Sam Only Ltd')`)
	x(`INSERT INTO tags (id, name) VALUES (20, 'house'), (21, 'bills')`)
	sha := strings.Repeat("a", 64)
	doc := func(id, coll, owner int64, title, date string, created int64, status, step string, sender any, trashed any) {
		var dt any
		if date != "" {
			dt = date
		}
		x(`INSERT INTO documents (id, collection_id, owner_id, title, doc_date, sender_id, status, step, reason, filename, mime, sha256,
			size, pages, source, source_detail, created_at, updated_at, trashed_at, trashed_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'why', 'f.pdf', 'application/pdf', ?, 10, 2, 'email', 'a@example.com'||char(10)||'Hello', ?, ?, ?, ?)`,
			id, coll, owner, title, dt, sender, status, step, sha, created, created, trashed, owner)
	}
	doc(1, 1, 1, "beta", "2026-01-10", 100, "ready", "", 10, nil)
	doc(2, 1, 1, "Alpha", "2026-01-10", 100, "ready", "", 10, nil)
	doc(3, 1, 1, "gamma", "2025-05-01", 300, "ready", "", nil, nil)
	doc(4, 1, 1, "delta", "", 1735689600, "ready", "", nil, nil)
	doc(5, 1, 1, "epsilon", "2026-01-10", 100, "processing", "text", nil, nil)
	doc(9, 1, 1, "alpha", "2026-01-10", 100, "needs_look", "date", nil, nil)
	doc(6, 2, 2, "sam secret", "2026-01-10", 100, "ready", "", 11, nil)
	doc(7, 2, 2, "sam trashed", "2026-01-10", 100, "ready", "", 11, 1000)
	doc(8, 1, 1, "alex trashed", "2026-01-10", 100, "ready", "", 10, 1000)
	x(`INSERT INTO document_tags VALUES (1, 20), (1, 21), (2, 20), (6, 21)`)
	x(`INSERT INTO pages (document_id, page, text, source) VALUES (1, 1, 'page one', 'layer')`)
	x(`INSERT INTO history (id, document_id, at, user_id, field, old, new) VALUES
		(1, 1, 10, 1, 'created', NULL, '"Filed from email"'),
		(2, 1, 20, 1, 'sender', '{"id":9,"name":"Old Co"}', '{"id":10,"name":"Acme Energy"}'),
		(3, 1, 30, 1, 'sender', '{"id":10,"name":"Acme Energy"}', '{"id":11,"name":"Newer Co"}'),
		(4, 1, 40, 1, 'tags', '[]', '[{"id":20,"name":"house"}]')`)
	s := New(d)
	s.Now = func() time.Time { return time.Unix(1000, 0).Add(limits.TrashRetention - 36*time.Hour) }
	return s
}

// indexNote gives each document a search row holding "x" in its notes.
func indexNote(t *testing.T, s *Store, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		tx, err := s.db.W.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := search.IndexMeta(context.Background(), tx, id, "t", "", nil, "x"); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
}

func listAll(t *testing.T, s *Store, p authz.Principal, f query.Filter, sort query.Sort, limit int) []int64 {
	t.Helper()
	var out []int64
	cur := ""
	for range 20 {
		r, err := s.List(context.Background(), p, f, sort, cur, limit)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range r.Documents {
			out = append(out, d.ID)
		}
		if cur = r.NextCursor; cur == "" {
			return out
		}
	}
	t.Fatal("cursor never ended")
	return nil
}

func TestSortsAndStableCursorPaging(t *testing.T) {
	s := newStore(t)
	want := map[query.Sort][]int64{
		query.SortNewest: {9, 5, 2, 1, 3, 4},
		query.SortOldest: {3, 1, 2, 5, 9, 4},
		query.SortAdded:  {4, 3, 9, 5, 2, 1},
		query.SortTitle:  {2, 9, 1, 4, 5, 3},
	}
	for sort, order := range want {
		for _, limit := range []int{1, 2, 4, 100} {
			if got := listAll(t, s, alex, query.Filter{}, sort, limit); !slices.Equal(got, order) {
				t.Errorf("sort %s limit %d: got %v want %v", sort, limit, got, order)
			}
		}
	}
}

func TestScopeHidesOtherCollections(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	for _, id := range []int64{6, 7, 999} {
		if _, err := s.Get(ctx, alex, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%d) = %v, want ErrNotFound", id, err)
		}
		if _, err := s.PageText(ctx, alex, id, 1); !errors.Is(err, ErrNotFound) {
			t.Errorf("PageText(%d) = %v, want ErrNotFound", id, err)
		}
	}
	// Alex can see his own trashed doc only with a trash permission, never Sam's.
	if _, err := s.Get(ctx, alex, 8); err != nil {
		t.Errorf("own trashed doc: %v", err)
	}
	if _, err := s.Get(ctx, authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View}, 8); !errors.Is(err, ErrNotFound) {
		t.Errorf("trashed doc without trash perm: %v", err)
	}
	r, _ := s.List(ctx, alex, query.Filter{}, "", "", 100)
	if r.Total != 6 || len(r.Documents) != 6 {
		t.Errorf("total %d rows %d, want 6", r.Total, len(r.Documents))
	}
	f, err := s.Facets(ctx, alex, query.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if f.Total != 6 || len(f.Collection) != 1 || f.Collection[0].Name != "Household" {
		t.Errorf("facets leak: %+v", f)
	}
	for _, v := range f.Sender {
		if v.Name == "Sam Only Ltd" {
			t.Error("sender of an out-of-scope document is listed")
		}
	}
	for _, v := range f.Tag {
		if v.Name == "bills" && v.Count != 1 {
			t.Errorf("bills count %d counts Sam's document", v.Count)
		}
	}
	tr, _ := s.Trash(ctx, alex)
	if len(tr.Documents) != 1 || tr.Documents[0].ID != 8 {
		t.Errorf("trash: %+v", tr)
	}
	if a, _ := s.Arrivals(ctx, alex); len(a.Processing) != 1 || a.Processing[0].ID != 5 || len(a.NeedsLook) != 1 || a.NeedsLook[0].ID != 9 {
		t.Errorf("arrivals: %+v", a)
	}
}

func TestNoDateFilterListsUndatedDocumentsAndFacetsCountThem(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if got := listAll(t, s, alex, query.Filter{NoDate: true}, "", 100); !slices.Equal(got, []int64{4}) {
		t.Errorf("undated list: %v", got)
	}
	f, err := s.Facets(ctx, alex, query.Filter{})
	if err != nil || f.NoDate != 1 {
		t.Errorf("no_date %d (%v), want 1", f.NoDate, err)
	}
	// The count ignores the choice itself, so it stays put once chosen.
	f, err = s.Facets(ctx, alex, query.Filter{NoDate: true})
	if err != nil || f.NoDate != 1 || f.Total != 1 {
		t.Errorf("chosen: no_date %d total %d (%v)", f.NoDate, f.Total, err)
	}
}

func TestNoDateCountIsZeroUnderADateRange(t *testing.T) {
	s := newStore(t)
	f, err := s.Facets(context.Background(), alex, query.Filter{From: "1900-01-01", To: "2100-01-01"})
	if err != nil || f.NoDate != 0 {
		t.Errorf("no_date %d (%v), want 0 under a date range", f.NoDate, err)
	}
}

func TestNoDateCountIgnoresSelectedYears(t *testing.T) {
	s := newStore(t)
	f, err := s.Facets(context.Background(), alex, query.Filter{Years: []int{1999}})
	if err != nil || f.NoDate != 1 {
		t.Errorf("no_date %d (%v), want 1 under a year choice", f.NoDate, err)
	}
	sum := 0
	all, _ := s.Facets(context.Background(), alex, query.Filter{})
	for _, y := range all.Year {
		sum += y.Count
	}
	if sum+all.NoDate != all.Total {
		t.Errorf("years %d + no_date %d != total %d", sum, all.NoDate, all.Total)
	}
}

func TestFacetIgnoresOwnSelection(t *testing.T) {
	s := newStore(t)
	f, err := s.Facets(context.Background(), alex, query.Filter{Senders: []int64{10}})
	if err != nil {
		t.Fatal(err)
	}
	if f.Total != 2 || len(f.Sender) != 1 || f.Sender[0].Count != 2 {
		t.Errorf("total %d senders %+v", f.Total, f.Sender)
	}
	n, err := s.Facets(context.Background(), alex, query.Filter{Statuses: []string{"needs"}})
	if err != nil || n.Total != 1 {
		t.Errorf("needs filter: %v %+v", err, n)
	}
}

func TestGetShape(t *testing.T) {
	s := newStore(t)
	d, err := s.Get(context.Background(), alex, 1)
	if err != nil {
		t.Fatal(err)
	}
	if d.Via.From != "a@example.com" || d.Via.Subject != "Hello" || len(d.Tags) != 2 || d.Tags[0].Name != "bills" {
		t.Errorf("row: %+v", d.DocumentRow)
	}
	if want := []string{"view", "download", "edit", "trash", "rerun"}; !slices.Equal(d.Actions, want) {
		t.Errorf("actions %v", d.Actions)
	}
	// Newest first; the older sender change was replaced by the later one.
	if len(d.History) != 4 || d.History[0].What != "Added tag house" || !d.History[0].CanUndo {
		t.Fatalf("history: %+v", d.History)
	}
	if !d.History[1].CanUndo || d.History[2].CanUndo || d.History[3].CanUndo || d.History[3].Kind != "created" {
		t.Errorf("can_undo wrong: %+v", d.History)
	}
	if d.History[1].What != "Changed sender from Acme Energy to Newer Co" {
		t.Errorf("what: %q", d.History[1].What)
	}
	p, _ := s.Get(context.Background(), alex, 5)
	if p.Step == nil || *p.Step != 1 || slices.Contains(p.Actions, "rerun") {
		t.Errorf("processing doc: step %v actions %v", p.Step, p.Actions)
	}
	n, _ := s.Get(context.Background(), alex, 9)
	if n.Status != "needs" || n.Fix != "date" || n.Reason != "why" {
		t.Errorf("needs doc: %+v", n.DocumentRow)
	}
}

func TestTrashedGetAndDaysLeft(t *testing.T) {
	s := newStore(t)
	d, err := s.Get(context.Background(), sam, 7)
	if err != nil || !d.InTrash || !slices.Equal(d.Actions, []string{"restore", "delete_forever"}) {
		t.Fatalf("%v %+v", err, d)
	}
	tr, _ := s.Trash(context.Background(), sam)
	if len(tr.Documents) != 1 || tr.Documents[0].DaysLeft == nil || *tr.Documents[0].DaysLeft != 2 {
		t.Errorf("trash: %+v", tr.Documents)
	}
}

func TestPageText(t *testing.T) {
	s := newStore(t)
	r, err := s.PageText(context.Background(), alex, 1, 1)
	if err != nil || r.Text != "page one" || r.TotalPages != 2 || r.Ranges == nil {
		t.Errorf("%v %+v", err, r)
	}
	if r, err = s.PageText(context.Background(), alex, 1, 2); err != nil || r.Text != "" {
		t.Errorf("page without text: %v %+v", err, r)
	}
	if _, err = s.PageText(context.Background(), alex, 1, 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("page past the end: %v", err)
	}
}

func TestBestFollowsSearchOrderAndDropsOutOfScopeHits(t *testing.T) {
	s := newStore(t)
	indexNote(t, s, 1, 2, 3, 6)
	s.Search = func(_ context.Context, _ authz.Principal, _ string, _ query.Filter) ([]int64, error) {
		return []int64{6, 3, 1, 2}, nil
	}
	var asked []int64
	s.Snippet = func(_ context.Context, _ string, ids []int64) ([]Hit, error) {
		asked = ids
		return []Hit{{DocumentID: 3, Page: 1, Text: "gamma line", Ranges: [][2]int{{0, 5}}}}, nil
	}
	f := query.Filter{Q: "x"}
	if got := listAll(t, s, alex, f, "", 2); !slices.Equal(got, []int64{3, 1, 2}) {
		t.Errorf("best order %v", got)
	}
	r, _ := s.List(context.Background(), alex, f, "", "", 1)
	if r.Total != 3 || r.Sort != "best" || r.Documents[0].Match == nil || r.Documents[0].Match.Text != "gamma line" {
		t.Errorf("%+v", r)
	}
	if !slices.Equal(asked, []int64{3}) {
		t.Errorf("snippets asked for %v, want only the row shown", asked)
	}
	if got := listAll(t, s, alex, f, query.SortTitle, 2); !slices.Equal(got, []int64{2, 1, 3}) {
		t.Errorf("title order within search %v", got)
	}
}

func TestBadSortAndCursorAreInvalid(t *testing.T) {
	s := newStore(t)
	if _, err := s.List(context.Background(), alex, query.Filter{}, "best", "", 5); !errors.Is(err, ErrInvalid) {
		t.Errorf("best without q: %v", err)
	}
	if _, err := s.List(context.Background(), alex, query.Filter{}, "", "!!", 5); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad cursor: %v", err)
	}
}

func TestFacetCountsFollowTheSearchAndMatchClicks(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	indexNote(t, s, 1, 3, 5, 6)
	s.Search = func(_ context.Context, _ authz.Principal, _ string, _ query.Filter) ([]int64, error) {
		return []int64{1, 3, 5, 6}, nil
	}
	f, err := s.Facets(ctx, alex, query.Filter{Q: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Total != 3 {
		t.Errorf("total %d, want the 3 hits alex may see", f.Total)
	}
	if len(f.Sender) != 1 || f.Sender[0].Count != 1 {
		t.Errorf("senders %+v", f.Sender)
	}
	for _, v := range f.Status {
		got, err := s.List(ctx, alex, query.Filter{Q: "x", Statuses: []string{v.Value}}, "", "", 50)
		if err != nil || got.Total != v.Count {
			t.Errorf("status %s: facet %d, list %d (%v)", v.Value, v.Count, got.Total, err)
		}
	}
	if f, err = s.Facets(ctx, alex, query.Filter{Q: "!!"}); err != nil || f.Total != 0 || len(f.Status) != 0 {
		t.Errorf("a query with no words matches nothing: %v %+v", err, f)
	}
}

func TestReadsNeedViewAndTrashNeedsATrashPerm(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	noView := authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.Download | authz.Trash}
	if _, err := s.List(ctx, noView, query.Filter{}, "", "", 10); !errors.Is(err, ErrForbidden) {
		t.Errorf("List = %v, want ErrForbidden", err)
	}
	if _, err := s.Facets(ctx, noView, query.Filter{}); !errors.Is(err, ErrForbidden) {
		t.Errorf("Facets = %v, want ErrForbidden", err)
	}
	if _, err := s.Arrivals(ctx, noView); !errors.Is(err, ErrForbidden) {
		t.Errorf("Arrivals = %v, want ErrForbidden", err)
	}
	for id := int64(1); id <= 8; id++ {
		if _, err := s.Get(ctx, noView, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%d) = %v, want ErrNotFound", id, err)
		}
		if _, err := s.PageText(ctx, noView, id, 1); !errors.Is(err, ErrNotFound) {
			t.Errorf("PageText(%d) = %v, want ErrNotFound", id, err)
		}
	}
	viewOnly := authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View}
	if _, err := s.Trash(ctx, viewOnly); !errors.Is(err, ErrForbidden) {
		t.Errorf("Trash without trash perms = %v, want ErrForbidden", err)
	}
}

func TestRowsAndFacetsAmongTheIDsStayInScope(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	ids := []int64{3, 6, 8, 1, 999} // 6 is Sam's, 8 is in the Trash
	rows, err := s.RowsOf(ctx, alex, ids)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, r := range rows {
		got = append(got, r.ID)
	}
	if !slices.Equal(got, []int64{3, 1}) {
		t.Errorf("rows %v", got)
	}
	f, err := s.FacetsAmong(ctx, alex, query.Filter{}, ids)
	if err != nil || f.Total != 2 || len(f.Sender) != 1 || f.Sender[0].Count != 1 {
		t.Errorf("facets %+v, %v", f, err)
	}
	if f, err = s.FacetsAmong(ctx, alex, query.Filter{}, nil); err != nil || f.Total != 0 {
		t.Errorf("among none: %+v, %v", f, err)
	}
	noView := authz.Principal{UserID: 1, Collections: []int64{1}}
	if _, err := s.RowsOf(ctx, noView, ids); !errors.Is(err, ErrForbidden) {
		t.Errorf("RowsOf = %v", err)
	}
}
