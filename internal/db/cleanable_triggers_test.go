package db

import (
	"context"
	"path/filepath"
	"testing"
)

// A later migration that rebuilds a table drops its triggers without a word.
func TestDeletingADocumentOrHeldMessageStillRecordsItsFile(t *testing.T) {
	d, err := Open(context.Background(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	var got string
	err = d.R.QueryRow(`SELECT group_concat(tbl_name) FROM (SELECT tbl_name FROM sqlite_master
		WHERE type = 'trigger' AND name IN ('documents_cleanable', 'held_mail_cleanable') ORDER BY tbl_name)`).Scan(&got)
	if err != nil || got != "documents,held_mail" {
		t.Errorf("triggers on %q (%v)", got, err)
	}
}
