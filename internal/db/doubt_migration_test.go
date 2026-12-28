package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestOnlyDocumentsTheAIDoubtedAreMarkedAtTheUpgrade(t *testing.T) {
	ctx := context.Background()
	w, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "x.db"), false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	before, upgrade := fstest.MapFS{}, fstest.MapFS{}
	for _, e := range entries {
		body, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		f := &fstest.MapFile{Data: body}
		if e.Name() < "021" {
			before["m/"+e.Name()] = f
		}
		if e.Name() < "022" {
			upgrade["m/"+e.Name()] = f
		}
	}
	if err := migrate(ctx, w, before, "m"); err != nil {
		t.Fatal(err)
	}
	x := func(q string, a ...any) {
		t.Helper()
		if _, err := w.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	x(`INSERT INTO users (id, email, name, created_at) VALUES (1, 'alex@example.com', 'Alex', 1)`)
	x(`INSERT INTO collections (id, name) VALUES (1, 'Household')`)
	rows := []struct {
		status, step, reason string
		blocked, doubt       int
	}{
		{"needs_look", "retry", "The sender is a guess", 0, 1},
		{"needs_look", "retry", "The details may be wrong", 0, 1},
		{"needs_look", "retry", "The sender is a guess", 1, 0},
		{"ready", "", "", 0, 0},
		{"needs_look", "date", "The date on this document could not be used", 0, 0},
		{"needs_look", "retry", "Page 2 could not be read", 0, 0},
		{"needs_look", "retry", "Pages 2 and 3 could not be read", 0, 0},
		{"needs_look", "retry", "No text to classify", 0, 0},
		{"needs_look", "retry", "No text could be read", 0, 0},
		{"needs_look", "retry", "This file could not be read", 0, 0},
		{"needs_look", "retry", "Processing failed after several tries", 0, 0},
		{"needs_look", "retry", "Processing was interrupted", 0, 0},
		{"needs_look", "retry", "AI provider unavailable, will retry", 0, 0},
		{"needs_look", "retry", "OpenAI is out of credit", 0, 0},
		{"needs_look", "retry", "Anthropic rejected the request (HTTP 400)", 0, 0},
		{"needs_look", "retry", "the model refused to read this page", 0, 0},
		{"needs_look", "retry", "Still has a job queued", 0, 0},
	}
	for i, r := range rows {
		x(`INSERT INTO documents (id, collection_id, owner_id, title, status, step, reason, ai_blocked, filename, mime, sha256, size, source, created_at, updated_at)
			VALUES (?, 1, 1, 't', ?, ?, ?, ?, 'f.pdf', 'application/pdf', printf('%064d', ?), 1, 'upload', 1, 1)`,
			i+1, r.status, r.step, r.reason, r.blocked, i)
	}
	x(`INSERT INTO jobs (document_id, kind, created_at, updated_at) VALUES (?, 'classify', 1, 1)`, len(rows))
	if err := migrate(ctx, w, upgrade, "m"); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		var got int
		if err := w.QueryRow(`SELECT doubt FROM documents WHERE id = ?`, i+1).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != r.doubt {
			t.Errorf("%s/%s %q: doubt %d, want %d", r.status, r.step, r.reason, got, r.doubt)
		}
	}
}
