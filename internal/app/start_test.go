package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const blobName = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func leave(t *testing.T, data, name string) {
	t.Helper()
	p := filepath.Join(data, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNoEmptyArchiveIsMadeBesideAnEarlierOnesFiles(t *testing.T) {
	for what, name := range map[string]string{
		"a document file":               "files/files/aa/" + blobName,
		"a file the clean-up set aside": "orphans/aa/" + blobName,
		"a snapshot":                    "backup/archive-20260101.db",
		"a snapshot copied up":          "archive-20260101.db",
		"beside an empty database":      "files/files/aa/" + blobName,
	} {
		data := t.TempDir()
		leave(t, data, name)
		if what == "beside an empty database" {
			if err := os.WriteFile(filepath.Join(data, "archive.db"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		a, err := New(context.Background(), Config{Data: data})
		if err == nil {
			_ = a.Close()
			t.Errorf("%s: started", what)
			continue
		}
		if msg := err.Error(); !strings.Contains(msg, "archive.db") || strings.Contains(msg, data) {
			t.Errorf("%s: %s", what, msg)
		}
		for _, made := range []string{"archive.db", "archive.key"} {
			if st, err := os.Stat(filepath.Join(data, made)); err == nil && st.Size() > 0 {
				t.Errorf("%s: %s was made", what, made)
			}
		}
	}
}

func TestAFolderWithNothingToLoseStarts(t *testing.T) {
	data := t.TempDir()
	for _, dir := range []string{"files/files/aa", "files/derived", "orphans", "backup", "cache"} {
		if err := os.MkdirAll(filepath.Join(data, filepath.FromSlash(dir)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	leave(t, data, "files/files/.tmp-123") // an upload that never finished
	if err := os.WriteFile(filepath.Join(data, "archive.key"), make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a first start, then a start with its database there
		a, err := New(context.Background(), Config{Data: data})
		if err != nil {
			t.Fatal(err)
		}
		_ = a.Close()
		leave(t, data, "files/files/aa/"+blobName)
	}
}

func TestTheRefusalGivesTheGuidesRestoreCommands(t *testing.T) {
	data := t.TempDir()
	leave(t, data, "backup/archive-20260101.db")
	_, err := New(context.Background(), Config{Data: data})
	guide, rerr := os.ReadFile("../../docs/backup.md")
	if err == nil || rerr != nil {
		t.Fatal(err, rerr)
	}
	for _, command := range []string{"rm -f archive.db-wal archive.db-shm", "cp backup/archive-20260101.db archive.db"} {
		if !strings.Contains(err.Error(), command) || !strings.Contains(string(guide), command) {
			t.Errorf("%q is not in both the refusal and the guide: %v", command, err)
		}
	}
}

func TestASymlinkedDataFolderAndAnUpdatedInstallStart(t *testing.T) {
	data := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), data); err != nil {
		t.Fatal(err)
	}
	a, err := New(context.Background(), Config{Data: data})
	if err != nil {
		t.Fatal(err)
	}
	// As an install from before the record of cleanable files would be.
	if _, err := a.DB.W.Exec(`DROP TABLE cleanable_files; DROP TRIGGER documents_cleanable; DROP TRIGGER held_mail_cleanable;
		DELETE FROM schema_migrations WHERE version = 60`); err != nil {
		t.Fatal(err)
	}
	_ = a.Close()
	leave(t, data, "files/files/aa/"+blobName)
	a, err = New(context.Background(), Config{Data: data})
	if err != nil {
		t.Fatal(err)
	}
	_ = a.Close()
}
