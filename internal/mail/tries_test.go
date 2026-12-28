package mail

import (
	"context"
	"database/sql"
	"runtime"
	"strings"
	"testing"
	"time"
)

// whileFiled runs do each time a file of this name is being filed.
func (e *env) whileFiled(name string, do func()) {
	index := e.svc.Ingest.IndexMeta
	e.svc.Ingest.IndexMeta = func(ctx context.Context, tx *sql.Tx, id int64, title, sender string, tags []string, notes string) error {
		if title == name {
			do()
		}
		return index(ctx, tx, id, title, sender, tags, notes)
	}
}

// pollUntilItStops runs a check that may end halfway, as when the program ends:
// runtime.Goexit leaves it where it is.
func (e *env) pollUntilItStops(ctx context.Context) {
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = e.svc.Poll(ctx)
	}()
	<-ended
}

const triesKept = `SELECT count(*) FROM settings WHERE key LIKE 'mail.trying/%'`

func TestAMessageTheProgramStopsOnTwiceIsPutAwayAndShown(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]func(t *testing.T) (e *env, left func() bool, where string){
		"a mailbox": func(t *testing.T) (*env, func() bool, string) {
			e := newEnv(t)
			e.deliver(msg("alex@example.org", acceptAddr, "a@example.org", goodAuth, pdfAtt("a.pdf", "a")))
			e.deliver(msg("alex@example.org", acceptAddr, "b@example.org", goodAuth, pdfAtt("b.pdf", "b")))
			return e, func() bool { return e.count("Processed") == 2 }, "Processed folder"
		},
		"a bucket": func(t *testing.T) (*env, func() bool, string) {
			e, s3 := newSESEnv(t)
			s3.Put("inbox/1", passes("alex@example.org", plain("alex@example.org", "a@example.org", pdfAtt("a.pdf", "a"))))
			s3.Put("inbox/2", passes("alex@example.org", plain("alex@example.org", "b@example.org", pdfAtt("b.pdf", "b"))))
			return e, func() bool { n := s3.Names(); return len(n) == 1 && n[0] == "inbox/1" }, "still in the bucket"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, left, where := start(t)
			opened := 0
			e.whileFiled("a.pdf", func() { opened++; runtime.Goexit() })
			for range 4 {
				e.pollUntilItStops(context.Background())
			}
			if opened != 2 {
				t.Errorf("opened %d times", opened)
			}
			if e.n(`SELECT count(*) FROM documents WHERE filename = 'b.pdf'`) != 1 || e.n(`SELECT count(*) FROM documents`) != 1 {
				t.Error("the message behind it was not filed")
			}
			got := e.skipped()
			if len(got) != 1 || !strings.Contains(got[0].Outcome, "stopped twice") || !strings.Contains(got[0].Outcome, where) ||
				got[0].From != "alex@example.org" || got[0].Subject != "Water bill" {
				t.Errorf("shown = %+v", got)
			}
			if !left() || e.n(triesKept) != 0 {
				t.Errorf("where it should be: %v, %d counts kept", left(), e.n(triesKept))
			}
		})
	}
}

func TestARestartInTheMiddleOfAMessageIsNoTryAtIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.deliver(msg("alex@example.org", acceptAddr, "r@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	stop, stopped := context.CancelFunc(func() {}), 0
	e.whileFiled("a.pdf", func() {
		if stopped < maxTries+1 {
			stopped++
			stop()
			runtime.Goexit() // and the program ends before the message is done with
		}
	})
	for range maxTries + 1 {
		ctx, cancel := context.WithCancel(context.Background())
		stop = cancel
		e.pollUntilItStops(ctx)
		// The count is cleared beside the check, which is gone.
		for deadline := time.Now().Add(10 * time.Second); e.n(triesKept) != 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the restart is counted")
			}
		}
	}
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 1 || len(e.skipped()) != 0 {
		t.Errorf("%d documents, skipped = %+v", e.n(`SELECT count(*) FROM documents`), e.skipped())
	}
}

func TestATryWhoseCountCannotBeClearedIsNoStop(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.deliver(msg("alex@example.org", acceptAddr, "c@example.org", goodAuth, pdfAtt("a.pdf", "a")))
	exec := func(q string) {
		t.Helper()
		if _, err := e.d.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER no_clearing BEFORE DELETE ON settings BEGIN SELECT raise(ABORT, 'busy'); END`)
	exec(`CREATE TRIGGER no_filing BEFORE INSERT ON documents BEGIN SELECT raise(ABORT, 'busy'); END`)
	for range maxTries + 2 {
		_ = e.svc.Poll(context.Background())
		e.later(time.Hour)
	}
	exec(`DROP TRIGGER no_clearing; DROP TRIGGER no_filing`)
	e.poll()
	if e.n(`SELECT count(*) FROM documents`) != 1 || len(e.skipped()) != 0 || e.n(triesKept) != 0 {
		t.Errorf("%d documents, skipped = %+v, %d counts kept", e.n(`SELECT count(*) FROM documents`), e.skipped(), e.n(triesKept))
	}
}
