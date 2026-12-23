package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/db"
	"github.com/rossetv/archive/internal/seclog"
)

func TestARefusedGatewayIdentityIsLoggedWhenItsRequestHasEnded(t *testing.T) {
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ended, end := context.WithCancel(context.Background())
	end()
	log := seclog.New(d)
	(&mcpVerifier{a: &App{now: time.Now}, log: log}).logRefused(ended, "sam@example.com")

	entries, _, err := log.List(context.Background(), 0, 10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the log holds %+v, %v", entries, err)
	}
}
