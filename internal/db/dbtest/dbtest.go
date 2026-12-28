// Package dbtest gives tests databases made by earlier releases.
package dbtest

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// BeforeAttributes unpacks a fresh copy of the database described in
// ../testdata/README.md, at schema version 69, and returns its path.
func BeforeAttributes(t testing.TB) string {
	t.Helper()
	// go:embed cannot reach outside this folder.
	_, src, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("dbtest: cannot find the testdata folder")
	}
	f, err := os.Open(filepath.Join(filepath.Dir(src), "..", "testdata", "before_attributes.db.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "archive.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
