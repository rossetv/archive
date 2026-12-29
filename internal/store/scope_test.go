package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/query"
)

func status(t *testing.T, s *Store, id int64) (st, step, reason string) {
	t.Helper()
	if err := s.db.R.QueryRow("SELECT status, step, reason FROM documents WHERE id = ?", id).Scan(&st, &step, &reason); err != nil {
		t.Fatal(err)
	}
	return
}

func TestAPersonsEditSettlesADocumentWaitingOnADate(t *testing.T) {
	ctx := context.Background()
	for name, patch := range map[string]api.PatchRequest{
		"the date": {Date: str("2026-03-04")},
	} {
		s := newStore(t)
		s.Now = time.Now // the fixture's 1970 clock would refuse these dates
		if _, err := s.Edit(ctx, alex, 9, patch); err != nil {
			t.Fatal(err)
		}
		if st, step, reason := status(t, s, 9); st != "ready" || step != "" || reason != "" {
			t.Errorf("%s: status %q step %q reason %q", name, st, step, reason)
		}
	}
}

func TestATitleOnlyEditLeavesADocumentWaitingOnADateOrSender(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	s.Now = time.Now // the fixture's 1970 clock would refuse these dates
	if _, err := s.Edit(ctx, alex, 9, api.PatchRequest{Title: str("Renamed")}); err != nil {
		t.Fatal(err)
	}
	if st, step, _ := status(t, s, 9); st != "needs_look" || step != "date" {
		t.Errorf("date wait: %q %q", st, step)
	}
	if _, err := s.db.W.Exec("UPDATE documents SET step = 'sender' WHERE id = 9"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Edit(ctx, alex, 9, api.PatchRequest{Date: str("2026-03-04")}); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := status(t, s, 9); st != "needs_look" {
		t.Errorf("a date does not settle a missing sender: %q", st)
	}
	if _, err := s.Edit(ctx, alex, 9, api.PatchRequest{Sender: &api.SetRef{ID: 10}}); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := status(t, s, 9); st != "ready" {
		t.Errorf("a sender settles it: %q", st)
	}
}

func TestTheSameSenderWithATitleLeavesADocumentWaitingOnASender(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.db.W.Exec("UPDATE documents SET step = 'sender', sender_id = 10 WHERE id = 9"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Edit(ctx, alex, 9, api.PatchRequest{Title: str("Renamed"), Sender: &api.SetRef{ID: 10}}); err != nil {
		t.Fatal(err)
	}
	if st, step, _ := status(t, s, 9); st != "needs_look" || step != "sender" {
		t.Errorf("status %q step %q", st, step)
	}
}

func TestUndoingTheEditThatSettledADocumentPutsItBackToNeedsALook(t *testing.T) {
	ctx := context.Background()
	for fix, patch := range map[string]api.PatchRequest{
		"date":   {Date: str("2026-03-04")},
		"sender": {Sender: &api.SetRef{ID: 10}},
	} {
		s := newStore(t)
		s.Now = time.Now // the fixture's 1970 clock would refuse these dates
		if _, err := s.db.W.Exec("UPDATE documents SET step = ?, doc_date = NULL WHERE id = 9", fix); err != nil {
			t.Fatal(err)
		}
		doc, err := s.Edit(ctx, alex, 9, patch)
		if err != nil || doc.Status != "ready" {
			t.Fatalf("%s: %v %q", fix, err, doc.Status)
		}
		var hid int64
		for _, h := range doc.History {
			if h.CanUndo {
				hid = h.ID
				break
			}
		}
		if doc, err = s.Undo(ctx, alex, hid); err != nil || doc.Status != "needs" || doc.Fix != fix {
			t.Errorf("%s after undo: %v %+v", fix, err, doc.DocumentRow)
		}
	}
}

func TestUndoDoesNotRestoreAReusedIDThatNowBelongsToAnotherValue(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.Edit(ctx, alex, 1, api.PatchRequest{Sender: &api.SetRef{Name: "Zed"}}); err != nil {
		t.Fatal(err)
	}
	// Id 10 (Acme Energy) is gone and now belongs to a value used only on Sam's private documents.
	for _, q := range []string{
		"UPDATE documents SET sender_id = NULL WHERE sender_id = 10", "DELETE FROM senders WHERE id = 10",
		"INSERT INTO senders (id, name) VALUES (10, 'Hidden Co')", "UPDATE documents SET sender_id = 10 WHERE id = 6",
	} {
		if _, err := s.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	hid := one[int64](t, s, "SELECT id FROM history WHERE document_id = 1 AND field = 'sender' AND id > 4")
	resp, err := s.Undo(ctx, alex, hid)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Sender == nil || resp.Sender.Name != "Acme Energy" || resp.Sender.ID == 10 {
		t.Errorf("sender %+v", resp.Sender)
	}
}

func TestArrivalCountsAreTheTrueTotalsNotTheCappedLists(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	for i := 0; i < 60; i++ {
		if _, err := s.db.W.Exec(`INSERT INTO documents (collection_id, owner_id, title, status, step, filename, mime, sha256, size, pages, source, created_at, updated_at)
			VALUES (1, 1, 'bulk', 'processing', 'text', 'f.pdf', 'application/pdf', ?, 1, 1, 'upload', 5, 5)`, fmt.Sprintf("%064d", i)); err != nil {
			t.Fatal(err)
		}
	}
	arr, err := s.Arrivals(ctx, alex)
	if err != nil || len(arr.Processing) != arrivalsMax {
		t.Fatalf("list %d %v", len(arr.Processing), err)
	}
	processing, needs, err := s.ArrivalCounts(ctx, alex)
	if err != nil || processing != 61 || needs != 1 {
		t.Errorf("counts %d %d %v", processing, needs, err)
	}
	if _, _, err := s.ArrivalCounts(ctx, authz.Principal{}); !errors.Is(err, ErrForbidden) {
		t.Errorf("no view: %v", err)
	}
}

func TestAnEditThatChangesNothingLeavesNeedsALook(t *testing.T) {
	s := newStore(t)
	if _, err := s.Edit(context.Background(), alex, 9, api.PatchRequest{Title: str("alpha")}); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := status(t, s, 9); st != "needs_look" {
		t.Errorf("status %q", st)
	}
}

func TestNoDateSettlesLogsAndUndoes(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	doc, err := s.NoDate(ctx, alex, 9)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Status != "ready" || doc.History[0].What != "Marked as having no date" || !doc.History[0].CanUndo {
		t.Fatalf("%+v %+v", doc.DocumentRow, doc.History[0])
	}
	if doc, err = s.Undo(ctx, alex, doc.History[0].ID); err != nil || doc.Status != "needs" || doc.Fix != "date" {
		t.Fatalf("after undo: %v %+v", err, doc.DocumentRow)
	}
}

func TestNoDateRefusesWhatIsNotWaitingOnADateOrOutOfScope(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.NoDate(ctx, alex, 1); !errors.Is(err, ErrInvalid) {
		t.Errorf("a ready document: %v", err)
	}
	samEdit := authz.Principal{UserID: 2, Collections: []int64{2}, Perms: authz.View | authz.Edit}
	if _, err := s.NoDate(ctx, samEdit, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("a hidden document: %v", err)
	}
	if _, err := s.NoDate(ctx, samEdit, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing document: %v", err)
	}
}

func TestValuesPassedByIDMustBeUsedInScope(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	// Sender 11 and tag 22 live only on Sam's private documents.
	for _, q := range []string{
		`INSERT INTO tags (id, name) VALUES (22, 'sam-only')`, `INSERT INTO document_tags VALUES (6, 22)`,
	} {
		if _, err := s.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for name, patch := range map[string]api.PatchRequest{
		"hidden sender": {Sender: &api.SetRef{ID: 11}},
		"hidden tag":    {AddTags: []api.SetRef{{ID: 22}}},
	} {
		_, hidden := s.Edit(ctx, alex, 1, patch)
		if !errors.Is(hidden, ErrInvalid) {
			t.Errorf("%s: %v", name, hidden)
		}
	}
	missing := func(p api.PatchRequest) error { _, err := s.Edit(ctx, alex, 1, p); return err }
	if err := missing(api.PatchRequest{Sender: &api.SetRef{ID: 999}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("missing sender: %v", err)
	}
	if _, err := s.Bulk(ctx, alex, api.BulkRequest{IDs: []int64{1, 2}, Op: "set_sender", Value: &api.SetRef{ID: 11}}, 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("bulk with a hidden sender: %v", err)
	}
	if got := one[int64](t, s, "SELECT sender_id FROM documents WHERE id = 1"); got != 10 {
		t.Errorf("sender changed to %d", got)
	}
	// Used on a visible document too (tag 21 is on Alex's document 1 and Sam's 6): allowed.
	if err := missing(api.PatchRequest{AddTags: []api.SetRef{{ID: 21}}}); err != nil {
		t.Errorf("allowed ids: %v", err)
	}
}

func TestANameThatOnlyHiddenDocumentsUseIsReusedWithoutSharingItsUsage(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	doc, err := s.Edit(ctx, alex, 1, api.PatchRequest{Sender: &api.SetRef{Name: "sam only ltd"}})
	if err != nil || doc.Sender == nil || doc.Sender.ID != 11 {
		t.Fatalf("%v %+v", err, doc.Sender)
	}
	if n := one[int](t, s, "SELECT COUNT(*) FROM documents WHERE sender_id = 11"); n != 3 {
		t.Errorf("documents using it: %d", n)
	}
}

func TestUndoOfAHiddenEntryAnswersLikeAMissingOne(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	for name, p := range map[string]authz.Principal{
		"can edit":  {UserID: 2, Collections: []int64{2}, Perms: authz.View | authz.Edit},
		"view only": {UserID: 2, Collections: []int64{2}, Perms: authz.View},
	} {
		// Entry 1 ("created") is not undoable and entry 3 is a sender edit: both sit on Alex's document.
		for _, hid := range []int64{1, 3, 999} {
			if _, err := s.Undo(ctx, p, hid); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s, entry %d: %v", name, hid, err)
			}
		}
	}
}

func TestTotalAndFacetsCoverEveryMatchWhateverTheRankingHookReturns(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	indexNote(t, s, 1, 2, 3)
	s.Search = func(context.Context, authz.Principal, string, query.Filter) ([]int64, error) {
		return []int64{3}, nil
	}
	f := query.Filter{Q: "x"}
	for _, sort := range []query.Sort{"", query.SortTitle, query.SortNewest} {
		r, err := s.List(ctx, alex, f, sort, "", 50)
		if err != nil || r.Total != 3 {
			t.Errorf("sort %q: total %d, %v", sort, r.Total, err)
		}
		if sort != "" && len(r.Documents) != 3 {
			t.Errorf("sort %q: %d rows, want all 3 matches", sort, len(r.Documents))
		}
	}
	if fc, err := s.Facets(ctx, alex, f); err != nil || fc.Total != 3 {
		t.Errorf("facets %+v %v", fc, err)
	}
	if got := listAll(t, s, alex, f, "", 50); !slices.Equal(got, []int64{3}) {
		t.Errorf("best order is the ranked hits only: %v", got)
	}
}

func TestTrashCountsEverythingAndNamesARemovedMover(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.db.W.Exec("UPDATE documents SET trashed_by = NULL WHERE id = 8"); err != nil {
		t.Fatal(err)
	}
	r, err := s.Trash(ctx, alex)
	if err != nil || r.Total != 1 || len(r.Documents) != 1 || r.Documents[0].MovedBy != "a removed user" {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestUndoingAnOrdinaryEditOnADocumentFiledReadyWithoutADateOrSenderStaysReady(t *testing.T) {
	ctx := context.Background()
	for fix, patch := range map[string]api.PatchRequest{
		"date":   {Date: str("2026-03-04")},
		"sender": {Sender: &api.SetRef{ID: 10}},
	} {
		s := newStore(t)
		s.Now = time.Now // the fixture's 1970 clock would refuse these dates
		if _, err := s.db.W.Exec("UPDATE documents SET status = 'ready', step = '', reason = '', doc_date = NULL, sender_id = NULL WHERE id = 9"); err != nil {
			t.Fatal(err)
		}
		doc, err := s.Edit(ctx, alex, 9, patch)
		if err != nil || doc.Status != "ready" {
			t.Fatalf("%s: %v %q", fix, err, doc.Status)
		}
		var hid int64
		for _, h := range doc.History {
			if h.CanUndo {
				hid = h.ID
				break
			}
		}
		if doc, err = s.Undo(ctx, alex, hid); err != nil || doc.Status != "ready" {
			t.Errorf("%s after undo: %v %q", fix, err, doc.Status)
		}
	}
}

func TestTypesAreTheTypesFacetsCounts(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	indexNote(t, s, 1, 2, 3, 6, 8)
	exec(t, s, "INSERT INTO types (id, name) VALUES (700, 'Bill'), (701, 'Letter')")
	exec(t, s, "UPDATE documents SET type_id = CASE id WHEN 6 THEN 701 ELSE 700 END WHERE id IN (1, 3, 6, 8)")
	for name, p := range map[string]authz.Principal{"alex": alex, "sam": sam} {
		for _, f := range []query.Filter{{}, {Q: "x"}, {Q: "x", Types: []int64{999}}, {Q: "nowhere"}, {Collections: []int64{1}}} {
			all, err := s.Facets(ctx, p, f)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.Types(ctx, p, f)
			if err != nil || !slices.Equal(got, all.Type) {
				t.Errorf("%s, %+v: types %v, facets %v, %v", name, f, got, all.Type, err)
			}
		}
	}
	// Else the lists above could all be empty.
	if got, err := s.Types(ctx, alex, query.Filter{Q: "x"}); err != nil || len(got) != 1 {
		t.Errorf("types %v, %v", got, err)
	}
	exec(t, s, "UPDATE attributes SET enabled = 0 WHERE key = 'type'")
	if got, err := s.Types(ctx, alex, query.Filter{}); err != nil || len(got) != 0 {
		t.Errorf("types of an attribute that is off: %v, %v", got, err)
	}
	if _, err := s.Types(ctx, authz.Principal{UserID: 1, Collections: []int64{1}}, query.Filter{}); !errors.Is(err, ErrForbidden) {
		t.Errorf("without View: %v", err)
	}
}

func TestAPaperWithNoRunningJobIsSaidToBeQueued(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	job := func(doc int64, kind, state string) {
		t.Helper()
		if _, err := s.db.W.Exec(`INSERT INTO jobs (document_id, kind, state, created_at, updated_at) VALUES (?, ?, ?, 1, 1)`, doc, kind, state); err != nil {
			t.Fatal(err)
		}
	}
	queued := func() bool {
		t.Helper()
		arr, err := s.Arrivals(ctx, alex)
		if err != nil || len(arr.Processing) != 1 {
			t.Fatalf("arrivals %v %v", arr.Processing, err)
		}
		return arr.Processing[0].Queued
	}
	if !queued() {
		t.Error("no job at all: not queued")
	}
	job(5, "extract", "done")
	job(5, "ocr", "queued")
	if !queued() {
		t.Error("next job only waits: not queued")
	}
	if _, err := s.db.W.Exec(`UPDATE jobs SET state = 'running' WHERE state = 'queued'`); err != nil {
		t.Fatal(err)
	}
	if queued() {
		t.Error("a job runs: still queued")
	}
	// Only a paper being processed waits: a filed one with no job is not queued.
	docs, err := s.Arrivals(ctx, alex)
	if err != nil || docs.NeedsLook[0].Queued {
		t.Errorf("needs look %+v %v", docs.NeedsLook, err)
	}
}
