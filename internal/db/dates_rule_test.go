package db_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/rossetv/archive/internal/classify"
	"github.com/rossetv/archive/internal/db"
)

// The migration writes the words itself, and "Put back a default" offers the file's.
func TestANewArchivesInstructionAboutDatesIsTheDefault(t *testing.T) {
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	last := strs(t, d.R, `SELECT text FROM classification_rules ORDER BY position DESC, id DESC LIMIT 1`)
	if len(last) != 1 || !slices.Contains(classify.Defaults(), last[0]) {
		t.Errorf("the last rule %q is no default", last)
	}
}
