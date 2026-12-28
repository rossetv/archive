package maintenance

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestASnapshotRunRemovesWhatAFailedOneLeft(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.dir, "backup")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	left := []string{filepath.Join(dir, "archive-20200101.db.tmp"), filepath.Join(dir, "archive-20200101.db.tmp-journal")}
	for _, p := range left {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, p := range left {
		if exists(p) {
			t.Errorf("%s is still there", filepath.Base(p))
		}
	}
}
