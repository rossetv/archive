package jobs

import (
	"context"
	"os"
	"testing"

	sqlite3 "modernc.org/sqlite/lib"
)

// Not parallel: the fault is raised at whichever statement comes to it.
func TestAJobTakenAsTheDiskFailsIsStillWorkedOn(t *testing.T) {
	defer sqlite3.SehInject(0)
	ctx := context.Background()
	lost := 0
	for n := int32(1); ; n++ {
		q := setup(t, 1)
		id, err := q.Enqueue(ctx, nil, 1, "k", nil)
		if err != nil {
			t.Fatal(err)
		}
		sqlite3.SehInject(n)
		_, ok, err := q.claim(ctx)
		unused := sqlite3.SehPending() > 0
		sqlite3.SehInject(0)
		if unused {
			break // past the last place where a claim can fail
		}
		if ok || err == nil {
			t.Fatalf("fault %d: the claim went through", n)
		}
		// The index of the log is lost with the fault, and made again from the log,
		// where the claim may stand.
		var path string
		if err := q.db.R.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
			t.Fatal(err)
		}
		index, err := os.OpenFile(path+"-shm", os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := index.WriteAt(make([]byte, 96), 0); err != nil {
			t.Fatal(err)
		}
		_ = index.Close()
		if st, _, _, _ := state(t, q, id); st == "running" {
			lost++
		}
		ctx, cancel := context.WithCancel(ctx)
		r := &Runner{Queue: q, Handlers: map[string]Handler{"k": func(context.Context, Job) error { return nil }}}
		done := make(chan struct{})
		go func() { r.work(ctx); close(done) }()
		waitFor(t, func() bool { st, _, _, _ := state(t, q, id); return st == "done" })
		cancel()
		<-done
	}
	if lost == 0 {
		t.Error("no fault left the job taken: the test proves nothing")
	}
}

func TestOnlyAJobWithNoWorkerIsQueuedAgain(t *testing.T) {
	ctx := context.Background()
	q := setup(t, 1)
	id, err := q.Enqueue(ctx, nil, 1, "k", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := q.next(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	q.lost.Store(true)
	if j, ok, err := q.next(ctx); err != nil || ok {
		t.Fatalf("got %+v, %v, though a worker has the job", j, err)
	}
	// Its outcome could not be saved.
	q.letGo(id)
	q.lost.Store(true)
	if j, ok, err := q.next(ctx); err != nil || !ok || j.ID != id {
		t.Fatalf("got %+v, %v, %v", j, ok, err)
	}
}
