package uploadlink

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

// hold keeps the database's writer busy for the given time.
func (e *env) hold(busy time.Duration) {
	held := make(chan struct{})
	go func() {
		_ = e.d.Write(context.Background(), func(*sql.Tx) error {
			close(held)
			time.Sleep(busy)
			return nil
		})
	}()
	<-held
}

func TestALinkIsGivenBackWhenTheDatabaseStaysBusyPastAFinishedUpload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := setup(t)
		token := e.link(t)
		rec := e.post(token, &onEOF{r: pdf("a"), fn: func() { e.hold(3 * time.Minute) }})
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
		}
		if c := e.post(token, pdf("a")).Code; c != http.StatusOK {
			t.Fatalf("sent again: %d", c)
		}
	})
}

func TestAnUploadDoesNotWaitWithoutEndForItsLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := setup(t)
		token := e.link(t)
		e.hold(time.Hour)
		start := time.Now()
		if rec := e.post(token, pdf("a")); rec.Code != http.StatusInternalServerError || time.Since(start) > 10*time.Minute {
			t.Fatalf("code=%d after %v", rec.Code, time.Since(start))
		}
		time.Sleep(time.Hour)
		if c := e.post(token, pdf("a")).Code; c != http.StatusOK {
			t.Fatalf("sent again: %d", c)
		}
	})
}
