package store

import (
	"context"
	"errors"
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

func agreedMarks(t *testing.T, s *Store, id int64) (at, by int64) {
	t.Helper()
	return one[int64](t, s, "SELECT COALESCE(agreed_at, 0) FROM documents WHERE id = ?", id),
		one[int64](t, s, "SELECT COALESCE(agreed_by, 0) FROM documents WHERE id = ?", id)
}

// everyone sees both collections and may do whatever a person can in the Trash.
var everyone = authz.Principal{UserID: 2, Collections: []int64{1, 2}, Perms: authz.View | authz.Trash | authz.Restore | authz.EmptyTrash}

func TestSchemaRefusesAnAgreementOnWhatIsNotClaudesInTheTrash(t *testing.T) {
	s := newStore(t)
	for name, id := range map[string]int{"live": 1, "thrown away by a person": 8} {
		if _, err := s.db.W.Exec("UPDATE documents SET agreed_at = 5 WHERE id = ?", id); err == nil {
			t.Errorf("%s: agreement stored", name)
		}
	}
}

func TestAgreeAndAskAgainTouchOnlyWhatThereIsToAnswer(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	claudeTrashed(t, s, alex, 1, 2)
	claudeTrashed(t, s, everyone, 6) // Sam's private collection: out of Alex's sight
	first := s.Now()

	// 8 is a person's, 3 is live, 999 is not there, 6 is out of scope.
	got, err := s.Agree(ctx, alex, []int64{2, 1, 1, 3, 8, 6, 999})
	if err != nil || !slices.Equal(got.IDs, []int64{1, 2}) || got.GoesAt != stamp(first.Add(limits.TrashRetention).Unix()) {
		t.Fatalf("agree: %+v %v", got, err)
	}
	if at, by := agreedMarks(t, s, 6); at != 0 || by != 0 {
		t.Error("a document out of scope was agreed to")
	}

	s.Now = func() time.Time { return first.Add(5 * 24 * time.Hour) }
	again, err := s.Agree(ctx, everyone, []int64{1})
	if err != nil || len(again.IDs) != 0 || again.GoesAt != "" {
		t.Fatalf("second agreement: %+v %v", again, err)
	}
	if at, by := agreedMarks(t, s, 1); at != first.Unix() || by != alex.UserID {
		t.Errorf("second agreement moved it to %d by %d", at, by)
	}

	hidden := authz.Principal{UserID: 1, Collections: []int64{1}, Perms: authz.View | authz.Trash}
	if _, err := s.Agree(ctx, everyone, []int64{6}); err != nil {
		t.Fatal(err)
	}
	back, err := s.AskAgain(ctx, hidden, []int64{1, 6, 8})
	if err != nil || !slices.Equal(back, []int64{1}) {
		t.Fatalf("ask again: %v %v", back, err)
	}
	if at, by := agreedMarks(t, s, 1); at != 0 || by != 0 {
		t.Errorf("asked again left %d %d", at, by)
	}
	if at, _ := agreedMarks(t, s, 6); at == 0 {
		t.Error("asked again out of scope")
	}
}

func TestAgreeAndAskAgainAreRefused(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	claudeTrashed(t, s, alex, 1, 2)
	if _, err := s.Agree(ctx, alex, []int64{2}); err != nil {
		t.Fatal(err)
	}
	claude := everyone
	claude.ViaClaude = true
	noTrash := everyone
	noTrash.Perms = authz.View | authz.Restore | authz.EmptyTrash
	noView := everyone
	noView.Perms = authz.Trash
	many := make([]int64, maxTrash+1)
	for name, c := range map[string]struct {
		p    authz.Principal
		ids  []int64
		want error
	}{
		"through Claude": {claude, []int64{1, 2}, ErrForbidden},
		"without trash":  {noTrash, []int64{1, 2}, ErrForbidden},
		"without view":   {noView, []int64{1, 2}, ErrNotFound},
		"nothing asked":  {everyone, nil, ErrInvalid},
		"too many":       {everyone, many, ErrInvalid},
	} {
		if _, err := s.Agree(ctx, c.p, c.ids); !errors.Is(err, c.want) {
			t.Errorf("agree %s: %v", name, err)
		}
		if _, err := s.AskAgain(ctx, c.p, c.ids); !errors.Is(err, c.want) {
			t.Errorf("ask again %s: %v", name, err)
		}
	}
	one1, _ := agreedMarks(t, s, 1)
	two, _ := agreedMarks(t, s, 2)
	if one1 != 0 || two == 0 {
		t.Errorf("a refused answer changed something: %d %d", one1, two)
	}
	editor := everyone
	editor.Perms |= authz.Edit
	for _, op := range []string{"agree", "ask_again", "ask-again"} {
		if _, err := s.Bulk(ctx, editor, api.BulkRequest{IDs: []int64{1}, Op: op}, 0); !errors.Is(err, ErrInvalid) {
			t.Errorf("bulk knows %s: %v", op, err)
		}
	}
}

func TestLeavingTheTrashForgetsTheAgreement(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	agree := func() {
		claudeTrashed(t, s, alex, 1)
		if _, err := s.Agree(ctx, alex, []int64{1}); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(step string) {
		t.Helper()
		if at, by := agreedMarks(t, s, 1); at != 0 || by != 0 {
			t.Errorf("%s: left %d %d", step, at, by)
		}
	}
	agree()
	if err := s.Restore(ctx, everyone, 1); err != nil {
		t.Fatal(err)
	}
	gone("restored")
	claudeTrashed(t, s, alex, 1)
	gone("thrown away again by Claude")

	if _, err := s.Agree(ctx, alex, []int64{1}); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(ctx, everyone, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveToTrash(ctx, alex, 1); err != nil {
		t.Fatal(err)
	}
	gone("thrown away again by a person")

	// Claude's own restore leaves nothing behind either.
	if err := s.Restore(ctx, everyone, 1); err != nil {
		t.Fatal(err)
	}
	agree()
	claude := everyone
	claude.ViaClaude = true
	if err := s.Restore(ctx, claude, 1); err != nil {
		t.Fatal(err)
	}
	gone("restored by Claude")
}

// A move that overwrote an earlier one must not inherit its agreement, whatever
// left the marks there.
func TestMovingToTheTrashClearsAnAgreement(t *testing.T) {
	s := newStore(t)
	run(t, s, "UPDATE documents SET agreed_by = 1 WHERE id = 1")
	claudeTrashed(t, s, alex, 1)
	if _, by := agreedMarks(t, s, 1); by != 0 {
		t.Error("the move kept who agreed")
	}
}

func TestTrashListAndDocumentTellWhenItGoes(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := s.Now()
	// Alex's own paper in a collection hidden from him.
	run(t, s, "UPDATE documents SET owner_id = 1 WHERE id = 6")
	claudeTrashed(t, s, everyone, 1, 2, 6)
	if _, err := s.Agree(ctx, alex, []int64{1}); err != nil {
		t.Fatal(err)
	}
	list, err := s.Trash(ctx, alex)
	if err != nil || list.Total != 4 || list.Waiting != 2 {
		t.Fatalf("total %d waiting %d %v", list.Total, list.Waiting, err)
	}
	rows := map[int64]api.TrashRow{}
	for _, r := range list.Documents {
		rows[r.ID] = r
	}
	goes := stamp(now.Add(limits.TrashRetention).Unix())
	if r := rows[1]; r.GoesAt != goes || r.DaysLeft == nil || *r.DaysLeft != 30 || r.AgreedBy != "Alex" || r.AgreedAt == "" || !r.ByClaude || r.MovedBy != "Sam" || r.MovedByID != 2 || r.Collection != (api.TrashFolder{ID: 1, Name: "Household"}) {
		t.Errorf("agreed: %+v", r)
	}
	if r := rows[2]; r.GoesAt != "" || r.DaysLeft != nil || r.AgreedAt != "" || r.AgreedBy != "" {
		t.Errorf("waiting: %+v", r)
	}
	if r := rows[8]; r.GoesAt != stamp(time.Unix(1000, 0).Add(limits.TrashRetention).Unix()) || r.ByClaude {
		t.Errorf("a person's: %+v", r)
	}
	if r := rows[6]; r.Collection != (api.TrashFolder{Name: otherCollection}) {
		t.Errorf("hidden collection: %+v", r.Collection)
	}

	hidden, err := s.Get(ctx, alex, 6)
	if err != nil || hidden.Collection != (api.Ref{Name: otherCollection}) || hidden.Trash == nil || hidden.Trash.GoesAt != "" {
		t.Errorf("hidden document: %+v %v", hidden, err)
	}
	for id, want := range map[int64][]string{1: {"ask_again"}, 2: {"agree"}, 8: {}} {
		d, err := s.Get(ctx, alex, id)
		if err != nil || d.Trash == nil || !slices.Equal(d.Actions, want) || d.Trash.GoesAt != rows[id].GoesAt || d.Trash.MovedByID != rows[id].MovedByID {
			t.Errorf("document %d: %v %+v %v", id, d.Actions, d.Trash, err)
		}
	}
	if d, err := s.Get(ctx, everyone, 3); err != nil || d.Trash != nil {
		t.Errorf("live document: %+v %v", d.Trash, err)
	}

	// Someone who only restores is offered neither answer.
	if d, err := s.Get(ctx, sam, 6); err != nil || !slices.Equal(d.Actions, []string{"restore", "delete_forever"}) {
		t.Errorf("without trash: %v %v", d.Actions, err)
	}
}

func TestRemovingWhoAgreedKeepsTheDocumentAndTheAgreement(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	run(t, s, "INSERT INTO users (id, email, name, created_at) VALUES (3, 'robin@example.com', 'Robin', 1)")
	robin := authz.Principal{UserID: 3, Collections: []int64{1}, Perms: authz.View | authz.Trash}
	claudeTrashed(t, s, robin, 1)
	if _, err := s.Agree(ctx, robin, []int64{1}); err != nil {
		t.Fatal(err)
	}
	run(t, s, "DELETE FROM users WHERE id = 3")
	d, err := s.Get(ctx, alex, 1)
	if err != nil || d.Trash == nil {
		t.Fatalf("no longer in the Trash: %+v %v", d.Trash, err)
	}
	if at, by := agreedMarks(t, s, 1); at != s.Now().Unix() || by != 0 {
		t.Errorf("agreement left as %d by %d", at, by)
	}
	if d.Trash.AgreedAt == "" || d.Trash.AgreedBy != "" || d.Trash.MovedByID != 0 {
		t.Errorf("removed user: %+v", d.Trash)
	}
}

func TestThrownAwayAgainAfterAnAgreementCountsFromThatMove(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	claudeTrashed(t, s, alex, 1)
	if _, err := s.Agree(ctx, alex, []int64{1}); err != nil {
		t.Fatal(err)
	}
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

func TestTrashCountsPastTheListedRows(t *testing.T) {
	s := newStore(t)
	run(t, s, `WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 100 + ? - 1)
		INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at, trashed_via_claude)
		SELECT i, 1, 1, printf('%064d', i), 'upload', 0, 0, 500, 1 FROM n`, maxTrash+5)
	run(t, s, `INSERT INTO documents (id, collection_id, owner_id, sha256, source, created_at, updated_at, trashed_at, trashed_via_claude)
		VALUES (50, 2, 2, printf('%064d', 50), 'upload', 0, 0, 500, 1)`)
	got, err := s.Trash(context.Background(), alex)
	if err != nil || len(got.Documents) != maxTrash || got.Total != maxTrash+6 || got.Waiting != maxTrash+5 {
		t.Fatalf("%d rows, total %d, waiting %d, %v", len(got.Documents), got.Total, got.Waiting, err)
	}
}
