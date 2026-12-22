package mail

import (
	"context"
	"strings"
	"testing"
)

func TestTryingTypedValuesChecksTheLoginAndBothFolders(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	saved, err := e.svc.Settings.Mail(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wrong, right := "nope", "hunter2"

	if _, err := e.svc.TestConfig(ctx, saved, &wrong); err == nil || !strings.Contains(err.Error(), "login") {
		t.Errorf("a wrong typed password: %v", err)
	}
	missing := saved
	missing.ReadFolder = "Nowhere"
	if _, err := e.svc.TestConfig(ctx, missing, &right); err == nil || !strings.Contains(err.Error(), "folder") {
		t.Errorf("a read folder that is not there: %v", err)
	}
	note, err := e.svc.TestConfig(ctx, saved, nil)
	if err != nil || !strings.Contains(note, `"Processed"`) {
		t.Errorf("a move-to folder that is not there: %q, %v", note, err)
	}
	saved.ProcessedFolder = "INBOX"
	if note, err := e.svc.TestConfig(ctx, saved, nil); err != nil || note != "" {
		t.Errorf("folders that are there: %q, %v", note, err)
	}
	if st, _ := e.svc.Status(ctx); !st.CheckedAt.IsZero() {
		t.Error("trying values counted as a check of the mailbox")
	}
}

func TestTheSavedPasswordIsNotTriedOnAnotherServer(t *testing.T) {
	e := newEnv(t)
	cfg, err := e.svc.Settings.Mail(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The same server under another name: the password was saved for the address.
	cfg.Host = "localhost"
	if _, err := e.svc.TestConfig(context.Background(), cfg, nil); err == nil || !strings.Contains(err.Error(), "another server") {
		t.Errorf("saved password with another host: %v", err)
	}
}
