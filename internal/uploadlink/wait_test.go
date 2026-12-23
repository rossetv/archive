package uploadlink

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rossetv/archive/internal/seclog"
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

func TestADatabaseWaitThatRunsOutIsNotTheSendersHangUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := setup(t)
		token := e.link(t)
		ctx, gone := context.WithCancel(context.Background())
		body := &onEOF{r: pdf("a"), fn: func() {
			e.hold(3 * time.Minute)
			time.AfterFunc(time.Minute, gone)
		}}
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/drop/"+token, body))
		var tries int
		if err := e.d.R.QueryRow(`SELECT tries FROM upload_links`).Scan(&tries); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusInternalServerError || tries != 0 {
			t.Fatalf("code=%d tries=%d", rec.Code, tries)
		}
	})
}

func TestARefusedUploadFreesItsPlaceWhileTheDatabaseStaysBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := setup(t)
		e.s.Log = seclog.New(e.d)
		token := e.link(t)
		start := time.Now()
		e.post(token, &onEOF{r: strings.NewReader("hello"), fn: func() { e.hold(time.Hour) }})
		took := time.Since(start)
		time.Sleep(time.Hour)
		if took > 10*time.Minute {
			t.Fatalf("the upload held its place for %v", took)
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
