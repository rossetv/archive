package app

import (
	"context"
	"testing"

	"github.com/rossetv/archive/internal/settings"
)

func TestStartingGivesMailRecordsWithoutAMailboxToTheSavedOne(t *testing.T) {
	ctx := context.Background()
	cfg := Config{Data: t.TempDir()}
	a, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Settings.Put(ctx, settings.KeyMail, settings.Mail{Host: "imap.example.com", Username: "alex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.W.Exec(`INSERT INTO mail_seen (uidvalidity, uid, state, at) VALUES (1, 1, 'done', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}

	if a, err = New(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	var box string
	if err := a.DB.R.QueryRow(`SELECT mailbox FROM mail_seen`).Scan(&box); err != nil || box == "" {
		t.Fatalf("mailbox = %q, %v", box, err)
	}
}
