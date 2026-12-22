package app

import (
	"context"
	"testing"
	"time"
)

func TestRunningTheAppBringsTheSearchIndexUpToDate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, err := New(ctx, Config{Data: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, created_at) VALUES (1,'alex@example.com',1)`,
		`INSERT INTO documents (id, collection_id, owner_id, sha256, source, status, created_at, updated_at)
			SELECT 1, id, 1, printf('%064d',1), 'upload', 'ready', 1, 1 FROM collections LIMIT 1`,
		`INSERT INTO fts_stale (document_id) VALUES (1)`,
	} {
		if _, err := a.DB.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() {
		cancel()
		<-done
		_ = a.Close()
	}()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var left int
		if err := a.DB.R.QueryRow(`SELECT COUNT(*) FROM fts_stale`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the document was never indexed again")
		}
	}
}
