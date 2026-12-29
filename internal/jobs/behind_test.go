package jobs

import (
	"context"
	"testing"
)

func TestAJobSetBehindWaitsForEveryOtherDueJob(t *testing.T) {
	q := setup(t, 3)
	ctx := context.Background()
	add := func(doc int64, payload any) int64 {
		t.Helper()
		id, err := q.Enqueue(ctx, nil, doc, "embed", payload)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	next := func() int64 {
		t.Helper()
		j, _, err := q.claim(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	// The newest document's job is the one behind, so that only that keeps it last.
	behind, asked := add(3, Behind), add(2, Behind)
	retried := add(1, nil)
	// A retry is due from a time later than any job never tried.
	if _, err := q.db.W.Exec(`UPDATE jobs SET run_after = 1000 WHERE id = ?`, retried); err != nil {
		t.Fatal(err)
	}
	add(2, nil) // asked for again, so no longer behind

	// A restart keeps each where it was.
	if got := next(); got != asked {
		t.Fatalf("first claim is job %d, want %d", got, asked)
	}
	if err := q.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{asked, retried, behind} {
		if got := next(); got != want {
			t.Fatalf("claimed job %d, want %d", got, want)
		}
	}
}
