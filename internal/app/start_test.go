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
	} {
		data := t.TempDir()
		leave(t, data, name)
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
			if _, err := os.Stat(filepath.Join(data, made)); err == nil {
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
