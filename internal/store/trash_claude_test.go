package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/limits"
)

// claudeTrashed puts documents in the Trash as Claude acting for p would.
func claudeTrashed(t *testing.T, s *Store, p authz.Principal, ids ...int64) {
	t.Helper()
	p.ViaClaude = true
	for _, id := range ids {
		if err := s.MoveToTrash(context.Background(), p, id); err != nil {
			t.Fatal(err)
		}
	}
}

// everyone sees both collections and may do whatever a person can in the Trash.
var everyone = authz.Principal{UserID: 2, Collections: []int64{1, 2}, Perms: authz.View | authz.Trash | authz.Restore | authz.EmptyTrash}

func TestTrashListAndDocumentTellWhenItGoes(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := s.Now()
	// Alex's own paper in a collection hidden from him.
	run(t, s, "UPDATE documents SET owner_id = 1 WHERE id = 6")
	claudeTrashed(t, s, everyone, 1, 6)
	if err := s.MoveToTrash(ctx, everyone, 2); err != nil {
		t.Fatal(err)
	}
	list, err := s.Trash(ctx, alex)
	if err != nil || list.Total != 4 {
		t.Fatalf("total %d %v", list.Total, err)
	}
	rows := map[int64]api.TrashRow{}
	for _, r := range list.Documents {
		rows[r.ID] = r
	}
	goes := stamp(now.Add(limits.TrashRetention).Unix())
	for id, claude := range map[int64]bool{1: true, 2: false} {
		if r := rows[id]; r.GoesAt != goes || r.DaysLeft != 30 || r.ByClaude != claude || r.MovedBy != "Sam" || r.MovedByID != 2 || r.Collection != (api.TrashFolder{ID: 1, Name: "Household"}) {
			t.Errorf("row %d: %+v", id, r)
		}
	}
	if r := rows[6]; r.Collection != (api.TrashFolder{Name: otherCollection}) || r.GoesAt != goes {
		t.Errorf("hidden collection: %+v", r)
	}

	hidden, err := s.Get(ctx, alex, 6)
	if err != nil || hidden.Collection != (api.Ref{Name: otherCollection}) || hidden.Trash == nil || hidden.Trash.GoesAt != goes {
		t.Errorf("hidden document: %+v %v", hidden, err)
	}
	for _, id := range []int64{1, 2} {
		d, err := s.Get(ctx, everyone, id)
		if err != nil || d.Trash == nil || !slices.Equal(d.Actions, []string{"restore", "delete_forever"}) || d.Trash.GoesAt != goes || d.Trash.ByClaude != rows[id].ByClaude || d.Trash.MovedByID != 2 {
			t.Errorf("document %d: %v %+v %v", id, d.Actions, d.Trash, err)
		}
	}
	if d, err := s.Get(ctx, everyone, 3); err != nil || d.Trash != nil {
		t.Errorf("live document: %+v %v", d.Trash, err)
	}
}

func TestRemovingWhoAskedClaudeKeepsTheDocumentInTheTrash(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	run(t, s, "INSERT INTO users (id, email, name, created_at) VALUES (3, 'robin@example.com', 'Robin', 1)")
	robin := authz.Principal{UserID: 3, Collections: []int64{1}, Perms: authz.View | authz.Trash}
	claudeTrashed(t, s, robin, 1)
	run(t, s, "DELETE FROM users WHERE id = 3")
	d, err := s.Get(ctx, alex, 1)
	if err != nil || d.Trash == nil {
		t.Fatalf("no longer in the Trash: %+v %v", d.Trash, err)
	}
	want := stamp(s.Now().Add(limits.TrashRetention).Unix())
	if !d.Trash.ByClaude || d.Trash.MovedBy != "" || d.Trash.MovedByID != 0 || d.Trash.GoesAt != want {
		t.Errorf("removed user: %+v", d.Trash)
	}
}

func TestThrownAwayAgainCountsFromTheLatestMove(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	claudeTrashed(t, s, alex, 1)
	later := s.Now().Add(100 * 24 * time.Hour)
	s.Now = func() time.Time { return later }
	if err := s.Restore(ctx, everyone, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveToTrash(ctx, alex, 1); err != nil {
		t.Fatal(err)
	}
	d, err := s.Get(ctx, alex, 1)
	if want := stamp(later.Add(limits.TrashRetention).Unix()); err != nil || d.Trash == nil || d.Trash.ByClaude || d.Trash.GoesAt != want {
		t.Errorf("want to go %s: %+v %v", want, d.Trash, err)
	}
}

// What waited for a person before nobody was asked has its days from the upgrade.
func TestDaysThatCountFromLaterThanTheMoveEndWithTheTrash(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	claudeTrashed(t, s, alex, 1)
	moved := s.Now()
	from := moved.Add(50 * 24 * time.Hour)
	run(t, s, "UPDATE documents SET trash_from = ? WHERE id = 1", from.Unix())
	s.Now = func() time.Time { return from }
	want := stamp(from.Add(limits.TrashRetention).Unix())
	d, err := s.Get(ctx, alex, 1)
	if err != nil || d.Trash == nil || d.Trash.GoesAt != want || d.Trash.MovedAt != stamp(moved.Unix()) {
		t.Fatalf("want to go %s: %+v %v", want, d.Trash, err)
	}
	if err := s.Restore(ctx, everyone, 1); err != nil {
		t.Fatal(err)
	}
	if n := one[int64](t, s, "SELECT COUNT(trash_from) FROM documents WHERE id = 1"); n != 0 {
		t.Error("put back, it kept where its days counted from")
	}
}

func TestTrashCountsPastTheListedRows(t *testing.T) {
	s := newStore(t)
	run(t, s, `WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 100 + ? - 1)
		INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at, trashed_via_claude)
		SELECT i, 1, 1, printf('%064d', i), 'upload', 0, 0, 500, 1 FROM n`, maxTrash+5)
	run(t, s, `INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at, trashed_via_claude)
		VALUES (50, 2, 2, printf('%064d', 50), 'upload', 0, 0, 500, 1)`)
	got, err := s.Trash(context.Background(), alex)
	if err != nil || len(got.Documents) != maxTrash || got.Total != maxTrash+6 {
		t.Fatalf("%d rows, total %d, %v", len(got.Documents), got.Total, err)
	}
}
