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

func TestOnlyAFileAcceptedAsLockedAndNotReadOrUnlockedSinceIsStillLocked(t *testing.T) {
	s := newStore(t)
	exec(t, s, `UPDATE documents SET pages = 0, status = 'ready', step = '' WHERE id IN (1, 2, 3, 4, 9)`)
	exec(t, s, `INSERT INTO history (document_id, at, user_id, field, old) VALUES
		(1, 50, 1, 'confirmed', '{"step":"","reason":"Password protected"}'),
		(2, 50, 1, 'confirmed', '{"step":"","reason":"Could not be read as a PDF"}'),
		(3, 50, 1, 'confirmed', '{"step":"","reason":"Password protected"}'),
		(4, 50, 1, 'confirmed', '{"step":"","reason":"Password protected"}'),
		(9, 50, 1, 'confirmed', NULL)`)
	exec(t, s, `INSERT INTO history (document_id, at, user_id, field, old) VALUES
		(3, 60, 1, 'reread', NULL), (3, 70, 1, 'confirmed', '{"step":"","reason":"Could not be read as a PDF"}')`)
	exec(t, s, `INSERT INTO unlocked_papers (document_id, locked_sha, at) VALUES (4, '`+strings.Repeat("b", 64)+`', 60)`)
	for id, want := range map[int64]string{1: "locked", 2: "", 3: "", 4: "", 9: ""} {
		if d := get(t, s, lockedEditor, id); d.Status != "ready" || d.Cause != want {
			t.Errorf("paper %d is %s (%s), want ready (%s)", id, d.Status, d.Cause, want)
		}
	}
	pictured, err := s.queryIDs(context.Background(), "SELECT d.id FROM documents d WHERE d.id IN (1, 2) AND "+hasPicture, nil)
	if err != nil || !slices.Equal(pictured, []int64{2}) {
		t.Errorf("papers with a first page to show on a pile = %v, %v", pictured, err)
	}
}
