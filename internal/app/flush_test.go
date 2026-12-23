package app

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/seclog"
)

func TestClosingWritesTheCountsTheSecurityLogStillHolds(t *testing.T) {
	f := newFixture(t)
	f.ask(http.MethodPost, "/drop/unknown")
	f.ask(http.MethodPost, "/drop/unknown")
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), filepath.Join(f.data, "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	es, _, err := seclog.New(d).List(context.Background(), 0, 1, seclog.UploadRefused)
	if err != nil || len(es) != 1 || es[0].Detail["count"] != float64(2) {
		t.Fatalf("entries %+v (%v)", es, err)
	}
}
