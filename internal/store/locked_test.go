package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rossetv/archive/internal/authz"
)

// lockedPapers has locked papers 3, 1, 9 (oldest last but one) in the Household
// folder, one in Sam's, one in the Trash, a locked picture and one filed as it is.
func lockedPapers(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	exec(t, s, `UPDATE documents SET status = 'needs_look', step = 'retry', reason = 'Password protected' WHERE id IN (1, 2, 3, 6, 8, 9)`)
	exec(t, s, `UPDATE documents SET mime = 'image/png' WHERE id = 2`)
	exec(t, s, `UPDATE documents SET created_at = 50 WHERE id = 3`)
	exec(t, s, `UPDATE documents SET status = 'ready', reason = 'Password protected' WHERE id = 4`)
	return s
}

var (
	lockedEditor = authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Edit}
	lockedViewer = authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View}
)

func TestLockedPapersAreTheLivePDFsThePersonMayEditOldestFirst(t *testing.T) {
	ctx := context.Background()
	s := lockedPapers(t)
	got, err := s.LockedPapers(ctx, lockedEditor)
	if err != nil || !slices.Equal(got, []int64{3, 1, 9}) {
		t.Fatalf("locked papers = %v, %v", got, err)
	}
	if got, err := s.LockedPapers(ctx, lockedViewer); !errors.Is(err, ErrForbidden) || len(got) != 0 {
		t.Errorf("a viewer was given %v, %v", got, err)
	}
}

func TestReviewCountsTheOtherLockedPapersOnlyForAnEditor(t *testing.T) {
	ctx := context.Background()
	s := lockedPapers(t)
	r, err := s.Review(ctx, lockedEditor, 9)
	if err != nil || r.Cause != "locked" || r.LockedOthers == nil || *r.LockedOthers != 2 {
		t.Fatalf("review = %+v, %v", r, err)
	}
	if r, err := s.Review(ctx, lockedViewer, 9); err != nil || r.LockedOthers != nil {
		t.Errorf("a viewer: %+v, %v", r, err)
	}
	// A document that waits for something else.
	exec(t, s, `UPDATE documents SET reason = 'unsure' WHERE id = 9`)
	if r, err := s.Review(ctx, lockedEditor, 9); err != nil || r.LockedOthers != nil {
		t.Errorf("not locked: %+v, %v", r, err)
	}
}

func TestLockedPapersAreFoundWithoutReadingEveryPaper(t *testing.T) {
	s := newStore(t)
	vis, args := authz.Visible(lockedEditor, "d", authz.Live)
	rows, err := s.db.R.Query("EXPLAIN QUERY PLAN "+lockedSQL+" AND "+vis+" ORDER BY d.created_at, d.id", args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var a, b, c int
		var line string
		if err := rows.Scan(&a, &b, &c, &line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	if got := strings.Join(plan, " | "); !strings.Contains(got, "USING INDEX documents_status") {
		t.Errorf("plan: %s", got)
	}
}
