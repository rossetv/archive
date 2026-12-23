package ingest

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rossetv/archive/internal/db"
)

// hold keeps the database's writer busy for the given time.
func hold(d *db.DB, busy time.Duration) {
	held := make(chan struct{})
	go func() {
		_ = d.Write(context.Background(), func(*sql.Tx) error {
			close(held)
			time.Sleep(busy)
			return nil
		})
	}()
	<-held
}

func TestAFinishedUploadWaitsForABusyDatabase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, d := setup(t)
		hold(d, time.Minute)
		res, err := s.Ingest(context.Background(), principal(1, 1), up("bill.pdf", pdf("a")))
		if err != nil || res.DocumentID == 0 {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})
}

func TestAnUploadGivesUpOnADatabaseThatStaysBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, d := setup(t)
		hold(d, time.Hour)
		start := time.Now()
		_, err := s.Ingest(context.Background(), principal(1, 1), up("bill.pdf", pdf("a")))
		// Not ErrNotRecorded: sending the file again is what gets it filed.
		if err == nil || errors.Is(err, ErrNotRecorded) || time.Since(start) > 10*time.Minute {
			t.Fatalf("err = %v after %v", err, time.Since(start))
		}
		time.Sleep(time.Hour)
	})
}
