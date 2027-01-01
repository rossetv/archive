package pipeline

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/api"
	"github.com/rossetv/archive/internal/pdf"
	"github.com/rossetv/archive/internal/pdf/pdftest"
	"github.com/rossetv/archive/internal/store"
)

// unlockWith puts try in place of the remembered passwords and counts its calls.
func (e *env) unlockWith(try func(ctx context.Context, id int64, call int) (bool, error)) *atomic.Int64 {
	calls := new(atomic.Int64)
	e.p.Unlock = func(ctx context.Context, id int64) (bool, error) {
		return try(ctx, id, int(calls.Add(1)))
	}
	return calls
}

// replaceFile gives the document the file data, as an unlock does.
func (e *env) replaceFile(ctx context.Context, id int64, data []byte) error {
	sha, size, err := e.p.Files.Put(ctx, bytes.NewReader(data), 1<<20)
	if err != nil {
		return err
	}
	return e.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE documents SET sha256 = ?, size = ? WHERE id = ?`, sha, size, id)
		return err
	})
}

// ends waits for the document's reading to end as status and reason, making
// every retry due at once.
func (e *env) ends(t *testing.T, id int64, want string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		res, err := e.db.W.Exec(`UPDATE jobs SET run_after = 0 WHERE state = 'queued' AND run_after > 0`)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			e.p.Queue.Wake()
		}
		if got = e.str(t, `SELECT status || '|' || reason FROM documents WHERE id = ?`, id); got == want {
			return
		}
	}
	t.Fatalf("document is %q, want %q", got, want)
}

const stillLocked = "needs_look|" + store.ReasonLocked

func lockedBill() []byte { return pdftest.Locked("heron", billText) }

func TestUnlockOnArrivalReadsAndFilesTheNewFile(t *testing.T) {
	e := newEnv(t, 0)
	if _, err := e.db.W.Exec(`CREATE TABLE waited (id INTEGER);
		CREATE TRIGGER waited AFTER UPDATE OF status ON documents WHEN NEW.status = 'needs_look'
		BEGIN INSERT INTO waited VALUES (NEW.id); END`); err != nil {
		t.Fatal(err)
	}
	calls := e.unlockWith(func(ctx context.Context, id int64, _ int) (bool, error) {
		return true, e.replaceFile(ctx, id, pdfOf(billText))
	})
	id := e.upload(t, "bill.pdf", lockedBill())
	e.ends(t, id, "ready|")

	if got := e.str(t, `SELECT text FROM pages WHERE document_id = ? AND page = 1`, id); got != billText {
		t.Errorf("text %q", got)
	}
	if got := e.str(t, `SELECT COUNT(*) FROM waited`); got != "0" || calls.Load() != 1 {
		t.Errorf("seen waiting %s times, %d calls", got, calls.Load())
	}
	f, err := e.p.Files.OpenDerived(e.str(t, `SELECT sha256 FROM documents WHERE id = ?`, id), pdf.ThumbVariant)
	if err != nil {
		t.Fatalf("no thumbnail of the new file: %v", err)
	}
	_ = f.Close()
}

func TestUnlockThatOpensNothingLeavesALockedPaper(t *testing.T) {
	for name, opened := range map[string]bool{"no password fits": false, "said opened, file unchanged": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 0)
			calls := e.unlockWith(func(context.Context, int64, int) (bool, error) { return opened, nil })
			id := e.upload(t, "bill.pdf", lockedBill())
			e.ends(t, id, stillLocked)
			e.jobsIdle(t)
			if got := calls.Load(); got != 1 {
				t.Errorf("%d calls", got)
			}
		})
	}
}

func TestUnlockThatFailsIsTriedAgain(t *testing.T) {
	e := newEnv(t, 0)
	e.unlockWith(func(ctx context.Context, id int64, call int) (bool, error) {
		if call == 1 {
			return false, errors.New("disk full")
		}
		return true, e.replaceFile(ctx, id, pdfOf(billText))
	})
	id := e.upload(t, "bill.pdf", lockedBill())
	e.ends(t, id, "ready|")
}

// A lasting error must end as a locked paper, whichever limit ends the job.
func TestUnlockThatKeepsFailingLeavesALockedPaper(t *testing.T) {
	for name, c := range map[string]struct {
		attempts int
		err      error
		calls    int64
	}{
		"an error":  {0, errors.New("disk full"), fileAttempts},
		"a timeout": {2, context.DeadlineExceeded, 2},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, c.attempts)
			calls := e.unlockWith(func(context.Context, int64, int) (bool, error) { return false, c.err })
			id := e.upload(t, "bill.pdf", lockedBill())
			e.ends(t, id, stillLocked)
			e.jobsIdle(t)
			if got := calls.Load(); got != c.calls {
				t.Errorf("%d calls, want %d", got, c.calls)
			}
		})
	}
}

func TestUnlockThatReplacedTheFileAndThenFailedStillReadsIt(t *testing.T) {
	e := newEnv(t, 1)
	e.unlockWith(func(ctx context.Context, id int64, _ int) (bool, error) {
		if err := e.replaceFile(ctx, id, pdfOf(billText)); err != nil {
			return false, err
		}
		return false, errors.New("the commit was not confirmed")
	})
	id := e.upload(t, "bill.pdf", lockedBill())
	e.ends(t, id, "ready|")
}

func TestReadAfreshAfterAnUnlockKeepsWhatAPersonSet(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	id := e.upload(t, "bill.pdf", lockedBill())
	e.ends(t, id, stillLocked)
	e.jobsIdle(t)
	title := "My own title"
	if _, err := store.New(e.db).Edit(ctx, e.alex, id, api.PatchRequest{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if err := e.replaceFile(ctx, id, pdfOf(billText)); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Write(ctx, func(tx *sql.Tx) error { return e.p.ReadAfresh(ctx, tx, id) }); err != nil {
		t.Fatal(err)
	}
	e.p.Queue.Wake()
	e.ends(t, id, "ready|")

	if got := e.str(t, `SELECT title || '|' || s.name FROM documents d JOIN senders s ON s.id = d.sender_id WHERE d.id = ?`, id); got != title+"|Acme Energy" {
		t.Errorf("filed as %q", got)
	}
}

// The "reread" entry is what keeps the owner's remembered passwords off a paper
// that somebody else may have asked to be filed.
func TestALockedPaperFiledAgainStillWaitsForItsPassword(t *testing.T) {
	for name, accepted := range map[string]bool{"waiting": false, "filed as it is": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.upload(t, "bill.pdf", lockedBill())
			e.ends(t, id, stillLocked)
			e.jobsIdle(t)
			if accepted {
				if _, err := store.New(e.db).Confirm(context.Background(), e.alex, id); err != nil {
					t.Fatal(err)
				}
			}
			e.rerun(t, id, "classify")
			e.jobsIdle(t)
			e.ends(t, id, stillLocked)
			if got := e.str(t, `SELECT field FROM history WHERE document_id = ? ORDER BY id DESC LIMIT 1`, id); got != "reread" {
				t.Errorf("history says %q", got)
			}
		})
	}
}

func TestAPaperWithPagesFiledAgainIsNotReadAgain(t *testing.T) {
	e := newEnv(t, 0)
	id := e.upload(t, "bill.pdf", pdfOf(billText))
	e.ends(t, id, "ready|")
	e.jobsIdle(t)
	last := e.str(t, `SELECT MAX(id) FROM jobs`)
	e.rerun(t, id, "classify")
	e.jobsIdle(t)
	if got := e.str(t, `SELECT kind FROM jobs WHERE id > ? ORDER BY id LIMIT 1`, last); got != KindClassify {
		t.Errorf("started at %q", got)
	}
}
