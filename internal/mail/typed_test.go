package mail

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/archive/internal/settings"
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

func TestAServerThatGoesSilentAfterItsGreetingCannotHoldStartTLS(t *testing.T) {
	e := newEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("* OK ready\r\n"))
			go func() { _, _ = io.Copy(io.Discard, conn); _ = conn.Close() }()
		}
	}()
	cfg, err := e.svc.Settings.Mail(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Port, cfg.Security = ln.Addr().(*net.TCPAddr).Port, "starttls"
	if err := e.svc.Settings.Put(context.Background(), settings.KeyMail, cfg); err != nil {
		t.Fatal(err)
	}
	for name, try := range map[string]func(context.Context) error{
		"typed values": func(ctx context.Context) error { _, err := e.svc.TestConfig(ctx, cfg, nil); return err },
		"saved values": e.svc.Test,
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		done := make(chan error, 1)
		go func() { done <- try(ctx) }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: a silent server passed", name)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("%s: still waiting long after the time limit", name)
		}
		cancel()
	}
}
