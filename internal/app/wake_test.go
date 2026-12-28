package app

import (
	"context"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/authz"
	"github.com/rossetv/archive/internal/jobs"
)

func TestRestoringADocumentWakesTheWorkers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.upload(t, "a.pdf", textPDF("hello there"))
	f.settled(t, f.alex, id)
	await := func(q string) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			var n int
			if err := f.app.DB.R.QueryRow(q, id).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("still %d: %s", n, q)
			}
		}
	}
	await(`SELECT COUNT(*) FROM jobs WHERE document_id = ? AND state <> 'done'`)
	p := f.alex
	p.Perms |= authz.Trash | authz.Restore
	if _, err := f.app.Store.Bulk(ctx, p, api.BulkRequest{Op: "trash", IDs: []int64{id}}, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.W.Exec(`DELETE FROM jobs WHERE document_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.W.Exec(`INSERT INTO jobs (document_id, kind, run_after, created_at, updated_at) VALUES (?, 'embed', ?, 1, 1)`, id, int64(jobs.Parked)); err != nil {
		t.Fatal(err)
	}
	// Let the workers finish the last job's own wake-up and go to sleep, which nothing shows.
	time.Sleep(300 * time.Millisecond)
	if err := f.app.Store.Restore(ctx, p, id); err != nil {
		t.Fatal(err)
	}
	await(`SELECT COUNT(*) FROM jobs WHERE document_id = ? AND state <> 'done'`)
}
