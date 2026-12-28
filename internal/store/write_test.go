package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/query"
)

var boss = authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Edit | authz.Trash | authz.Restore | authz.EmptyTrash}

func str(s string) *string { return &s }

func one[T any](t *testing.T, s *Store, q string, args ...any) T {
	t.Helper()
	var v T
	if err := s.db.R.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func hist(t *testing.T, s *Store, doc int64) (fields []string) {
	t.Helper()
	rs, err := s.db.R.Query("SELECT field FROM history WHERE document_id = ? AND id > 4 ORDER BY id", doc)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var f string
		_ = rs.Scan(&f)
		fields = append(fields, f)
	}
	return fields
}

func TestEditRecordsHistoryAndMarksPersonFields(t *testing.T) {
	s := newStore(t)
	s.Now = time.Now // the fixture's 1970 clock would refuse these dates
	ctx := context.Background()
	resp, err := s.Edit(ctx, alex, 1, api.PatchRequest{
		Title:   str("  Winter bill "),
		Date:    str("2026-02-03"),
		Sender:  &api.SetRef{Name: "Brand New Ltd"},
		Type:    &api.SetRef{Name: "Invoice"},
		People:  &[]api.SetRef{{Name: "Sam"}},
		Note:    str("check it"),
		AddTags: []api.SetRef{{Name: "urgent"}},
		// tag 20 (house) is removed, bills (21) stays
		RemoveTags: []int64{20},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Title != "Winter bill" || resp.Date != "2026-02-03" || resp.Sender.Name != "Brand New Ltd" || resp.Note != "check it" {
		t.Fatalf("response %+v", resp.DocumentRow)
	}
	want := classify.FieldTitle | classify.FieldDate | classify.FieldSender | classify.FieldType | classify.FieldPerson | classify.FieldNote | classify.FieldTags
	if got := one[int64](t, s, "SELECT set_by_person FROM documents WHERE id = 1"); classify.Field(got) != want {
		t.Errorf("set_by_person %b want %b", got, want)
	}
	if got := hist(t, s, 1); !slices.Equal(got, []string{"title", "note", "date", "sender", "type", "person", "tags"}) {
		t.Errorf("history fields %v", got)
	}
	if got := one[string](t, s, "SELECT old FROM history WHERE document_id = 1 AND field = 'tags' AND id > 4"); got != `[{"id":21,"name":"bills"},{"id":20,"name":"house"}]` {
		t.Errorf("tags old %s", got)
	}
	urgent := one[int64](t, s, "SELECT id FROM tags WHERE name = 'urgent'")
	if got := one[string](t, s, "SELECT new FROM history WHERE document_id = 1 AND field = 'tags' AND id > 4"); got != fmt.Sprintf(`[{"id":21,"name":"bills"},{"id":%d,"name":"urgent"}]`, urgent) {
		t.Errorf("tags new %s", got)
	}
	if got := one[string](t, s, "SELECT old FROM history WHERE document_id = 1 AND field = 'sender' AND id > 4"); got != `{"id":10,"name":"Acme Energy"}` {
		t.Errorf("sender old %s", got)
	}
}

func TestEditNoChangeWritesNothing(t *testing.T) {
	s := newStore(t)
	if _, err := s.Edit(context.Background(), alex, 1, api.PatchRequest{Title: str("beta"), Sender: &api.SetRef{ID: 10}, RemoveTags: []int64{999}}); err != nil {
		t.Fatal(err)
	}
	if h := hist(t, s, 1); len(h) != 0 {
		t.Errorf("history %v", h)
	}
	if got := one[int64](t, s, "SELECT set_by_person FROM documents WHERE id = 1"); got != 0 {
		t.Errorf("set_by_person %d", got)
	}
}

func TestEditCannotReachOtherScopesOrTrash(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	patch := api.PatchRequest{Title: str("mine now")}
	_, missing := s.Edit(ctx, alex, 999, patch)
	for name, id := range map[string]int64{"other user's": 6, "other user's trashed": 7, "own trashed": 8, "missing": 999} {
		if _, err := s.Edit(ctx, alex, id, patch); !errors.Is(err, ErrNotFound) || err.Error() != missing.Error() {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := one[string](t, s, "SELECT title FROM documents WHERE id = 6"); got != "sam secret" {
		t.Errorf("other user's document changed to %q", got)
	}
	if _, err := s.Edit(ctx, sam, 6, patch); !errors.Is(err, ErrForbidden) {
		t.Errorf("no edit perm: %v", err)
	}
	if _, err := s.Edit(ctx, authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.Edit}, 1, patch); !errors.Is(err, ErrNotFound) {
		t.Errorf("no view perm: %v", err)
	}
	two := int64(2)
	if _, err := s.Edit(ctx, alex, 1, api.PatchRequest{Collection: &two}); !errors.Is(err, ErrInvalid) {
		t.Errorf("collection out of scope: %v", err)
	}
}

func TestEditRejectsBadInput(t *testing.T) {
	s := newStore(t)
	for name, r := range map[string]api.PatchRequest{
		"empty title":    {Title: str(" ")},
		"bad date":       {Date: str("03/02/2026")},
		"unknown sender": {Sender: &api.SetRef{ID: 4242}},
		"long note":      {Note: str(string(make([]rune, 3000)) + "x")},
		"blank tag":      {AddTags: []api.SetRef{{Name: " "}}},
	} {
		if _, err := s.Edit(context.Background(), alex, 1, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := one[string](t, s, "SELECT title FROM documents WHERE id = 1"); got != "beta" {
		t.Errorf("title %q", got)
	}
}

func TestEditClearsDateAndSender(t *testing.T) {
	s := newStore(t)
	resp, err := s.Edit(context.Background(), alex, 1, api.PatchRequest{Date: str(""), Sender: &api.SetRef{}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Date != "" || resp.Sender != nil {
		t.Errorf("not cleared: %+v", resp.DocumentRow)
	}
}

func TestUndoRestoresEarlierValue(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if _, err := s.Edit(ctx, alex, 1, api.PatchRequest{Sender: &api.SetRef{Name: "Zed"}, AddTags: []api.SetRef{{Name: "x"}}}); err != nil {
		t.Fatal(err)
	}
	sender := one[int64](t, s, "SELECT id FROM history WHERE document_id = 1 AND field = 'sender' AND id > 4")
	tags := one[int64](t, s, "SELECT id FROM history WHERE document_id = 1 AND field = 'tags' AND id > 4")
	resp, err := s.Undo(ctx, alex, sender)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Sender == nil || resp.Sender.Name != "Acme Energy" {
		t.Errorf("sender %+v", resp.Sender)
	}
	if _, err := s.Undo(ctx, alex, sender); !errors.Is(err, ErrInvalid) {
		t.Errorf("second undo: %v", err)
	}
	resp, err = s.Undo(ctx, alex, tags)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Tags) != 2 || resp.Tags[0].Name != "bills" || resp.Tags[1].Name != "house" {
		t.Errorf("tags %+v", resp.Tags)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM history WHERE document_id = 1 AND undone_at IS NOT NULL"); got != 2 {
		t.Errorf("undone rows %d", got)
	}
}

func TestUndoRefusesWhenLaterEditReplacedIt(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	for _, n := range []string{"One", "Two"} {
		if _, err := s.Edit(ctx, alex, 1, api.PatchRequest{Title: str(n)}); err != nil {
			t.Fatal(err)
		}
	}
	first := one[int64](t, s, "SELECT MIN(id) FROM history WHERE document_id = 1 AND field = 'title'")
	if _, err := s.Undo(ctx, alex, first); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
	if got := one[string](t, s, "SELECT title FROM documents WHERE id = 1"); got != "Two" {
		t.Errorf("title %q", got)
	}
}

func TestUndoSurvivesAMergedValue(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if _, err := s.Edit(ctx, alex, 1, api.PatchRequest{Sender: &api.SetRef{Name: "Zed"}}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"UPDATE documents SET sender_id = NULL WHERE sender_id = 10", "DELETE FROM senders WHERE id = 10"} {
		if _, err := s.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	hid := one[int64](t, s, "SELECT id FROM history WHERE document_id = 1 AND field = 'sender' AND id > 4")
	resp, err := s.Undo(ctx, alex, hid)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Sender == nil || resp.Sender.Name != "Acme Energy" {
		t.Errorf("sender %+v", resp.Sender)
	}
}

func TestUndoStaysInScope(t *testing.T) {
	s := newStore(t)
	// history entry 2 belongs to alex's document; sam cannot see it, and holds no edit right anyway
	if _, err := s.Undo(context.Background(), authz.Principal{UserID: 2, Collections: []int64{2}, Perms: authz.View | authz.Edit}, 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if _, err := s.Undo(context.Background(), alex, 1); !errors.Is(err, ErrInvalid) {
		t.Errorf("created entry: %v", err)
	}
}

func TestEditUpdatesSearchIndex(t *testing.T) {
	s := newStore(t)
	match := func(q string) []int64 {
		rs, err := s.db.R.Query("SELECT rowid FROM fts WHERE fts MATCH ?", q)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rs.Close() }()
		var out []int64
		for rs.Next() {
			var id int64
			_ = rs.Scan(&id)
			out = append(out, id)
		}
		return out
	}
	if _, err := s.Edit(context.Background(), alex, 1, api.PatchRequest{Title: str("zebra crossing"), Sender: &api.SetRef{Name: "Quokka Corp"}, Note: str("marmot")}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"zebra", "quokka", "marmot", "bills"} {
		if got := match(q); !slices.Equal(got, []int64{100000}) {
			t.Errorf("%s: %v", q, got)
		}
	}
	if _, err := s.Edit(context.Background(), alex, 1, api.PatchRequest{RemoveTags: []int64{21}}); err != nil {
		t.Fatal(err)
	}
	if got := match("bills"); len(got) != 0 {
		t.Errorf("removed tag still found: %v", got)
	}
}

func TestBulkSkipsOutOfScopeAndUndoes(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	r, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{1, 2, 2, 6, 7, 8, 999}, Op: "add_tag", Value: &api.SetRef{Name: "urgent"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if r.Count != 2 || r.Batch == "" {
		t.Fatalf("got %+v", r)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM document_tags dt JOIN tags t ON t.id = dt.tag_id WHERE t.name = 'urgent'"); got != 2 {
		t.Errorf("tagged %d", got)
	}
	// a later edit to one document's tags blocks undoing just that one
	if _, err := s.Edit(ctx, alex, 1, api.PatchRequest{AddTags: []api.SetRef{{Name: "other"}}}); err != nil {
		t.Fatal(err)
	}
	u, err := s.UndoBatch(ctx, boss, r.Batch)
	if err != nil || u.Count != 1 {
		t.Fatalf("undo %+v %v", u, err)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM document_tags WHERE document_id = 2 AND tag_id > 21"); got != 0 {
		t.Errorf("doc 2 still tagged")
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM document_tags WHERE document_id = 1 AND tag_id > 21"); got != 2 {
		t.Errorf("doc 1 tags changed: %d", got)
	}
}

func TestBulkAllOrNothingOnBadValue(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	for name, r := range map[string]api.BulkRequest{
		"too many ids":  {IDs: []int64{1, 2, 3}, Op: "set_type", Value: &api.SetRef{Name: "Bill"}},
		"no ids":        {Op: "set_type", Value: &api.SetRef{Name: "Bill"}},
		"unknown op":    {IDs: []int64{1}, Op: "explode"},
		"unknown value": {IDs: []int64{1}, Op: "set_sender", Value: &api.SetRef{ID: 4242}},
		"rerun":         {IDs: []int64{1}, Op: "rerun", What: "text"},
	} {
		if _, err := s.Bulk(ctx, alex, r, 2); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM history WHERE id > 4"); got != 0 {
		t.Errorf("history rows %d", got)
	}
	if _, err := s.Bulk(ctx, sam, api.BulkRequest{IDs: []int64{6}, Op: "set_type", Value: &api.SetRef{Name: "Bill"}}, 0); !errors.Is(err, ErrForbidden) {
		t.Errorf("no edit perm: %v", err)
	}
}

func TestBulkSetAndClear(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	r, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "set_sender", Value: &api.SetRef{Name: "Acme Energy"}}, 0)
	if err != nil || r.Count != 1 { // docs 1 and 2 already have it
		t.Fatalf("%+v %v", r, err)
	}
	r, err = s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{1, 2, 3}, Op: "set_sender"}, 0)
	if err != nil || r.Count != 3 {
		t.Fatalf("clear %+v %v", r, err)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id IN (1,2,3) AND sender_id IS NOT NULL"); got != 0 {
		t.Errorf("senders left %d", got)
	}
}

func TestTrashLifecycle(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	live := func(p authz.Principal) []int64 { return listAll(t, s, p, query.Filter{}, query.SortNewest, 100) }
	if err := s.MoveToTrash(ctx, alex, 1); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(live(alex), 1) {
		t.Error("trashed document still listed")
	}
	if err := s.MoveToTrash(ctx, alex, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("trash twice: %v", err)
	}
	if err := s.MoveToTrash(ctx, alex, 6); !errors.Is(err, ErrNotFound) {
		t.Errorf("other scope: %v", err)
	}
	if err := s.Restore(ctx, alex, 1); !errors.Is(err, ErrForbidden) {
		t.Errorf("restore without perm: %v", err)
	}
	if err := s.Restore(ctx, boss, 1); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(live(alex), 1) || one[sql.NullInt64](t, s, "SELECT trashed_by FROM documents WHERE id = 1").Valid {
		t.Error("restore left trash marks")
	}
	if err := s.Restore(ctx, boss, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("restore live: %v", err)
	}
}

func TestTrashedByClaudeIsMarked(t *testing.T) {
	s := newStore(t)
	c := alex
	c.ViaClaude = true
	if err := s.MoveToTrash(context.Background(), c, 1); err != nil {
		t.Fatal(err)
	}
	if !one[bool](t, s, "SELECT trashed_via_claude FROM documents WHERE id = 1") || one[int64](t, s, "SELECT trashed_by FROM documents WHERE id = 1") != 1 {
		t.Error("claude mark missing")
	}
}

func TestBulkTrashUndo(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	r, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{1, 2, 6}, Op: "trash"}, 0)
	if err != nil || r.Count != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := s.UndoBatch(ctx, authz.Principal{UserID: 2, Collections: []int64{2}, Perms: authz.View | authz.Restore}, r.Batch); err != nil {
		t.Fatal(err)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id IN (1,2) AND trashed_at IS NOT NULL"); got != 2 {
		t.Errorf("another user's undo restored documents: %d", got)
	}
	u, err := s.UndoBatch(ctx, boss, r.Batch)
	if err != nil || u.Count != 2 {
		t.Fatalf("%+v %v", u, err)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id IN (1,2) AND trashed_at IS NOT NULL"); got != 0 {
		t.Errorf("still trashed: %d", got)
	}
}

func TestDeleteForeverNeedsStepUpAndRemovesEverything(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if _, err := s.Edit(ctx, alex, 8, api.PatchRequest{Title: str("x")}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.DeleteForever(ctx, boss, 1, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("live document: %v", err)
	}
	if err := s.DeleteForever(ctx, boss, 8, false); !errors.Is(err, ErrForbidden) {
		t.Errorf("no step-up: %v", err)
	}
	if err := s.DeleteForever(ctx, alex, 8, true); !errors.Is(err, ErrForbidden) {
		t.Errorf("no perm: %v", err)
	}
	if err := s.DeleteForever(ctx, boss, 7, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("other scope: %v", err)
	}
	// give doc 8 an index row, history and tags, then delete
	if _, err := s.db.W.Exec(`INSERT INTO fts (rowid, title, sender, tags, notes, text) VALUES (800000, 'alex trashed', '', '', '', '')`); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteForever(ctx, boss, 8, true); err != nil {
		t.Fatal(err)
	}
	if one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 8")+one[int](t, s, "SELECT COUNT(*) FROM fts WHERE rowid = 800000") != 0 {
		t.Error("document or index row left")
	}
	if one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 7") != 1 {
		t.Error("document outside scope was deleted")
	}
}

func TestEmptyTrashIsScopedAndNeedsStepUp(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if _, err := s.EmptyTrash(ctx, boss, "", false); !errors.Is(err, ErrForbidden) {
		t.Errorf("no step-up: %v", err)
	}
	if _, err := s.EmptyTrash(ctx, alex, "", true); !errors.Is(err, ErrForbidden) {
		t.Errorf("no perm: %v", err)
	}
	if err := s.MoveToTrash(ctx, alex, 2); err != nil {
		t.Fatal(err)
	}
	n, err := s.EmptyTrash(ctx, boss, mark(t, s, boss), true)
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id IN (2, 8)") != 0 || one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 7") != 1 {
		t.Error("wrong documents deleted")
	}
}

func mark(t *testing.T, s *Store, p authz.Principal) string {
	t.Helper()
	m, err := s.TrashMark(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The store's clock stands still, so what arrives here arrives within the same second.
func TestEmptyTrashRefusesWhatArrivedSinceTheListing(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	trash := func(id int64) {
		t.Helper()
		if err := s.MoveToTrash(ctx, alex, id); err != nil {
			t.Fatal(err)
		}
	}
	trash(1)
	shown := mark(t, s, boss)
	// As many as before, but not the same ones.
	if err := s.Restore(ctx, boss, 1); err != nil {
		t.Fatal(err)
	}
	trash(2)
	var changed *TrashChangedError
	if _, err := s.EmptyTrash(ctx, boss, shown, true); !errors.As(err, &changed) || changed.Now != 2 {
		t.Fatalf("after a swap: %v", err)
	}
	if one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id IN (2, 8)") != 2 {
		t.Fatal("a refused emptying deleted something")
	}
	// One boss may not see, moved after the listing, is not in the way.
	shown = mark(t, s, boss)
	if err := s.MoveToTrash(ctx, authz.Principal{UserID: 2, Collections: []int64{2}, Perms: authz.View | authz.Trash}, 6); err != nil {
		t.Fatal(err)
	}
	if n, err := s.EmptyTrash(ctx, boss, shown, true); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

// One leaves and an older one comes into sight: as many, and none trashed later than what was listed.
func TestEmptyTrashRefusesWhatCameIntoSightSinceTheListing(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if err := s.MoveToTrash(ctx, alex, 1); err != nil {
		t.Fatal(err)
	}
	shown := mark(t, s, boss)
	if err := s.Restore(ctx, boss, 1); err != nil {
		t.Fatal(err)
	}
	wider := boss
	wider.Collections = []int64{1, 2}
	var changed *TrashChangedError
	if _, err := s.EmptyTrash(ctx, wider, shown, true); !errors.As(err, &changed) {
		t.Fatalf("err=%v", err)
	}
	if one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id IN (7, 8)") != 2 {
		t.Fatal("a refused emptying deleted something")
	}
}

func TestClaudeCannotEmptyTrashOrDeleteForever(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	c := boss
	c.ViaClaude = true
	if err := s.DeleteForever(ctx, c, 8, true); !errors.Is(err, ErrForbidden) {
		t.Errorf("delete forever: %v", err)
	}
	if _, err := s.EmptyTrash(ctx, c, "", true); !errors.Is(err, ErrForbidden) {
		t.Errorf("empty trash: %v", err)
	}
	if one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 8") != 1 {
		t.Error("document deleted")
	}
}

func TestUndoingATrashEntryNeedsTheRestorePermission(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	r, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{2}, Op: "trash"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UndoBatch(ctx, alex, r.Batch); !errors.Is(err, ErrForbidden) {
		t.Errorf("undo without restore permission: %v", err)
	}
	if got := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE id = 2 AND trashed_at IS NOT NULL"); got != 1 {
		t.Errorf("document restored without the restore permission")
	}
}

func TestANameGivenByWritingItIsUsedAtOnceAndUndoBringsTheOldOneBack(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	// Sender 40 is on document 3 only, so changing it there leaves it on no document.
	exec(t, s, "INSERT INTO senders (id, name) VALUES (40, 'Once Used Co')")
	exec(t, s, "UPDATE documents SET sender_id = 40 WHERE id = 3")
	doc, err := s.Edit(ctx, alex, 3, api.PatchRequest{Sender: &api.SetRef{Name: "New Co"}})
	if err != nil || doc.Sender == nil || doc.Sender.Name != "New Co" {
		t.Fatalf("by name: %+v %v", doc.Sender, err)
	}
	if _, err := s.Edit(ctx, alex, 4, api.PatchRequest{Sender: &api.SetRef{ID: doc.Sender.ID}}); err != nil {
		t.Fatalf("by id, once on a document: %v", err)
	}
	if doc, err = s.Undo(ctx, alex, doc.History[0].ID); err != nil || doc.Sender == nil || doc.Sender.ID != 40 {
		t.Fatalf("undo: %+v %v", doc.Sender, err)
	}
}

func TestANameTypedWithLineBreaksOrInvisibleCharactersIsSavedAsOneVisibleLine(t *testing.T) {
	s := newStore(t)
	edit := func(name string) int64 {
		t.Helper()
		if _, err := s.Edit(context.Background(), alex, 1, api.PatchRequest{Sender: &api.SetRef{Name: name}}); err != nil {
			t.Fatal(err)
		}
		return one[int64](t, s, "SELECT sender_id FROM documents WHERE id = 1")
	}
	if id := edit("Acme\n\u200bEnergy\u202e"); id != 10 {
		t.Errorf("existing sender not found: %d", id)
	}
	edit("New\r\n\tCo\u200b")
	if got := one[string](t, s, "SELECT name FROM senders WHERE id = (SELECT sender_id FROM documents WHERE id = 1)"); got != "New Co" {
		t.Errorf("name %q", got)
	}
	// A name already stored with such a character is still the one found.
	if _, err := s.db.W.Exec("INSERT INTO senders (id, name) VALUES (500, 'Odd\u200cName')"); err != nil {
		t.Fatal(err)
	}
	if id := edit("Odd\u200cName"); id != 500 {
		t.Errorf("stored sender not found: %d", id)
	}
}
